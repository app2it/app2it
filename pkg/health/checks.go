package health

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/app2it/app2it/pkg/logger"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
	"github.com/aws/smithy-go"
)

// DB is the part of store.Store the checks use.
type DB interface {
	Ping(ctx context.Context) (store.PoolStats, error)
	BuildQueueSummary(ctx context.Context) (store.BuildQueue, error)
	LatestRelease(ctx context.Context) (*models.Deployment, error)
}

func now(f func() time.Time) time.Time {
	if f == nil {
		return time.Now()
	}
	return f()
}

// short keeps an AWS error's code, not its long SDK message, in a reason.
func short(prefix string, err error) error {
	var api smithy.APIError
	if errors.As(err, &api) {
		return fmt.Errorf("%s: %s", prefix, api.ErrorCode())
	}
	return fmt.Errorf("%s: %w", prefix, err)
}

// human renders a duration compactly: 45s, 2m, 2m5s, 1h30m, 2h, 1d3h.
func human(d time.Duration) string {
	d = d.Truncate(time.Second)
	if d < 0 {
		d = 0
	}
	switch {
	case d >= 24*time.Hour:
		days, h := int(d/(24*time.Hour)), int(d%(24*time.Hour)/time.Hour)
		if h == 0 {
			return fmt.Sprintf("%dd", days)
		}
		return fmt.Sprintf("%dd%dh", days, h)
	case d >= time.Hour:
		h, m := int(d/time.Hour), int(d%time.Hour/time.Minute)
		if m == 0 {
			return fmt.Sprintf("%dh", h)
		}
		return fmt.Sprintf("%dh%dm", h, m)
	case d >= time.Minute:
		m, sec := int(d/time.Minute), int(d%time.Minute/time.Second)
		if sec == 0 {
			return fmt.Sprintf("%dm", m)
		}
		return fmt.Sprintf("%dm%ds", m, sec)
	}
	return fmt.Sprintf("%ds", int(d/time.Second))
}

func ms(d time.Duration) string { return strconv.FormatInt(d.Milliseconds(), 10) + "ms" }

// API is the control plane itself: if this runs, the process answers.
type API struct {
	Started time.Time
	Now     func() time.Time
}

func (API) ID() string   { return "api" }
func (API) Name() string { return "Control-plane API" }
func (c API) Run(context.Context) (map[string]string, error) {
	up := now(c.Now).Sub(c.Started)
	if up < time.Minute {
		return map[string]string{"uptime": "under a minute"}, nil
	}
	return map[string]string{"uptime": human(up)}, nil
}

// Database round-trips the metadata store.
type Database struct{ DB DB }

func (Database) ID() string   { return "database" }
func (Database) Name() string { return "Metadata database" }
func (c Database) Run(ctx context.Context) (map[string]string, error) {
	start := time.Now()
	stats, err := c.DB.Ping(ctx)
	if err != nil {
		return nil, err
	}
	d := map[string]string{"latency": ms(time.Since(start))}
	if stats.Max > 0 {
		d["connections"] = fmt.Sprintf("%d / %d", stats.InUse, stats.Max)
	}
	return d, nil
}

// Git calls the Git server's health endpoint.
type Git struct {
	BaseURL string
	Client  *http.Client // should not follow redirects; nil uses a client that does not
}

var noRedirectClient = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (Git) ID() string   { return "git" }
func (Git) Name() string { return "Git server" }
func (c Git) Run(ctx context.Context) (map[string]string, error) {
	client := c.Client
	if client == nil {
		client = noRedirectClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(c.BaseURL, "/")+"/healthz", nil)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("git server answered %d", resp.StatusCode)
	}
	return map[string]string{"latency": ms(time.Since(start))}, nil
}

// Activity is the build pool's liveness (builder.Pool implements it).
type Activity interface {
	Activity() (last time.Time, busy int)
}

// Readiness is an executor's own check (builder and buildvm executors).
type Readiness interface {
	Ready(ctx context.Context) error
}

// Builds checks that workers are polling or building and the executor is ready.
type Builds struct {
	DB           DB
	Activity     Activity
	Executor     Readiness
	ExecutorName string
	IdleLimit    time.Duration
	Started      time.Time // when the control plane started; workers get IdleLimit to begin polling
	Now          func() time.Time
}

func (Builds) ID() string   { return "builds" }
func (Builds) Name() string { return "Build executor" }
func (c Builds) Run(ctx context.Context) (map[string]string, error) {
	t := now(c.Now)
	d := map[string]string{"executor": c.ExecutorName}
	if c.Activity == nil {
		return d, errors.New("build workers not configured")
	}
	if q, err := c.DB.BuildQueueSummary(ctx); err != nil {
		d["note"] = "queue figures unavailable"
	} else {
		d["queued"], d["running"] = strconv.Itoa(q.Queued), strconv.Itoa(q.Building)
		if !q.OldestQueued.IsZero() {
			d["oldest_wait"] = human(t.Sub(q.OldestQueued))
		}
	}
	last, busy := c.Activity.Activity()
	switch {
	case busy > 0:
	case last.IsZero():
		if c.Started.IsZero() || t.Sub(c.Started) >= c.IdleLimit {
			return d, errors.New("build workers have not started")
		}
		if d["note"] != "" {
			d["note"] += "; "
		}
		d["note"] += "build workers starting"
	case t.Sub(last) > c.IdleLimit:
		return d, fmt.Errorf("build workers have not polled for %s", human(t.Sub(last)))
	}
	if c.Executor != nil {
		if err := c.Executor.Ready(ctx); err != nil {
			return d, short("executor not ready", err)
		}
	}
	return d, nil
}

// Prober is the log history backend (logger.History implements it).
type Prober interface {
	Probe(ctx context.Context, revisionARN string) error
}

// Logs reads the most recent release's log group.
type Logs struct {
	DB        DB
	History   Prober
	LastBatch func() time.Time // the log ingestion endpoint's; may be nil
	Now       func() time.Time
}

func (Logs) ID() string   { return "logs" }
func (Logs) Name() string { return "Runtime log history" }
func (c Logs) Run(ctx context.Context) (map[string]string, error) {
	d := map[string]string{}
	if c.LastBatch != nil {
		if last := c.LastBatch(); last.IsZero() {
			d["last_batch"] = "none since start"
		} else {
			d["last_batch"] = human(now(c.Now).Sub(last)) + " ago"
		}
	}
	release, err := c.DB.LatestRelease(ctx)
	if errors.Is(err, store.ErrNotFound) {
		d["note"] = "no apps deployed yet"
		return d, nil
	}
	if err != nil {
		return d, fmt.Errorf("find a release to probe: %w", err)
	}
	start := time.Now()
	if err := c.History.Probe(ctx, release.FunctionARN); err != nil {
		if errors.Is(err, logger.ErrThrottled) {
			d["note"] = "CloudWatch is throttling reads; the backend answered"
			return d, nil
		}
		return d, short("log history read failed", err)
	}
	d["latency"] = ms(time.Since(start))
	return d, nil
}

// VulnerabilityData is the local copy the dependency check uses.
type VulnerabilityData interface {
	Updated() (time.Time, error)
}

// Vulnerabilities reports a missing or old copy of the vulnerability data. It
// is advisory: apps keep running and deploying with an old copy.
type Vulnerabilities struct {
	Data VulnerabilityData
	Now  func() time.Time
}

func (Vulnerabilities) ID() string   { return "vulnerabilities" }
func (Vulnerabilities) Name() string { return "Vulnerability data" }
func (Vulnerabilities) Advisory()    {}

func (v Vulnerabilities) Run(context.Context) (map[string]string, error) {
	updated, err := v.Data.Updated()
	if err != nil {
		return nil, err
	}
	age := now(v.Now).Sub(updated)
	detail := map[string]string{"updated": human(age) + " ago"}
	if age > 7*24*time.Hour {
		return detail, errors.New("the daily download has failed for over 7 days")
	}
	return detail, nil
}
