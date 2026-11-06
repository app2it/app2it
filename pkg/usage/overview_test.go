package usage

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

// perFunction returns a fixed series map per function, tracking concurrency.
type perFunction struct {
	mu       sync.Mutex
	series   map[string]map[string]Series
	fail     map[string]error
	inflight atomic.Int32
	peak     atomic.Int32
	delay    time.Duration
}

func (p *perFunction) Fetch(ctx context.Context, fn string, _, _ time.Time, _ time.Duration, _ []Query) (map[string]Series, error) {
	n := p.inflight.Add(1)
	defer p.inflight.Add(-1)
	for {
		old := p.peak.Load()
		if n <= old || p.peak.CompareAndSwap(old, n) {
			break
		}
	}
	if p.delay > 0 {
		select {
		case <-time.After(p.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.fail[fn]; err != nil {
		return nil, err
	}
	return p.series[fn], nil
}

// ovStore serves deployments per project (all live) and a distinct count.
type ovStore struct {
	deps        map[string][]*models.Deployment
	listErr     map[string]error
	distinct    int
	distinctErr error
	calls       *atomic.Int32 // AppVisitDistinct calls, when non-nil
}

func (s ovStore) AppVisitCounts(context.Context, string, time.Time, time.Time) ([]store.DayCount, int, error) {
	return nil, 0, nil
}
func (s ovStore) ListDeploymentsByProject(_ context.Context, id string) ([]*models.Deployment, error) {
	if err := s.listErr[id]; err != nil {
		return nil, err
	}
	return s.deps[id], nil
}
func (s ovStore) GetSetting(context.Context, string) (string, error) { return "", store.ErrNotFound }
func (s ovStore) AppVisitDistinct(context.Context, []string, time.Time, time.Time) (int, error) {
	if s.calls != nil {
		s.calls.Add(1)
	}
	return s.distinct, s.distinctErr
}

func liveDeps(at time.Time) []*models.Deployment {
	return []*models.Deployment{{ID: "d", Status: models.StatusReady, FunctionARN: "arn:x", CreatedAt: at}}
}

func TestOverviewTotalsRowsAttentionAndOrgs(t *testing.T) {
	h := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	long := now0.Add(-40 * 24 * time.Hour)
	failedAt := now0.Add(-2 * time.Hour)
	m := &perFunction{
		series: map[string]map[string]Series{
			"f-busy":   {"req": {h: 200}, "e5": {h: 20}}, // 10% errors over 200 requests
			"f-small":  {"req": {h: 10}, "e5": {h: 5}},   // 50% but under 20 requests: not flagged
			"f-idle":   {},                               // live, zero requests
			"f-broken": nil,
		},
		fail: map[string]error{"f-broken": errors.New("dial tcp: refused")},
	}
	st := ovStore{distinct: 4, deps: map[string][]*models.Deployment{
		"p-busy":   append(liveDeps(long), &models.Deployment{ID: "x", Status: models.StatusFailed, CreatedAt: failedAt}),
		"p-small":  liveDeps(long),
		"p-idle":   liveDeps(long),
		"p-broken": liveDeps(long),
		"p-new":    nil, // no deployments yet: not flagged
	}}
	svc := &Service{Metrics: m, Store: st, Now: func() time.Time { return now0 }}
	ov, err := svc.Overview(context.Background(), OverviewRequest{Scope: "admin", Range: Range24h, ByOrg: true, Projects: []OverviewProject{
		{ID: "p-busy", Slug: "busy", Name: "Busy", OrgID: "o1", OrgName: "One", Function: "f-busy"},
		{ID: "p-small", Slug: "small", Name: "Small", OrgID: "o1", OrgName: "One", Function: "f-small"},
		{ID: "p-idle", Slug: "idle", Name: "Idle", OrgID: "o2", OrgName: "Two", Function: "f-idle"},
		{ID: "p-broken", Slug: "broken", Name: "Broken", OrgID: "o2", OrgName: "Two", Function: "f-broken"},
		{ID: "p-new", Slug: "new", Name: "New", OrgID: "o2", OrgName: "Two", Function: "f-new"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	tot := ov.Totals
	if tot.Requests != 210 || tot.Errors5xx != 25 || tot.People == nil || *tot.People != 4 || tot.ProjectsTotal != 5 || tot.ProjectsCounted != 3 {
		t.Fatalf("totals = %+v", tot)
	}
	if tot.Deployments != 1 || tot.Failed != 1 { // only p-busy's failed deployment finished in the 24h window
		t.Fatalf("deploy totals = %+v", tot)
	}
	if len(ov.Requests) != 24 || ov.Requests[len(ov.Requests)-1].Value != 210 {
		t.Fatalf("trend last = %v", ov.Requests[len(ov.Requests)-1])
	}
	if ov.Projects[0].Slug != "busy" || ov.Projects[1].Slug != "small" {
		t.Fatalf("order = %s, %s", ov.Projects[0].Slug, ov.Projects[1].Slug)
	}
	got := map[string]string{}
	for _, a := range ov.Attention {
		got[a.Slug+"/"+a.Reason] = a.Detail
	}
	for _, want := range []string{"busy/errors", "busy/failed_deployments", "idle/idle", "broken/traffic_unavailable"} {
		if _, ok := got[want]; !ok {
			t.Fatalf("attention missing %s; got %v", want, got)
		}
	}
	for _, not := range []string{"small/errors", "new/idle", "new/traffic_unavailable"} {
		if _, ok := got[not]; ok {
			t.Fatalf("attention should not include %s", not)
		}
	}
	if len(ov.ByOrg) != 2 || ov.ByOrg[0].OrgID != "o1" || ov.ByOrg[0].Requests != 210 || ov.ByOrg[1].Projects != 3 {
		t.Fatalf("by org = %+v", ov.ByOrg)
	}
	var broken ProjectRow
	for _, r := range ov.Projects {
		if r.Slug == "broken" {
			broken = r
		}
	}
	if broken.TrafficError != "unavailable" {
		t.Fatalf("broken row = %+v", broken)
	}
}

func TestOverviewCapsConcurrencyAndCaches(t *testing.T) {
	m := &perFunction{series: map[string]map[string]Series{}, delay: 20 * time.Millisecond}
	deps := map[string][]*models.Deployment{}
	var projects []OverviewProject
	for i := 0; i < 20; i++ {
		id := string(rune('a'+i)) + "-p"
		deps[id] = liveDeps(now0.Add(-48 * time.Hour))
		projects = append(projects, OverviewProject{ID: id, Slug: id, Function: "f-" + id})
	}
	clock := now0
	var calls atomic.Int32
	svc := &Service{Metrics: m, Store: ovStore{deps: deps, calls: &calls}, Now: func() time.Time { return clock }}
	req := OverviewRequest{Scope: "admin", Range: Range7d, Projects: projects}
	if _, err := svc.Overview(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if p := m.peak.Load(); p > 8 {
		t.Fatalf("peak concurrency = %d, want <= 8", p)
	}
	m.peak.Store(0)
	if _, err := svc.Overview(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if m.peak.Load() != 0 {
		t.Fatal("second overview within a minute should come from cache")
	}
	if calls.Load() != 1 {
		t.Fatalf("distinct calls after cached overview = %d, want 1", calls.Load())
	}
	clock = clock.Add(2 * time.Minute) // overview expired; project reports still cached (5 min)
	if _, err := svc.Overview(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if m.peak.Load() != 0 {
		t.Fatal("project reports should still be cached after the overview expires")
	}
	if calls.Load() != 2 {
		t.Fatalf("distinct calls after expiry = %d, want 2", calls.Load())
	}
}

func TestOverviewEmptyScope(t *testing.T) {
	svc := &Service{Store: ovStore{}, Now: func() time.Time { return now0 }}
	ov, err := svc.Overview(context.Background(), OverviewRequest{Scope: "org:o9", Range: Range30d})
	if err != nil || ov.Totals.ProjectsTotal != 0 || len(ov.Projects) != 0 || ov.Totals.ErrorRate != nil {
		t.Fatalf("empty = %+v %v", ov, err)
	}
}

func manyProjects(n int) (map[string][]*models.Deployment, []OverviewProject) {
	deps := map[string][]*models.Deployment{}
	var ps []OverviewProject
	for i := 0; i < n; i++ {
		id := string(rune('a'+i)) + "-p"
		deps[id] = liveDeps(now0.Add(-48 * time.Hour))
		ps = append(ps, OverviewProject{ID: id, Slug: id, Function: "f-" + id})
	}
	return deps, ps
}

func TestOverviewBuildTimeoutBoundsFanOut(t *testing.T) {
	m := &perFunction{series: map[string]map[string]Series{}, delay: 200 * time.Millisecond}
	deps, ps := manyProjects(20)
	svc := &Service{Metrics: m, Store: ovStore{deps: deps}, Now: func() time.Time { return now0 }, overviewTimeout: 50 * time.Millisecond}
	start := time.Now()
	ov, err := svc.Overview(context.Background(), OverviewRequest{Scope: "admin", Range: Range7d, Projects: ps})
	if err != nil {
		t.Fatal(err)
	}
	if el := time.Since(start); el > 400*time.Millisecond {
		t.Fatalf("overview took %v; three waves of fetches would take 600ms", el)
	}
	unavailable := 0
	for _, r := range ov.Projects {
		if r.TrafficError == "report unavailable" {
			unavailable++
		}
	}
	if unavailable == 0 {
		t.Fatal("expected some rows unavailable after the build timeout")
	}
}

func TestOverviewCancelledCallerReturnsPromptly(t *testing.T) {
	m := &perFunction{series: map[string]map[string]Series{}, delay: 200 * time.Millisecond}
	deps, ps := manyProjects(4)
	svc := &Service{Metrics: m, Store: ovStore{deps: deps}, Now: func() time.Time { return now0 }}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(20*time.Millisecond, cancel)
	start := time.Now()
	_, err := svc.Overview(ctx, OverviewRequest{Scope: "admin", Range: Range7d, Projects: ps})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if el := time.Since(start); el > 150*time.Millisecond {
		t.Fatalf("cancelled overview took %v", el)
	}
	// The shared build keeps going and caches, so a later call is served from it.
	time.Sleep(400 * time.Millisecond)
	m.peak.Store(0)
	if _, err := svc.Overview(context.Background(), OverviewRequest{Scope: "admin", Range: Range7d, Projects: ps}); err != nil {
		t.Fatal(err)
	}
	if m.peak.Load() != 0 {
		t.Fatal("detached build should have cached its overview")
	}
}

func TestOverviewDistinctErrorLeavesPeopleNil(t *testing.T) {
	deps, ps := manyProjects(1)
	svc := &Service{Metrics: &perFunction{series: map[string]map[string]Series{}}, Store: ovStore{deps: deps, distinctErr: errors.New("db down")}, Now: func() time.Time { return now0 }}
	ov, err := svc.Overview(context.Background(), OverviewRequest{Scope: "admin", Range: Range7d, Projects: ps})
	if err != nil {
		t.Fatal(err)
	}
	if ov.Totals.People != nil || ov.Totals.ProjectsTotal != 1 {
		t.Fatalf("totals = %+v", ov.Totals)
	}
}

func TestOverviewListDeploymentsFailureIsUnavailable(t *testing.T) {
	deps, ps := manyProjects(2)
	st := ovStore{deps: deps, listErr: map[string]error{ps[0].ID: errors.New("db down")}}
	svc := &Service{Metrics: &perFunction{series: map[string]map[string]Series{}}, Store: st, Now: func() time.Time { return now0 }}
	ov, err := svc.Overview(context.Background(), OverviewRequest{Scope: "admin", Range: Range7d, Projects: ps})
	if err != nil {
		t.Fatal(err)
	}
	var row ProjectRow
	for _, r := range ov.Projects {
		if r.Slug == ps[0].Slug {
			row = r
		}
	}
	if row.TrafficError != "report unavailable" {
		t.Fatalf("row = %+v", row)
	}
	found := false
	for _, a := range ov.Attention {
		if a.Slug == ps[0].Slug && a.Reason == "traffic_unavailable" {
			found = true
		}
	}
	if !found || ov.Totals.ProjectsCounted != 1 {
		t.Fatalf("attention = %+v totals = %+v", ov.Attention, ov.Totals)
	}
}

func TestOverviewTrendCoversWindowForRecentProject(t *testing.T) {
	h := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	m := &perFunction{series: map[string]map[string]Series{"f-new": {"req": {h: 7}}}}
	st := ovStore{deps: map[string][]*models.Deployment{"p": liveDeps(now0.Add(-3 * time.Hour))}}
	svc := &Service{Metrics: m, Store: st, Now: func() time.Time { return now0 }}
	ov, err := svc.Overview(context.Background(), OverviewRequest{Scope: "admin", Range: Range24h, Projects: []OverviewProject{{ID: "p", Slug: "p", Function: "f-new"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(ov.Requests) != 24 {
		t.Fatalf("trend has %d buckets, want 24", len(ov.Requests))
	}
	if ov.Requests[0].Value != 0 || !ov.Requests[0].At.Equal(ov.From) {
		t.Fatalf("first bucket = %+v, from %v", ov.Requests[0], ov.From)
	}
	if last := ov.Requests[23]; last.Value != 7 || !last.At.Equal(h) {
		t.Fatalf("last bucket = %+v", last)
	}
}

func TestOverviewMetricsNotConfigured(t *testing.T) {
	deps, ps := manyProjects(2)
	svc := &Service{Store: ovStore{deps: deps}, Now: func() time.Time { return now0 }}
	ov, err := svc.Overview(context.Background(), OverviewRequest{Scope: "admin", Range: Range7d, Projects: ps})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, a := range ov.Attention {
		if a.Reason == "traffic_unavailable" && a.Detail == "This installation does not read app metrics" {
			n++
		}
	}
	if n != 2 || ov.Totals.ProjectsCounted != 0 {
		t.Fatalf("attention = %+v totals = %+v", ov.Attention, ov.Totals)
	}
}

func TestOverviewTimedOutBuildIsNotCached(t *testing.T) {
	m := &perFunction{series: map[string]map[string]Series{}, delay: 200 * time.Millisecond}
	deps, ps := manyProjects(20)
	var calls atomic.Int32
	svc := &Service{Metrics: m, Store: ovStore{deps: deps, calls: &calls}, Now: func() time.Time { return now0 }, overviewTimeout: 30 * time.Millisecond}
	req := OverviewRequest{Scope: "admin", Range: Range7d, Projects: ps}
	for i := 0; i < 2; i++ {
		if _, err := svc.Overview(context.Background(), req); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("AppVisitDistinct calls = %d, want 2 (timed-out overview must not be cached)", calls.Load())
	}
}

func TestTrafficDetail(t *testing.T) {
	for in, want := range map[string]string{
		"not configured":                        "This installation does not read app metrics",
		"unavailable":                           "Traffic could not be read",
		"CloudWatch is busy; try again shortly": "Traffic unavailable: CloudWatch is busy; try again shortly",
	} {
		if got := trafficDetail(in); got != want {
			t.Errorf("trafficDetail(%q) = %q, want %q", in, got, want)
		}
	}
}
