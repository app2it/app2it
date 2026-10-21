package jobs

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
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
