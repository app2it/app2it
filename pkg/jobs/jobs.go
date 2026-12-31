// Package jobs runs projects' scheduled jobs: at each
// schedule the control plane POSTs to a path on the project's live app, signed
// so the app can tell the call comes from app2it.
package jobs

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/app2it/app2it/internal/ids"
	"github.com/app2it/app2it/pkg/cron"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

// Request headers of a job call. The signature is
// "t=<unix seconds>,v1=<hex HMAC-SHA256(APP2IT_JOB_SECRET, "<t>.<job>.<path>")>".
const (
	JobHeader       = "X-App2it-Job"
	SignatureHeader = "X-App2it-Job-Signature"
	// SecretEnv is the release environment variable holding the project's
	// verification secret.
	SecretEnv  = "APP2IT_JOB_SECRET"
	keySetting = "jobs.signing_key"
)

// Keys derives per-project job secrets from one installation key kept in the
// store's settings (created on first use).
type Keys struct {
	Store store.Store
	mu    sync.Mutex
	root  []byte
}

// ProjectSecret is the secret a project's releases verify job calls with.
func (k *Keys) ProjectSecret(ctx context.Context, projectID string) (string, error) {
	root, err := k.rootKey(ctx)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, root)
	mac.Write([]byte("app2it-job:" + projectID))
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func (k *Keys) rootKey(ctx context.Context) ([]byte, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.root != nil {
		return k.root, nil
	}
	value, err := k.Store.GetSetting(ctx, keySetting)
	if errors.Is(err, store.ErrNotFound) {
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			return nil, err
		}
		if err := k.Store.SetSetting(ctx, keySetting, hex.EncodeToString(raw), nil); err != nil {
			return nil, fmt.Errorf("store job signing key: %w", err)
		}
		value, err = k.Store.GetSetting(ctx, keySetting)
	}
	if err != nil {
		return nil, fmt.Errorf("read job signing key: %w", err)
	}
	if k.root, err = hex.DecodeString(value); err != nil || len(k.root) != 32 {
		k.root = nil
		return nil, errors.New("job signing key is corrupt")
	}
	return k.root, nil
}

// Sign returns the signature header value for a call at time at.
func Sign(secret string, at time.Time, job, path string) string {
	ts := strconv.FormatInt(at.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "." + job + "." + path))
	return "t=" + ts + ",v1=" + hex.EncodeToString(mac.Sum(nil))
}

// Verify checks a signature header, allowing five minutes of clock skew. It
// mirrors what apps do (docs/users/jobs.md) and is used in tests.
func Verify(secret, header, job, path string, now time.Time) bool {
	var ts, sig string
	for _, part := range strings.Split(header, ",") {
		k, v, _ := strings.Cut(part, "=")
		switch k {
		case "t":
			ts = v
		case "v1":
			sig = v
		}
	}
	t, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || now.Sub(time.Unix(t, 0)).Abs() > 5*time.Minute {
		return false
	}
	want := Sign(secret, time.Unix(t, 0), job, path)
	return hmac.Equal([]byte(want), []byte("t="+ts+",v1="+sig))
}

// Scheduler starts due jobs. One control plane runs it; a job whose previous
// run is still going is not started again.
type Scheduler struct {
	Store    store.Store
	Keys     *Keys
	HTTP     *http.Client
	Interval time.Duration // default: once a minute, just after it starts
	// Direct readdresses a call from the project's public URL to its live
	// endpoint and signs it, so it skips the edge: its sign-in and its
	// 60-second limit. Nil calls the public URL.
	Direct Direct
	Now    func() time.Time

	mu      sync.Mutex
	running map[string]bool
	wg      sync.WaitGroup
}

func (s *Scheduler) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Next is a job's next run strictly after t (zero if its schedule is invalid
// or never matches).
func Next(schedule string, t time.Time) time.Time {
	sched, err := cron.Parse(schedule)
	if err != nil {
		return time.Time{}
	}
	return sched.Next(t)
}

// Sweep starts every due job once. A job missed while the control plane was
// down runs once, then resumes its schedule from now.
func (s *Scheduler) Sweep(ctx context.Context) error {
	now := s.now()
	due, err := s.Store.ListDueJobs(ctx, now)
	if err != nil {
		return fmt.Errorf("list due jobs: %w", err)
	}
	for _, job := range due {
		next := Next(job.Schedule, now)
		if next.IsZero() {
			next = now.AddDate(100, 0, 0) // never: keep the row, stop running it
		}
		claimed, err := s.Store.ClaimJob(ctx, job.ProjectID, job.Name, job.NextRun, next)
		if err != nil || !claimed {
			continue
		}
		if s.skip(ctx, job) {
			continue
		}
		if _, err := s.start(job, "schedule"); err != nil {
			log.Printf("[jobs] %s/%s: %v", job.ProjectID, job.Name, err)
		}
	}
	return nil
}

// skip records a due job of a disabled app without calling it.
func (s *Scheduler) skip(ctx context.Context, job models.Job) bool {
	p, err := s.Store.GetProjectByID(ctx, job.ProjectID)
	if err != nil || p.Disabled == nil {
		return false // an unreadable project fails in the call, where it's recorded
	}
	at := s.now().UTC()
	run := &models.JobRun{ID: ids.New("run"), ProjectID: job.ProjectID, Job: job.Name, Trigger: "schedule", StartedAt: at}
	if err = s.Store.CreateJobRun(ctx, run); err == nil {
		err = s.Store.FinishJobRun(ctx, run.ID, at, 0, "skipped: the app is disabled")
	}
	if err != nil {
		log.Printf("[jobs] record the skipped run of %s/%s: %v", job.ProjectID, job.Name, err)
	}
	return true
}

// ErrBusy means the job's previous run has not finished.
var ErrBusy = errors.New("the previous run of this job is still going")

// RunNow starts a job immediately (app2it jobs run) and returns its run.
func (s *Scheduler) RunNow(ctx context.Context, projectID, name string) (*models.JobRun, error) {
	jobs, err := s.Store.ListJobs(ctx, projectID)
	if err != nil {
		return nil, err
	}
	for _, j := range jobs {
		if j.Name == name {
			return s.start(j, "manual")
		}
	}
	return nil, store.ErrNotFound
}

func (s *Scheduler) start(job models.Job, trigger string) (*models.JobRun, error) {
	key := job.ProjectID + "/" + job.Name
	s.mu.Lock()
	if s.running == nil {
		s.running = map[string]bool{}
	}
	if s.running[key] {
		s.mu.Unlock()
		return nil, ErrBusy
	}
	s.running[key] = true
	s.mu.Unlock()

	run := &models.JobRun{ID: ids.New("run"), ProjectID: job.ProjectID, Job: job.Name, Trigger: trigger, StartedAt: s.now().UTC()}
	if err := s.Store.CreateJobRun(context.Background(), run); err != nil {
		s.done(key)
		return nil, err
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer s.done(key)
		status, msg := s.call(job)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := s.Store.FinishJobRun(ctx, run.ID, s.now().UTC(), status, msg); err != nil {
			log.Printf("[jobs] record %s: %v", run.ID, err)
		}
		log.Printf("[jobs] %s %s (%s): HTTP %d %s", job.ProjectID, job.Name, trigger, status, msg)
	}()
	return run, nil
}

func (s *Scheduler) done(key string) {
	s.mu.Lock()
	delete(s.running, key)
	s.mu.Unlock()
}

// Wait blocks until started runs finish (shutdown and tests).
func (s *Scheduler) Wait() { s.wg.Wait() }

// call POSTs the signed request to the project's live app.
func (s *Scheduler) call(job models.Job) (int, string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(job.TimeoutSeconds)*time.Second+5*time.Second)
	defer cancel()
	base, err := liveURL(ctx, s.Store, job.ProjectID)
	if err != nil {
		return 0, err.Error()
	}
	secret, err := s.Keys.ProjectSecret(ctx, job.ProjectID)
	if err != nil {
		return 0, err.Error()
	}
	limit := time.Duration(job.TimeoutSeconds) * time.Second
	status, answer, took, err := post(ctx, s.HTTP, s.Direct, call{ProjectID: job.ProjectID, Base: base, Secret: secret, Name: job.Name, Path: job.Path, Timeout: limit, At: s.now()}, 512)
	if err != nil {
		var timeout interface{ Timeout() bool }
		switch {
		case errors.As(err, &timeout) && timeout.Timeout() && took >= limit:
			return 0, fmt.Sprintf("no answer within the job's timeout of %s; the app may still have finished the work", limit)
		case took == 0:
			return 0, "could not reach the app: " + err.Error()
		}
		return 0, err.Error()
	}
	// A release made before its job's timeout applied is cut off earlier.
	if status == http.StatusGatewayTimeout && took+2*time.Second < limit {
		return status, fmt.Sprintf("the app's request limit stopped the job after %s; deploy the app again to apply the job's timeout of %s",
			took.Round(time.Second), limit)
	}
	if status < 200 || status > 299 {
		return status, answer
	}
	return status, ""
}

// liveURL is the URL of the project's latest live release.
func liveURL(ctx context.Context, st store.Store, projectID string) (string, error) {
	live, err := liveDeployment(ctx, st, projectID)
	if err != nil {
		return "", err
	}
	if live == nil {
		return "", errors.New("nothing is live to call")
	}
	return live.DeployedURL, nil
}

// liveDeployment is the project's latest live release, or nil.
func liveDeployment(ctx context.Context, st store.Store, projectID string) (*models.Deployment, error) {
	deps, err := st.ListDeploymentsByProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	var live *models.Deployment
	for _, d := range deps {
		if d.Live() && d.Status == models.StatusReady && d.DeployedURL != "" && d.CompletedAt != nil &&
			(live == nil || d.CompletedAt.After(*live.CompletedAt)) {
			live = d
		}
	}
	return live, nil
}

// Run sweeps every Interval until ctx ends, then waits for running jobs.
// Schedules have minute resolution, so by default it sweeps once a minute,
// just after the minute starts, instead of polling the store more often.
func (s *Scheduler) Run(ctx context.Context) {
	// No run survives a restart of the control plane, so any still open was
	// cut off. The app may have finished it: it isn't run again.
	if n, err := s.Store.InterruptJobRuns(ctx, s.now().UTC(), "interrupted: app2it restarted; the app may still have finished the work"); err != nil {
		log.Printf("[jobs] close interrupted runs: %v", err)
	} else if n > 0 {
		log.Printf("[jobs] %d runs were interrupted by a restart", n)
	}
	for {
		if err := s.Sweep(ctx); err != nil && ctx.Err() == nil {
			log.Printf("[jobs] %v", err)
		}
		timer := time.NewTimer(s.untilNextSweep(time.Now()))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (s *Scheduler) untilNextSweep(now time.Time) time.Duration {
	if s.Interval > 0 {
		return s.Interval
	}
	return now.Truncate(time.Minute).Add(time.Minute + time.Second).Sub(now)
}
