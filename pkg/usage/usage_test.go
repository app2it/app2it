package usage

import (
	"context"
	"errors"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
	"github.com/aws/smithy-go"
)

var now0 = time.Date(2026, 11, 3, 12, 30, 0, 0, time.UTC)

func TestReportPeopleWhenVisitsExistEvenIfUnprotected(t *testing.T) {
	d := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	with := fakeStore{deps: liveDeploys(), visits: []store.DayCount{{Day: d, People: 3}}, distinct: 3}
	r, err := (&Service{Store: with, Now: func() time.Time { return now0 }}).Report(context.Background(), Request{ProjectID: "prj", Function: "f", Range: Range7d})
	if err != nil || r.People == nil || r.People.Distinct != 3 || r.People.RecordedSince == nil {
		t.Fatalf("unprotected with visits = %+v %v", r.People, err)
	}
	without := fakeStore{deps: liveDeploys()}
	r, err = (&Service{Store: without, Now: func() time.Time { return now0 }}).Report(context.Background(), Request{ProjectID: "prj", Function: "f", Range: Range7d})
	if err != nil || r.People != nil {
		t.Fatalf("unprotected without visits = %+v %v", r.People, err)
	}
}

type fakeMetrics struct {
	series map[string]Series
	err    error
	calls  atomic.Int32
	mu     sync.Mutex
	last   []Query
	block  chan struct{}
}

func (f *fakeMetrics) Fetch(_ context.Context, fn string, from, to time.Time, step time.Duration, qs []Query) (map[string]Series, error) {
	f.calls.Add(1)
	f.mu.Lock()
	f.last = qs
	f.mu.Unlock()
	if f.block != nil {
		<-f.block
	}
	return f.series, f.err
}

type fakeStore struct {
	visits   []store.DayCount
	distinct int
	deps     []*models.Deployment
	prices   string
	// distinctAll is returned by AppVisitDistinct.
	distinctAll int
}

func (f fakeStore) AppVisitCounts(context.Context, string, time.Time, time.Time) ([]store.DayCount, int, error) {
	return f.visits, f.distinct, nil
}
func (f fakeStore) ListDeploymentsByProject(context.Context, string) ([]*models.Deployment, error) {
	return f.deps, nil
}
func (f fakeStore) GetSetting(context.Context, string) (string, error) {
	if f.prices == "" {
		return "", store.ErrNotFound
	}
	return f.prices, nil
}

func (f fakeStore) AppVisitDistinct(context.Context, []string, time.Time, time.Time) (int, error) {
	return f.distinctAll, nil
}

func ptime(t time.Time) *time.Time { return &t }

func liveDeploys() []*models.Deployment {
	start := now0.Add(-3 * time.Hour)
	return []*models.Deployment{
		{ID: "d1", Status: models.StatusReady, FunctionARN: "arn:x", CreatedAt: now0.Add(-30 * 24 * time.Hour)},
		{ID: "d2", Status: models.StatusReady, FunctionARN: "arn:y", CreatedAt: start, StartedAt: ptime(start), CompletedAt: ptime(start.Add(40 * time.Second))},
		{ID: "d3", Status: models.StatusFailed, CreatedAt: start.Add(time.Hour), StartedAt: ptime(start.Add(time.Hour)), CompletedAt: ptime(start.Add(time.Hour + 20*time.Second))},
	}
}

func TestWindows(t *testing.T) {
	for _, tc := range []struct {
		r        Range
		from, to time.Time
		step     time.Duration
	}{
		{Range24h, time.Date(2026, 11, 2, 13, 0, 0, 0, time.UTC), time.Date(2026, 11, 3, 13, 0, 0, 0, time.UTC), time.Hour},
		{Range7d, time.Date(2026, 10, 27, 18, 0, 0, 0, time.UTC), time.Date(2026, 11, 3, 18, 0, 0, 0, time.UTC), 6 * time.Hour},
		{Range30d, time.Date(2026, 10, 5, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 4, 0, 0, 0, 0, time.UTC), 24 * time.Hour},
	} {
		from, to, step := tc.r.Window(now0)
		if !from.Equal(tc.from) || !to.Equal(tc.to) || step != tc.step {
			t.Fatalf("%s window = %v..%v step %v, want %v..%v step %v", tc.r, from, to, step, tc.from, tc.to, tc.step)
		}
	}
	if r, err := ParseRange(""); err != nil || r != Range7d {
		t.Fatalf("default range = %q %v", r, err)
	}
	if _, err := ParseRange("90d"); err == nil {
		t.Fatal("90d should be rejected")
	}
}

func TestReportTrafficTotalsZeroFillAndCost(t *testing.T) {
	h0 := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	m := &fakeMetrics{series: map[string]Series{
		"req":    {h0: 100, h0.Add(-time.Hour): 50},
		"e5":     {h0: 3},
		"cpu":    {h0: 3000, h0.Add(-time.Hour): 1500}, // ms
		"active": {h0: 3_600_000},                      // ms = 1 hour
		"mem":    {h0: 512, h0.Add(-time.Hour): 256},   // MB, peak 512
		"bytes":  {h0: 2048},
	}}
	svc := &Service{Metrics: m, Store: fakeStore{deps: liveDeploys()}, Now: func() time.Time { return now0 }}
	r, err := svc.Report(context.Background(), Request{ProjectID: "prj", Function: "appit-prj", Range: Range24h, WithCost: true})
	if err != nil {
		t.Fatal(err)
	}
	if r.Traffic == nil || len(r.Traffic.Requests) != 24 {
		t.Fatalf("traffic = %+v", r.Traffic)
	}
	tot := r.Traffic.Totals
	if tot.Requests != 150 || tot.Errors5xx != 3 || tot.Errors4xx != 0 || tot.BytesServed != 2048 {
		t.Fatalf("totals = %+v", tot)
	}
	if tot.ErrorRate == nil || *tot.ErrorRate != 0.02 || tot.CPUMsPerRequest == nil || *tot.CPUMsPerRequest != 30 {
		t.Fatalf("rates = %v %v", tot.ErrorRate, tot.CPUMsPerRequest)
	}
	// Zero-filled buckets: the hour before the two data points is 0.
	if v := r.Traffic.Requests[len(r.Traffic.Requests)-3].Value; v != 0 {
		t.Fatalf("zero-fill = %v", v)
	}
	// Cost: 150/1e6*0.30 + 4.5s*0.0000276944 + 0.5GB*3600s*0.0000036667
	want := 150.0/1e6*0.30 + 4.5*0.0000276944 + 0.5*3600*0.0000036667
	if r.Cost == nil || math.Abs(r.Cost.TotalUSD-want) > 1e-12 || r.Cost.Prices.Source == "" {
		t.Fatalf("cost = %+v, want total %v", r.Cost, want)
	}
	if len(m.last) != len(trafficQueries) {
		t.Fatalf("queries = %d", len(m.last))
	}
}

func TestReportOmitsCostAndPeopleWhenNotAllowed(t *testing.T) {
	svc := &Service{Metrics: &fakeMetrics{series: map[string]Series{}}, Store: fakeStore{deps: liveDeploys()}, Now: func() time.Time { return now0 }}
	r, err := svc.Report(context.Background(), Request{ProjectID: "prj", Function: "f", Range: Range7d})
	if err != nil || r.Cost != nil || r.People != nil {
		t.Fatalf("report = %+v %v", r, err)
	}
}

func TestReportPeopleAndDeploys(t *testing.T) {
	d := func(n int) time.Time { return time.Date(2026, 11, 3-n, 0, 0, 0, 0, time.UTC) }
	st := fakeStore{deps: liveDeploys(), visits: []store.DayCount{{Day: d(1), People: 4}, {Day: d(0), People: 2}}, distinct: 5}
	svc := &Service{Store: st, Now: func() time.Time { return now0 }}
	r, err := svc.Report(context.Background(), Request{ProjectID: "prj", Function: "f", Range: Range7d, Protected: true})
	if err != nil {
		t.Fatal(err)
	}
	if r.People == nil || r.People.Distinct != 5 || len(r.People.Daily) != 8 || r.People.RecordedSince == nil || !r.People.RecordedSince.Equal(d(1)) {
		t.Fatalf("people = %+v", r.People)
	}
	if r.People.Daily[len(r.People.Daily)-1].Value != 2 {
		t.Fatalf("today = %v", r.People.Daily[len(r.People.Daily)-1])
	}
	if r.Deploys.Count != 2 || r.Deploys.Failed != 1 || r.Deploys.FailureRate == nil || *r.Deploys.FailureRate != 0.5 {
		t.Fatalf("deploys = %+v", r.Deploys)
	}
	if r.Deploys.MedianBuildSeconds == nil || *r.Deploys.MedianBuildSeconds != 40 {
		t.Fatalf("median = %v", r.Deploys.MedianBuildSeconds)
	}
	if r.Traffic != nil || r.TrafficError != "not configured" {
		t.Fatalf("traffic without metrics = %+v %q", r.Traffic, r.TrafficError)
	}
}

func TestReportWithoutLiveDeploymentMakesNoCall(t *testing.T) {
	m := &fakeMetrics{}
	svc := &Service{Metrics: m, Store: fakeStore{}, Now: func() time.Time { return now0 }}
	r, err := svc.Report(context.Background(), Request{ProjectID: "prj", Function: "f", Range: Range24h})
	if err != nil || m.calls.Load() != 0 || r.TrafficError != "no deployments yet" {
		t.Fatalf("report = %+v %v calls %d", r, err, m.calls.Load())
	}
}

func TestReportCachesAndExpires(t *testing.T) {
	clock := now0
	m := &fakeMetrics{series: map[string]Series{}}
	svc := &Service{Metrics: m, Store: fakeStore{deps: liveDeploys()}, Now: func() time.Time { return clock }}
	req := Request{ProjectID: "prj", Function: "f", Range: Range24h}
	for i := 0; i < 3; i++ {
		if _, err := svc.Report(context.Background(), req); err != nil {
			t.Fatal(err)
		}
	}
	if n := m.calls.Load(); n != 1 {
		t.Fatalf("calls = %d, want 1 (cached)", n)
	}
	clock = clock.Add(6 * time.Minute)
	_, _ = svc.Report(context.Background(), req)
	if n := m.calls.Load(); n != 2 {
		t.Fatalf("calls = %d, want 2 after expiry", n)
	}
	req.WithCost = true // a different cache key
	_, _ = svc.Report(context.Background(), req)
	if n := m.calls.Load(); n != 3 {
		t.Fatalf("calls = %d, want 3 for the cost view", n)
	}
}

func TestReportTrafficErrorsAreReadableAndNotCached(t *testing.T) {
	m := &fakeMetrics{err: &smithy.GenericAPIError{Code: "ThrottlingException", Message: "slow down"}}
	svc := &Service{Metrics: m, Store: fakeStore{deps: liveDeploys()}, Now: func() time.Time { return now0 }}
	req := Request{ProjectID: "prj", Function: "f", Range: Range24h}
	r, err := svc.Report(context.Background(), req)
	if err != nil || r.Traffic != nil || r.TrafficError != "CloudWatch is busy; try again shortly" {
		t.Fatalf("throttled = %+v %v", r, err)
	}
	m.err = &smithy.GenericAPIError{Code: "AccessDeniedException"}
	r, _ = svc.Report(context.Background(), req)
	if r.TrafficError != "AccessDeniedException" || m.calls.Load() != 2 {
		t.Fatalf("denied = %q calls %d (failed reports must not be cached)", r.TrafficError, m.calls.Load())
	}
	m.err = errors.New("dial tcp: refused")
	r, _ = svc.Report(context.Background(), req)
	if r.TrafficError != "unavailable" {
		t.Fatalf("other = %q", r.TrafficError)
	}
}

func TestPricesFromSettings(t *testing.T) {
	svc := &Service{Store: fakeStore{deps: liveDeploys(), prices: `{"requests_per_million":1,"cpu_per_vcpu_second":0,"memory_per_gb_second":0,"source":"contract","as_of":"2026-12-01"}`},
		Metrics: &fakeMetrics{series: map[string]Series{"req": {time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC): 2_000_000}}}, Now: func() time.Time { return now0 }}
	r, err := svc.Report(context.Background(), Request{ProjectID: "prj", Function: "f", Range: Range24h, WithCost: true})
	if err != nil || r.Cost == nil || r.Cost.TotalUSD != 2 || r.Cost.Prices.Source != "contract" {
		t.Fatalf("cost = %+v %v", r.Cost, err)
	}
	if err := (Prices{RequestsPerMillion: -1}).Check(); err == nil {
		t.Fatal("negative price accepted")
	}
	if err := (Prices{RequestsPerMillion: math.Inf(1)}).Check(); err == nil {
		t.Fatal("infinite price accepted")
	}
}

func TestFirstDeploymentTrimsSeries(t *testing.T) {
	at := now0.Add(-3 * time.Hour)
	deps := []*models.Deployment{{ID: "d", Status: models.StatusReady, FunctionARN: "a", CreatedAt: at}}
	svc := &Service{Metrics: &fakeMetrics{series: map[string]Series{"req": {time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC): 7}}}, Store: fakeStore{deps: deps}, Now: func() time.Time { return now0 }}
	r, err := svc.Report(context.Background(), Request{ProjectID: "p", Function: "f", Range: Range24h})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Traffic.Requests) != 4 || len(r.Deploys.Series) != 4 || r.Traffic.Totals.Requests != 7 {
		t.Fatalf("series %d/%d totals %+v", len(r.Traffic.Requests), len(r.Deploys.Series), r.Traffic.Totals)
	}
	if !r.From.Equal(time.Date(2026, 11, 2, 13, 0, 0, 0, time.UTC)) {
		t.Fatalf("from = %v", r.From)
	}
}

func TestCancelledContextStillYieldsReport(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	svc := &Service{Metrics: &fakeMetrics{series: map[string]Series{}}, Store: fakeStore{deps: liveDeploys()}, Now: func() time.Time { return now0 }}
	if r, err := svc.Report(ctx, Request{ProjectID: "p", Function: "f", Range: Range24h}); err != nil || r.Traffic == nil {
		t.Fatalf("report = %+v %v", r, err)
	}
}

func TestConcurrentMissesShareOneBuild(t *testing.T) {
	m := &fakeMetrics{series: map[string]Series{}, block: make(chan struct{})}
	svc := &Service{Metrics: m, Store: fakeStore{deps: liveDeploys()}, Now: func() time.Time { return now0 }}
	const n = 8
	out := make([]*Report, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i], _ = svc.Report(context.Background(), Request{ProjectID: "p", Function: "f", Range: Range24h})
		}()
	}
	for m.calls.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	close(m.block)
	wg.Wait()
	if m.calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", m.calls.Load())
	}
	for _, r := range out {
		if r == nil || r != out[0] {
			t.Fatal("callers got different reports")
		}
	}
}

type rangeStore struct {
	fakeStore
	old time.Time
}

func (f rangeStore) AppVisitCounts(_ context.Context, _ string, from, to time.Time) ([]store.DayCount, int, error) {
	if !from.After(f.old) && f.old.Before(to) {
		return []store.DayCount{{Day: f.old, People: 1}}, 1, nil
	}
	return nil, 0, nil
}

func TestRecordedSinceSpansRetention(t *testing.T) {
	old := time.Date(2026, 10, 24, 0, 0, 0, 0, time.UTC)
	svc := &Service{Store: rangeStore{fakeStore{deps: liveDeploys()}, old}, Now: func() time.Time { return now0 }}
	r, err := svc.Report(context.Background(), Request{ProjectID: "p", Function: "f", Range: Range24h, Protected: true})
	if err != nil || r.People.RecordedSince == nil || !r.People.RecordedSince.Equal(old) {
		t.Fatalf("people = %+v %v", r.People, err)
	}
}

func TestNextOnlyTrafficHasCPUPerRequestButNoErrorRate(t *testing.T) {
	h0 := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	m := &fakeMetrics{series: map[string]Series{"req_next": {h0: 10}, "cpu": {h0: 100}}}
	svc := &Service{Metrics: m, Store: fakeStore{deps: liveDeploys()}, Now: func() time.Time { return now0 }}
	r, _ := svc.Report(context.Background(), Request{ProjectID: "p", Function: "f", Range: Range24h})
	tot := r.Traffic.Totals
	if tot.ErrorRate != nil || tot.CPUMsPerRequest == nil || *tot.CPUMsPerRequest != 10 {
		t.Fatalf("totals = %+v", tot)
	}
}

func TestPricesLenientAndNoDeploymentsNotCached(t *testing.T) {
	ctx := context.Background()
	p, custom, err := LoadPrices(ctx, fakeStore{prices: `{"requests_per_million":2}`})
	if err != nil || !custom || p.RequestsPerMillion != 2 || p.CPUPerVCPUSecond != DefaultPrices.CPUPerVCPUSecond {
		t.Fatalf("partial = %+v %v %v", p, custom, err)
	}
	for _, raw := range []string{`{bad`, `{"requests_per_million":-1}`} {
		if p, custom, err := LoadPrices(ctx, fakeStore{prices: raw}); err != nil || custom || p != DefaultPrices {
			t.Fatalf("%s = %+v %v %v", raw, p, custom, err)
		}
	}
	long := make([]byte, 201)
	for i := range long {
		long[i] = 'x'
	}
	if (Prices{Source: string(long)}).Check() == nil {
		t.Fatal("long source accepted")
	}
	m := &fakeMetrics{}
	svc := &Service{Metrics: m, Store: fakeStore{}, Now: func() time.Time { return now0 }}
	for i := 0; i < 2; i++ {
		_, _ = svc.Report(ctx, Request{ProjectID: "p", Function: "f", Range: Range24h})
	}
	svc.mu.Lock()
	n := len(svc.cache)
	svc.mu.Unlock()
	if n != 0 {
		t.Fatalf("cache has %d entries", n)
	}
}

func TestReportFailedMetricQueryIsReportedAndNotCached(t *testing.T) {
	m := &fakeMetrics{err: &QueryError{ID: "req", Status: types.StatusCodeInternalError}}
	svc := &Service{Metrics: m, Store: fakeStore{deps: liveDeploys()}, Now: func() time.Time { return now0 }}
	req := Request{ProjectID: "prj", Function: "f", Range: Range24h}
	r, err := svc.Report(context.Background(), req)
	if err != nil || r.Traffic != nil || r.TrafficError != "CloudWatch could not read metrics (InternalError)" {
		t.Fatalf("report = %+v %v", r, err)
	}
	svc.Report(context.Background(), req)
	if m.calls.Load() != 2 {
		t.Fatalf("calls = %d, failed reports must not be cached", m.calls.Load())
	}
}
