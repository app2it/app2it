package jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

func TestSignAndVerify(t *testing.T) {
	now := time.Now()
	h := Sign("secret", now, "report", "/jobs/report")
	if !Verify("secret", h, "report", "/jobs/report", now) {
		t.Fatal("valid signature rejected")
	}
	for name, ok := range map[string]bool{
		"other secret": Verify("other", h, "report", "/jobs/report", now),
		"other job":    Verify("secret", h, "sync", "/jobs/report", now),
		"other path":   Verify("secret", h, "report", "/jobs/x", now),
		"stale":        Verify("secret", h, "report", "/jobs/report", now.Add(6*time.Minute)),
		"garbage":      Verify("secret", "t=x,v1=y", "report", "/jobs/report", now),
	} {
		if ok {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestKeysAreStableAndPerProject(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemStore()
	a, _ := (&Keys{Store: st}).ProjectSecret(ctx, "prj_1")
	b, _ := (&Keys{Store: st}).ProjectSecret(ctx, "prj_1") // another control plane / restart
	c, _ := (&Keys{Store: st}).ProjectSecret(ctx, "prj_2")
	if a == "" || a != b || a == c || len(a) != 64 {
		t.Fatalf("secrets %q %q %q", a, b, c)
	}
}

// fakeApp records verified job calls.
type fakeApp struct {
	mu     sync.Mutex
	secret string
	calls  []string
	status int
	block  chan struct{}
	now    func() time.Time // the scheduler's clock
}

func (f *fakeApp) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if f.block != nil {
		<-f.block
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	job := r.Header.Get(JobHeader)
	if r.Method != http.MethodPost || !Verify(f.secret, r.Header.Get(SignatureHeader), job, r.URL.Path, f.now()) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	f.calls = append(f.calls, job+" "+r.URL.Path)
	if f.status != 0 {
		w.WriteHeader(f.status)
		w.Write([]byte("report failed"))
	}
}

func setup(t *testing.T, app *fakeApp) (*Scheduler, *store.MemStore, func(time.Duration)) {
	t.Helper()
	ctx := context.Background()
	st := store.NewMemStore()
	if err := st.CreateProject(ctx, &models.Project{ID: "prj_1", Slug: "shop"}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(app)
	t.Cleanup(srv.Close)
	done := time.Now()
	if err := st.CreateDeployment(ctx, &models.Deployment{ID: "dep_1", ProjectID: "prj_1", Status: models.StatusReady, DeployedURL: srv.URL, CompletedAt: &done}); err != nil {
		t.Fatal(err)
	}
	keys := &Keys{Store: st}
	app.secret, _ = keys.ProjectSecret(ctx, "prj_1")
	clock := time.Date(2026, 10, 18, 10, 0, 30, 0, time.UTC)
	s := &Scheduler{Store: st, Keys: keys, Now: func() time.Time { return clock }}
	app.now = s.now
	return s, st, func(d time.Duration) { clock = clock.Add(d) }
}

func TestSweepRunsDueJobsOncePerSchedule(t *testing.T) {
	ctx := context.Background()
	app := &fakeApp{}
	s, st, advance := setup(t, app)
	start := s.now()
	if err := st.SetJobs(ctx, "prj_1", []models.Job{
		{Name: "sync", Schedule: "*/5 * * * *", Path: "/jobs/sync", TimeoutSeconds: 5, NextRun: Next("*/5 * * * *", start)},
		{Name: "report", Schedule: "0 3 * * *", Path: "/jobs/report", TimeoutSeconds: 5, NextRun: Next("0 3 * * *", start)},
	}); err != nil {
		t.Fatal(err)
	}
	s.Sweep(ctx)
	s.Wait()
	if len(app.calls) != 0 {
		t.Fatalf("nothing is due yet: %v", app.calls)
	}
	advance(5 * time.Minute) // 10:05:30
	s.Sweep(ctx)
	s.Sweep(ctx) // a second sweep in the same minute must not run it again
	s.Wait()
	if len(app.calls) != 1 || app.calls[0] != "sync /jobs/sync" {
		t.Fatalf("calls = %v", app.calls)
	}
	jobs, _ := st.ListJobs(ctx, "prj_1")
	if jobs[1].Name != "sync" || !jobs[1].NextRun.Equal(time.Date(2026, 10, 18, 10, 10, 0, 0, time.UTC)) {
		t.Fatalf("next run = %+v", jobs[1])
	}
	// Down for an hour: the missed runs collapse into one.
	advance(time.Hour)
	s.Sweep(ctx)
	s.Wait()
	if len(app.calls) != 2 {
		t.Fatalf("missed runs not collapsed: %v", app.calls)
	}
	runs, _ := st.ListJobRuns(ctx, "prj_1", "sync", 10)
	if len(runs) != 2 || !runs[0].Succeeded() || runs[0].Trigger != "schedule" {
		t.Fatalf("runs = %+v", runs)
	}

	// A failing app is recorded with its status and message.
	app.status = http.StatusInternalServerError
	run, err := s.RunNow(ctx, "prj_1", "report")
	if err != nil {
		t.Fatal(err)
	}
	s.Wait()
	runs, _ = st.ListJobRuns(ctx, "prj_1", "report", 1)
	if runs[0].ID != run.ID || runs[0].HTTPStatus != 500 || runs[0].Error != "report failed" || runs[0].Trigger != "manual" || runs[0].Succeeded() {
		t.Fatalf("failed run = %+v", runs[0])
	}
	if _, err := s.RunNow(ctx, "prj_1", "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown job: %v", err)
	}
}

func TestBusyJobsAndNothingLive(t *testing.T) {
	ctx := context.Background()
	app := &fakeApp{block: make(chan struct{})}
	s, st, _ := setup(t, app)
	if err := st.SetJobs(ctx, "prj_1", []models.Job{{Name: "slow", Schedule: "@daily", Path: "/slow", TimeoutSeconds: 5, NextRun: time.Now().Add(time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RunNow(ctx, "prj_1", "slow"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RunNow(ctx, "prj_1", "slow"); !errors.Is(err, ErrBusy) {
		t.Fatalf("second run while the first is going: %v", err)
	}
	close(app.block)
	s.Wait()

	// No live release: the run fails clearly.
	if err := st.CreateProject(ctx, &models.Project{ID: "prj_2", Slug: "empty"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetJobs(ctx, "prj_2", []models.Job{{Name: "x", Schedule: "@daily", Path: "/x", TimeoutSeconds: 5, NextRun: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RunNow(ctx, "prj_2", "x"); err != nil {
		t.Fatal(err)
	}
	s.Wait()
	runs, _ := st.ListJobRuns(ctx, "prj_2", "x", 1)
	if runs[0].Error != "nothing is live to call" || runs[0].FinishedAt == nil {
		t.Fatalf("run without a live release = %+v", runs[0])
	}
}

func TestSweepsJustAfterEachMinute(t *testing.T) {
	s := &Scheduler{}
	at := func(sec, nsec int) time.Time { return time.Date(2026, 10, 20, 12, 4, sec, nsec, time.UTC) }
	for _, c := range []struct {
		now  time.Time
		want time.Duration
	}{
		{at(0, 0), 61 * time.Second},
		{at(1, 0), 60 * time.Second},
		{at(30, 0), 31 * time.Second},
		{at(59, 500_000_000), 1500 * time.Millisecond},
	} {
		if got := s.untilNextSweep(c.now); got != c.want {
			t.Errorf("untilNextSweep(%s) = %s, want %s", c.now.Format("15:04:05.000"), got, c.want)
		}
	}
	if got := (&Scheduler{Interval: 5 * time.Second}).untilNextSweep(at(30, 0)); got != 5*time.Second {
		t.Errorf("an explicit Interval must win, got %s", got)
	}
}

// sdkJobFixture holds signed calls that the Node and Python SDK tests check,
// so their checks can't drift from Verify. Regenerate with:
//
//	APP2IT_UPDATE_SDK_FIXTURE=1 go test ./pkg/jobs -run TestSDKJobFixture
const sdkJobFixture = "../../sdk/node/test/jobs.json"

func TestSDKJobFixture(t *testing.T) {
	type call struct {
		Name      string `json:"name"`
		Job       string `json:"job"`
		Path      string `json:"path"` // where the call arrives
		Signature string `json:"signature"`
		OK        bool   `json:"ok"`
	}
	const secret, path = "job-secret-for-tests", "/jobs/report"
	now := time.Unix(1_800_000_000, 0)
	sign := func(secret string, age time.Duration, path string) string {
		return Sign(secret, now.Add(-age), "report", path)
	}
	calls := []call{
		{"valid", "report", path, sign(secret, 0, path), true},
		{"with a query", "report", "/jobs/a:b?full=1&x=%20", sign(secret, 0, "/jobs/a:b?full=1&x=%20"), true},
		{"five minutes old", "report", path, sign(secret, 5*time.Minute, path), true},
		{"older", "report", path, sign(secret, 5*time.Minute+time.Second, path), false},
		{"from the future", "report", path, sign(secret, -5*time.Minute-time.Second, path), false},
		{"another path", "report", "/admin", sign(secret, 0, path), false},
		{"an added query", "report", path + "?all=1", sign(secret, 0, path), false},
		{"another job", "sync", path, sign(secret, 0, path), false},
		{"another project's secret", "report", path, sign("other", 0, path), false},
		{"no signature", "report", path, "", false},
		{"garbage", "report", path, "t=1800000000,v1=zz", false},
	}
	for _, c := range calls {
		if got := Verify(secret, c.Signature, c.Job, c.Path, now); got != c.OK {
			t.Errorf("%s: Verify = %v", c.Name, got)
		}
	}
	var want bytes.Buffer
	enc := json.NewEncoder(&want)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(map[string]any{"secret": secret, "now": now.Unix(), "calls": calls}); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("APP2IT_UPDATE_SDK_FIXTURE") == "1" {
		if err := os.WriteFile(sdkJobFixture, want.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := os.ReadFile(sdkJobFixture); err != nil || !bytes.Equal(got, want.Bytes()) {
		t.Fatalf("%s is out of date (%v): run APP2IT_UPDATE_SDK_FIXTURE=1 go test ./pkg/jobs -run TestSDKJobFixture", sdkJobFixture, err)
	}
}

// live is a scheduler and job for a project whose live release is at url.
func live(t *testing.T, url string) (*Scheduler, models.Job) {
	t.Helper()
	st := store.NewMemStore()
	if err := st.CreateProject(context.Background(), &models.Project{ID: "prj_1", Slug: "shop"}); err != nil {
		t.Fatal(err)
	}
	done := time.Now()
	if err := st.CreateDeployment(context.Background(), &models.Deployment{ID: "dep_1", ProjectID: "prj_1", Status: models.StatusReady, DeployedURL: url, CompletedAt: &done}); err != nil {
		t.Fatal(err)
	}
	return &Scheduler{Store: st, Keys: &Keys{Store: st}}, models.Job{ProjectID: "prj_1", Name: "report", Path: "/jobs/report?full=1", TimeoutSeconds: 5}
}

func TestJobsCallTheAppDirectly(t *testing.T) {
	var got *http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r }))
	defer srv.Close()
	s, job := live(t, "https://shop.example.test")
	s.Direct = func(_ context.Context, project, endpoint string, req *http.Request) error {
		if project != "prj_1" || endpoint != "" || req.URL.String() != "https://shop.example.test/jobs/report?full=1" {
			t.Errorf("asked for %s at %s", project, req.URL)
		}
		req.URL.Scheme, req.URL.Host = "http", strings.TrimPrefix(srv.URL, "http://")
		return nil
	}
	if status, msg := s.call(job); status != http.StatusOK || msg != "" {
		t.Fatalf("call = %d %q", status, msg)
	}
	secret, _ := s.Keys.ProjectSecret(context.Background(), "prj_1")
	if got == nil || !Verify(secret, got.Header.Get(SignatureHeader), "report", got.URL.RequestURI(), time.Now()) || got.Header.Get("Cookie") != "" {
		t.Fatalf("request = %+v", got)
	}
	got = nil
	s.Direct = func(context.Context, string, string, *http.Request) error { return errors.New("no endpoint") }
	if status, msg := s.call(job); status != 0 || !strings.Contains(msg, "no endpoint") || got != nil {
		t.Fatalf("call without an endpoint = %d %q", status, msg)
	}
}

func TestJobTimeLimits(t *testing.T) {
	stop := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/slow") {
			<-stop
			return
		}
		w.WriteHeader(http.StatusGatewayTimeout)
	}))
	defer srv.Close()
	defer close(stop)
	s, job := live(t, srv.URL)
	if status, msg := s.call(job); status != http.StatusGatewayTimeout || !strings.Contains(msg, "deploy the app again") {
		t.Fatalf("cut off early = %d %q", status, msg)
	}
	job.TimeoutSeconds = 1
	if status, msg := s.call(job); status != http.StatusGatewayTimeout || msg != "" {
		t.Fatalf("cut off at its timeout = %d %q", status, msg)
	}
	job.Path = "/slow"
	if status, msg := s.call(job); status != 0 || !strings.Contains(msg, "no answer within the job's timeout of 1s") {
		t.Fatalf("no answer = %d %q", status, msg)
	}
}

func TestRunClosesInterruptedRuns(t *testing.T) {
	s, _ := live(t, "")
	ctx, cancel := context.WithCancel(context.Background())
	if err := s.Store.CreateJobRun(ctx, &models.JobRun{ID: "run_1", ProjectID: "prj_1", Job: "report", StartedAt: time.Now().Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); s.Run(ctx) }()
	for i := 0; ; i++ {
		runs, err := s.Store.ListJobRuns(ctx, "prj_1", "", 1)
		if err != nil || i > 500 {
			t.Fatalf("runs = %+v, %v", runs, err)
		}
		if runs[0].FinishedAt != nil {
			if !strings.Contains(runs[0].Error, "app2it restarted") {
				t.Fatalf("run = %+v", runs[0])
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
}
