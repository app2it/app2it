package health

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeCheck struct {
	id, name string
	detail   map[string]string
	err      error
	delay    time.Duration
	panics   bool
	runs     atomic.Int32
}

func (f *fakeCheck) ID() string   { return f.id }
func (f *fakeCheck) Name() string { return f.name }
func (f *fakeCheck) Run(ctx context.Context) (map[string]string, error) {
	f.runs.Add(1)
	if f.panics {
		panic("boom")
	}
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return f.detail, f.err
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func newClock() *clock { return &clock{t: time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)} }

func byID(obs []Observation) map[string]Observation {
	m := map[string]Observation{}
	for _, o := range obs {
		m[o.Component] = o
	}
	return m
}

func TestUncheckedIsUnknownAndNotReady(t *testing.T) {
	m := NewMonitor([]Check{&fakeCheck{id: "db", name: "Database"}})
	obs := m.Snapshot()
	if len(obs) != 1 || obs[0].State != Unknown || obs[0].Reason != "not checked yet" || !obs[0].CheckedAt.IsZero() {
		t.Fatalf("snapshot = %+v", obs)
	}
	if m.Ready() {
		t.Fatal("ready before any check")
	}
}

func TestRoundRecordsHealthyAndDegraded(t *testing.T) {
	c := newClock()
	m := NewMonitor([]Check{
		&fakeCheck{id: "db", name: "Database", detail: map[string]string{"latency": "3ms"}},
		&fakeCheck{id: "git", name: "Git server", err: errors.New(strings.Repeat("x", 200))},
	}, WithClock(c.now))
	m.round(context.Background())
	got := byID(m.Snapshot())
	if got["db"].State != Healthy || got["db"].Detail["latency"] != "3ms" || !got["db"].CheckedAt.Equal(c.now()) {
		t.Fatalf("db = %+v", got["db"])
	}
	if got["git"].State != Degraded || len(got["git"].Reason) != 120 {
		t.Fatalf("git = %+v (reason %d chars)", got["git"], len(got["git"].Reason))
	}
	if m.Ready() {
		t.Fatal("ready with a degraded component")
	}
}

func TestOrderFollowsRegistration(t *testing.T) {
	m := NewMonitor([]Check{&fakeCheck{id: "b", name: "B"}, &fakeCheck{id: "a", name: "A"}})
	obs := m.Snapshot()
	if obs[0].Component != "b" || obs[1].Component != "a" {
		t.Fatalf("order = %v, %v", obs[0].Component, obs[1].Component)
	}
}

func TestTimeoutIsDegradedAndDoesNotBlockOthers(t *testing.T) {
	slow := &fakeCheck{id: "slow", name: "Slow", delay: time.Second}
	fast := &fakeCheck{id: "fast", name: "Fast"}
	m := NewMonitor([]Check{slow, fast}, WithTimeout(50*time.Millisecond))
	start := time.Now()
	m.round(context.Background())
	if took := time.Since(start); took > 500*time.Millisecond {
		t.Fatalf("round took %v; the timeout did not apply", took)
	}
	got := byID(m.Snapshot())
	if got["slow"].State != Degraded || got["slow"].Reason != "timeout after 50ms" {
		t.Fatalf("slow = %+v", got["slow"])
	}
	if got["fast"].State != Healthy {
		t.Fatalf("fast = %+v", got["fast"])
	}
}

func TestStaleBecomesUnknown(t *testing.T) {
	c := newClock()
	m := NewMonitor([]Check{&fakeCheck{id: "db", name: "Database"}}, WithClock(c.now), WithStale(90*time.Second))
	m.round(context.Background())
	if !m.Ready() {
		t.Fatal("not ready after a healthy round")
	}
	c.add(91 * time.Second)
	o := m.Snapshot()[0]
	if o.State != Unknown || o.Reason != "no observation for 91 seconds" {
		t.Fatalf("stale = %+v", o)
	}
	if m.Ready() {
		t.Fatal("ready with a stale observation")
	}
}

func TestPanicIsDegraded(t *testing.T) {
	m := NewMonitor([]Check{&fakeCheck{id: "p", name: "P", panics: true}})
	m.round(context.Background())
	if o := m.Snapshot()[0]; o.State != Degraded || o.Reason != "check failed" {
		t.Fatalf("panic = %+v", o)
	}
}

func TestRefreshIsRateLimited(t *testing.T) {
	c := newClock()
	f := &fakeCheck{id: "db", name: "Database"}
	m := NewMonitor([]Check{f}, WithClock(c.now))
	m.Refresh(context.Background())
	m.Refresh(context.Background())
	if n := f.runs.Load(); n != 1 {
		t.Fatalf("runs = %d, want 1 within 10s", n)
	}
	c.add(11 * time.Second)
	m.Refresh(context.Background())
	if n := f.runs.Load(); n != 2 {
		t.Fatalf("runs = %d, want 2 after 10s", n)
	}
}

func TestRunChecksImmediatelyAndStopsWithContext(t *testing.T) {
	f := &fakeCheck{id: "db", name: "Database"}
	m := NewMonitor([]Check{f}, WithInterval(time.Hour))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	deadline := time.Now().Add(2 * time.Second)
	for f.runs.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if f.runs.Load() == 0 {
		t.Fatal("Run did not check at start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop")
	}
}

func TestEmptyMonitorIsNotReady(t *testing.T) {
	if NewMonitor(nil).Ready() {
		t.Fatal("a monitor with no checks must not report ready")
	}
}

func TestCancelledRoundKeepsPreviousObservation(t *testing.T) {
	c := newClock()
	f := &fakeCheck{id: "db", name: "Database"}
	m := NewMonitor([]Check{f}, WithClock(c.now), WithTimeout(5*time.Second))
	m.round(context.Background())
	before := m.Snapshot()[0]
	if before.State != Healthy {
		t.Fatalf("before = %+v", before)
	}
	f.delay = time.Second
	c.add(time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(20 * time.Millisecond); cancel() }()
	m.round(ctx)
	after := m.Snapshot()[0]
	if after.State != Healthy || !after.CheckedAt.Equal(before.CheckedAt) {
		t.Fatalf("after = %+v, want unchanged %+v", after, before)
	}
	if !m.Ready() {
		t.Fatal("ready flipped by a cancelled round")
	}
}

func TestRefreshWithCancelledContextStillChecks(t *testing.T) {
	f := &fakeCheck{id: "db", name: "Database"}
	m := NewMonitor([]Check{f})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m.Refresh(ctx)
	if f.runs.Load() != 1 {
		t.Fatalf("runs = %d, want 1", f.runs.Load())
	}
	if o := m.Snapshot()[0]; o.State != Healthy {
		t.Fatalf("obs = %+v", o)
	}
}

func TestDuplicateIDPanics(t *testing.T) {
	defer func() {
		r := recover()
		if r == nil || !strings.Contains(r.(string), "duplicate") {
			t.Fatalf("recover = %v", r)
		}
	}()
	NewMonitor([]Check{&fakeCheck{id: "a"}, &fakeCheck{id: "a"}})
}

func TestNonPositiveOptionsFallBackToDefaults(t *testing.T) {
	f := &fakeCheck{id: "db", name: "Database"}
	m := NewMonitor([]Check{f}, WithInterval(0), WithTimeout(-1), WithStale(0))
	if m.interval != 30*time.Second || m.timeout != 5*time.Second || m.stale != 90*time.Second {
		t.Fatalf("durations = %v %v %v", m.interval, m.timeout, m.stale)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop")
	}
}

func TestDetailIsCopied(t *testing.T) {
	d := map[string]string{"k": "v"}
	m := NewMonitor([]Check{&fakeCheck{id: "db", name: "Database", detail: d}})
	m.round(context.Background())
	d["k"] = "changed"
	if got := m.Snapshot()[0].Detail["k"]; got != "v" {
		t.Fatalf("detail shared with check: %q", got)
	}
}

type flakyStart struct{ runs atomic.Int32 }

func (*flakyStart) ID() string   { return "builds" }
func (*flakyStart) Name() string { return "Builds" }
func (f *flakyStart) Run(context.Context) (map[string]string, error) {
	if f.runs.Add(1) == 1 {
		return nil, errors.New("not started")
	}
	return nil, nil
}

func TestRunRetriesUnhealthyFirstRound(t *testing.T) {
	f := &flakyStart{}
	m := NewMonitor([]Check{f}, WithInterval(time.Hour), WithRetryDelay(20*time.Millisecond))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.Run(ctx)
	deadline := time.Now().Add(2 * time.Second)
	for !m.Ready() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !m.Ready() || f.runs.Load() != 2 {
		t.Fatalf("ready = %v, runs = %d", m.Ready(), f.runs.Load())
	}
}

func TestOlderObservationDoesNotOverwriteNewer(t *testing.T) {
	c := newClock()
	m := NewMonitor([]Check{&fakeCheck{id: "db", name: "Database"}}, WithClock(c.now))
	t0 := c.now()
	m.store(Observation{Component: "db", State: Healthy, CheckedAt: t0.Add(time.Second)})
	m.store(Observation{Component: "db", State: Degraded, CheckedAt: t0})
	if got := byID(m.Snapshot())["db"]; got.State != Healthy {
		t.Fatalf("older result overwrote newer: %+v", got)
	}
}

type advisoryCheck struct{ *fakeCheck }

func (advisoryCheck) Advisory() {}

func TestAdvisoryChecksDoNotAffectReady(t *testing.T) {
	bad := &fakeCheck{id: "data", name: "Data", err: errors.New("old")}
	m := NewMonitor([]Check{&fakeCheck{id: "api", name: "API"}, advisoryCheck{bad}})
	m.round(context.Background())
	if got := m.Snapshot()[1]; got.State != Degraded || !m.Ready() {
		t.Errorf("advisory component = %+v, ready %v", got, m.Ready())
	}
	if NewMonitor([]Check{&fakeCheck{id: "api", name: "API", err: errors.New("x")}, advisoryCheck{bad}}).Ready() {
		t.Error("ready without a healthy component")
	}
}

type vulnerabilityData struct {
	at  time.Time
	err error
}

func (v vulnerabilityData) Updated() (time.Time, error) { return v.at, v.err }

func TestVulnerabilitiesCheck(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	run := func(d vulnerabilityData) (map[string]string, error) {
		return Vulnerabilities{Data: d, Now: func() time.Time { return now }}.Run(context.Background())
	}
	if detail, err := run(vulnerabilityData{at: now.Add(-3 * time.Hour)}); err != nil || detail["updated"] != "3h ago" {
		t.Errorf("fresh = %v, %v", detail, err)
	}
	if detail, err := run(vulnerabilityData{at: now.Add(-8 * 24 * time.Hour)}); err == nil || detail["updated"] != "8d ago" {
		t.Errorf("old = %v, %v", detail, err)
	}
	if _, err := run(vulnerabilityData{err: errors.New("no copy")}); err == nil {
		t.Error("a missing copy was healthy")
	}
}
