package usage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"sort"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/aws/smithy-go"
	"golang.org/x/sync/singleflight"

	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

type Range string

const (
	Range24h Range = "24h"
	Range7d  Range = "7d"
	Range30d Range = "30d"
)

// ParseRange accepts 24h, 7d or 30d; empty means 7d.
func ParseRange(s string) (Range, error) {
	switch r := Range(s); r {
	case "":
		return Range7d, nil
	case Range24h, Range7d, Range30d:
		return r, nil
	}
	return "", errors.New("range must be 24h, 7d or 30d")
}

// Window is r's UTC buckets [from, to) ending with the bucket holding now.
func (r Range) Window(now time.Time) (from, to time.Time, step time.Duration) {
	n := 28
	step = 6 * time.Hour
	switch r {
	case Range24h:
		step, n = time.Hour, 24
	case Range30d:
		step, n = 24*time.Hour, 30
	}
	to = now.UTC().Truncate(step).Add(step)
	return to.Add(-time.Duration(n) * step), to, step
}

func stepName(step time.Duration) string {
	switch step {
	case time.Hour:
		return "1h"
	case 24 * time.Hour:
		return "1d"
	}
	return "6h"
}

// Series maps bucket start to a value; keys are UTC bucket starts and missing
// buckets are zero.
type Series map[time.Time]float64

// Query is one CloudWatch metric (namespace AWS/Lambda/Web). Endpoint ""
// means function-level; Stat is Sum or Maximum.
type Query struct {
	ID, Metric, Endpoint, Stat string
}

// Metrics reads one function's metrics, a Series per query ID.
type Metrics interface {
	Fetch(ctx context.Context, function string, from, to time.Time, step time.Duration, qs []Query) (map[string]Series, error)
}

var trafficQueries = []Query{
	{"req", "ExecutedRequests", "production", "Sum"},
	{"req_next", "ExecutedRequests", "next", "Sum"},
	{"e5", "HTTPResponseStatusClass5XX", "production", "Sum"},
	{"e4", "HTTPResponseStatusClass4XX", "production", "Sum"},
	{"cpu", "EnvironmentCPUTime", "", "Sum"},            // ms
	{"active", "EnvironmentActiveTime", "", "Sum"},      // ms
	{"mem", "EnvironmentMaxMemoryUsage", "", "Maximum"}, // MB
	{"bytes", "ResponseBytes", "", "Sum"},
}

type Point struct {
	At    time.Time `json:"at"`
	Value float64   `json:"value"`
}

type TrafficTotals struct {
	Requests        float64  `json:"requests"`
	RequestsNext    float64  `json:"requests_next"`
	Errors5xx       float64  `json:"errors_5xx"`
	Errors4xx       float64  `json:"errors_4xx"`
	ErrorRate       *float64 `json:"error_rate"`
	CPUMsPerRequest *float64 `json:"cpu_ms_per_request"`
	BytesServed     float64  `json:"bytes_served"`
}

type Traffic struct {
	Requests     []Point       `json:"requests"`
	RequestsNext []Point       `json:"requests_next"`
	Errors5xx    []Point       `json:"errors_5xx"`
	Errors4xx    []Point       `json:"errors_4xx"`
	Totals       TrafficTotals `json:"totals"`
}

type People struct {
	Daily         []Point    `json:"daily"`
	Distinct      int        `json:"distinct"`
	RecordedSince *time.Time `json:"recorded_since"`
}

type Deploys struct {
	Count              int      `json:"count"`
	Failed             int      `json:"failed"`
	FailureRate        *float64 `json:"failure_rate"`
	MedianBuildSeconds *float64 `json:"median_build_seconds"`
	Series             []Point  `json:"series"`
}

type Cost struct {
	RequestsUSD float64 `json:"requests_usd"`
	CPUUSD      float64 `json:"cpu_usd"`
	MemoryUSD   float64 `json:"memory_usd"`
	TotalUSD    float64 `json:"total_usd"`
	Prices      Prices  `json:"prices"`
	Note        string  `json:"estimate_note"`
}

type Report struct {
	Range        Range     `json:"range"`
	From         time.Time `json:"from"`
	To           time.Time `json:"to"`
	Step         string    `json:"step"`
	Traffic      *Traffic  `json:"traffic"`
	TrafficError string    `json:"traffic_error,omitempty"`
	People       *People   `json:"people,omitempty"`
	Deploys      Deploys   `json:"deploys"`
	Cost         *Cost     `json:"cost,omitempty"`
}

// Prices are the per-unit list prices for the cost estimate.
type Prices struct {
	RequestsPerMillion float64 `json:"requests_per_million"`
	CPUPerVCPUSecond   float64 `json:"cpu_per_vcpu_second"`
	MemoryPerGBSecond  float64 `json:"memory_per_gb_second"`
	Source             string  `json:"source"`
	AsOf               string  `json:"as_of"`
}

// DefaultPrices: docs/research/lambda-web-functions-metrics.md.
var DefaultPrices = Prices{
	RequestsPerMillion: 0.30,
	CPUPerVCPUSecond:   0.0000276944,
	MemoryPerGBSecond:  0.0000036667,
	Source:             "aws.amazon.com/lambda/pricing, Lambda Web Functions, US East (Arm)",
	AsOf:               "2026-11-03",
}

// PricesSetting is the settings key holding custom prices as JSON.
const PricesSetting = "usage_prices"

const costNote = "Estimate from AWS list prices. Excludes data transfer, the free tier, the database and shared platform costs. Memory uses peak usage, so it may overstate."

// Check rejects negative or non-finite prices.
func (p Prices) Check() error {
	if utf8.RuneCountInString(p.Source) > 200 || utf8.RuneCountInString(p.AsOf) > 32 {
		return errors.New("price source must be at most 200 characters and as_of at most 32")
	}
	for _, v := range []float64{p.RequestsPerMillion, p.CPUPerVCPUSecond, p.MemoryPerGBSecond} {
		if v < 0 || math.IsInf(v, 0) || math.IsNaN(v) {
			return errors.New("prices must be finite and not negative")
		}
	}
	return nil
}

// Store is what reports read from appit's own records.
type Store interface {
	AppVisitCounts(ctx context.Context, projectID string, from, to time.Time) ([]store.DayCount, int, error)
	ListDeploymentsByProject(ctx context.Context, projectID string) ([]*models.Deployment, error)
	GetSetting(ctx context.Context, key string) (string, error)
	AppVisitDistinct(ctx context.Context, projectIDs []string, from, to time.Time) (int, error)
}

// LoadPrices returns the custom prices, or the defaults when none are set or
// the stored value is unusable. Fields missing from the JSON keep their defaults.
func LoadPrices(ctx context.Context, st interface {
	GetSetting(ctx context.Context, key string) (string, error)
}) (Prices, bool, error) {
	raw, err := st.GetSetting(ctx, PricesSetting)
	if errors.Is(err, store.ErrNotFound) || (err == nil && raw == "") {
		return DefaultPrices, false, nil
	}
	if err != nil {
		return Prices{}, false, err
	}
	p := DefaultPrices
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		log.Printf("usage: ignoring %s: %v", PricesSetting, err)
		return DefaultPrices, false, nil
	}
	if err := p.Check(); err != nil {
		log.Printf("usage: ignoring %s: %v", PricesSetting, err)
		return DefaultPrices, false, nil
	}
	return p, true, nil
}

// Request names a report. WithCost and Protected change what it contains.
type Request struct {
	ProjectID string
	Function  string // the project's web function name
	Range     Range
	Protected bool // appit sign-in on: always include people
	WithCost  bool
}

// Service builds reports, caching each for TTL (default 5 minutes).
type Service struct {
	Metrics Metrics // nil: traffic is "not configured"
	Store   Store
	Now     func() time.Time
	TTL     time.Duration

	mu        sync.Mutex
	cache     map[string]cached
	overviews map[string]cachedOverview
	// overviewTimeout bounds one overview build; zero means 30s (tests shorten it).
	overviewTimeout time.Duration
	group           singleflight.Group
}

type cached struct {
	at     time.Time
	report *Report
}

func (s *Service) now() time.Time {
	if s.Now == nil {
		return time.Now().UTC()
	}
	return s.Now().UTC()
}

func (s *Service) ttl() time.Duration {
	if s.TTL <= 0 {
		return 5 * time.Minute
	}
	return s.TTL
}

// Report returns req's report, from cache when fresh. The returned report is
// shared between callers; they must not modify it.
func (s *Service) Report(ctx context.Context, req Request) (*Report, error) {
	key := fmt.Sprintf("%s|%s|%t|%t", req.ProjectID, req.Range, req.Protected, req.WithCost)
	now := s.now()
	s.mu.Lock()
	if c, ok := s.cache[key]; ok && now.Sub(c.at) < s.ttl() {
		s.mu.Unlock()
		return c.report, nil
	}
	s.mu.Unlock()
	v, err, _ := s.group.Do(key, func() (any, error) {
		// The leader's cancellation must not fail the callers sharing this build.
		bctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		r, cacheable, err := s.build(bctx, req, now)
		if err == nil && cacheable {
			s.mu.Lock()
			if s.cache == nil {
				s.cache = map[string]cached{}
			}
			for k, c := range s.cache {
				if now.Sub(c.at) >= s.ttl() {
					delete(s.cache, k)
				}
			}
			s.cache[key] = cached{at: now, report: r}
			s.mu.Unlock()
		}
		return r, err
	})
	if err != nil {
		return nil, err
	}
	return v.(*Report), nil
}

func (s *Service) build(ctx context.Context, req Request, now time.Time) (*Report, bool, error) {
	from, to, step := req.Range.Window(now)
	r := &Report{Range: req.Range, From: from, To: to, Step: stepName(step)}
	deps, err := s.Store.ListDeploymentsByProject(ctx, req.ProjectID)
	if err != nil {
		return nil, false, fmt.Errorf("list deployments: %w", err)
	}
	// Buckets before the project's first deployment are omitted, not zero.
	start := from
	if first, ok := firstDeployment(deps); ok && first.After(from) {
		start = first.UTC().Truncate(step)
	}
	r.Deploys = deploys(deps, start, to, step)

	counts, distinct, err := s.Store.AppVisitCounts(ctx, req.ProjectID, from, to)
	if err != nil {
		return nil, false, fmt.Errorf("app visits: %w", err)
	}
	// People appear when sign-in is on, or when visits were recorded anyway.
	if req.Protected || distinct > 0 || len(counts) > 0 {
		r.People = people(counts, distinct, from, to)
		// RecordedSince is the earliest day with data in the retention
		// window, not just the range.
		all, _, err := s.Store.AppVisitCounts(ctx, req.ProjectID, now.Add(-VisitRetention), to)
		if err != nil {
			return nil, false, fmt.Errorf("app visits: %w", err)
		}
		if len(all) > 0 {
			first := all[0].Day
			r.People.RecordedSince = &first
		}
	}

	cacheable := true
	switch {
	case !live(deps):
		r.TrafficError, cacheable = "no deployments yet", false
	case s.Metrics == nil:
		r.TrafficError = "not configured"
	default:
		series, err := s.Metrics.Fetch(ctx, req.Function, from, to, step, trafficQueries)
		if err != nil {
			r.TrafficError, cacheable = trafficError(err), false
			break
		}
		r.Traffic = traffic(series, start, to, step)
		if req.WithCost {
			prices, _, err := LoadPrices(ctx, s.Store)
			if err != nil {
				return nil, false, err
			}
			r.Cost = cost(series, start, to, step, r.Traffic.Totals.Requests+r.Traffic.Totals.RequestsNext, prices)
		}
	}
	return r, cacheable, nil
}

func firstDeployment(deps []*models.Deployment) (time.Time, bool) {
	var first time.Time
	for i, d := range deps {
		if i == 0 || d.CreatedAt.Before(first) {
			first = d.CreatedAt
		}
	}
	return first, len(deps) > 0
}

func live(deps []*models.Deployment) bool {
	for _, d := range deps {
		if d.Status == models.StatusReady && d.FunctionARN != "" {
			return true
		}
	}
	return false
}

func trafficError(err error) string {
	var api smithy.APIError
	var qe *QueryError
	switch {
	case errors.As(err, &qe):
		return fmt.Sprintf("CloudWatch could not read metrics (%s)", qe.Status)
	case errors.As(err, &api) && (api.ErrorCode() == "ThrottlingException" || api.ErrorCode() == "Throttling"):
		return "CloudWatch is busy; try again shortly"
	case errors.As(err, &api):
		return api.ErrorCode()
	}
	return "unavailable"
}

func points(s Series, from, to time.Time, step time.Duration) ([]Point, float64) {
	norm := make(map[time.Time]float64, len(s))
	for t, v := range s {
		norm[t.UTC().Truncate(step)] += v
	}
	var out []Point
	var total float64
	for t := from; t.Before(to); t = t.Add(step) {
		v := norm[t]
		out = append(out, Point{At: t, Value: v})
		total += v
	}
	return out, total
}

func traffic(series map[string]Series, from, to time.Time, step time.Duration) *Traffic {
	t := &Traffic{}
	t.Requests, t.Totals.Requests = points(series["req"], from, to, step)
	t.RequestsNext, t.Totals.RequestsNext = points(series["req_next"], from, to, step)
	t.Errors5xx, t.Totals.Errors5xx = points(series["e5"], from, to, step)
	t.Errors4xx, t.Totals.Errors4xx = points(series["e4"], from, to, step)
	_, t.Totals.BytesServed = points(series["bytes"], from, to, step)
	_, cpu := points(series["cpu"], from, to, step)
	if t.Totals.Requests > 0 {
		rate := t.Totals.Errors5xx / t.Totals.Requests
		t.Totals.ErrorRate = &rate
	}
	if all := t.Totals.Requests + t.Totals.RequestsNext; all > 0 {
		perReq := cpu / all
		t.Totals.CPUMsPerRequest = &perReq
	}
	return t
}

func cost(series map[string]Series, from, to time.Time, step time.Duration, requests float64, p Prices) *Cost {
	_, cpuMs := points(series["cpu"], from, to, step)
	_, activeMs := points(series["active"], from, to, step)
	mem, _ := points(series["mem"], from, to, step)
	var peakMB float64
	for _, m := range mem {
		peakMB = math.Max(peakMB, m.Value)
	}
	c := &Cost{Prices: p, Note: costNote,
		RequestsUSD: requests / 1e6 * p.RequestsPerMillion,
		CPUUSD:      cpuMs / 1000 * p.CPUPerVCPUSecond,
		MemoryUSD:   peakMB / 1024 * activeMs / 1000 * p.MemoryPerGBSecond,
	}
	c.TotalUSD = c.RequestsUSD + c.CPUUSD + c.MemoryUSD
	return c
}

func people(counts []store.DayCount, distinct int, from, to time.Time) *People {
	byDay := map[time.Time]float64{}
	for _, c := range counts {
		byDay[c.Day.UTC().Truncate(24*time.Hour)] = float64(c.People)
	}
	p := &People{Distinct: distinct}
	day := 24 * time.Hour
	for t := from.Truncate(day); t.Before(to); t = t.Add(day) {
		p.Daily = append(p.Daily, Point{At: t, Value: byDay[t]})
	}
	if len(counts) > 0 {
		first := counts[0].Day
		p.RecordedSince = &first
	}
	return p
}

// deploys counts deployments created in the window. Count and the failure rate
// cover finished deployments only (READY or FAILED, so FAILED / (READY+FAILED));
// the median build time uses READY deployments only. Series counts every
// deployment created per bucket.
func deploys(deps []*models.Deployment, from, to time.Time, step time.Duration) Deploys {
	var d Deploys
	perBucket := Series{}
	var builds []float64
	for _, dep := range deps {
		if dep.CreatedAt.Before(from) || !dep.CreatedAt.Before(to) {
			continue
		}
		perBucket[dep.CreatedAt.UTC().Truncate(step)]++
		failed := dep.Status == models.StatusFailed || dep.Status == models.StatusChecksFailed
		if dep.Status != models.StatusReady && !failed {
			continue
		}
		d.Count++
		if failed {
			d.Failed++
		}
		if dep.Status == models.StatusReady && dep.StartedAt != nil && dep.CompletedAt != nil {
			builds = append(builds, dep.CompletedAt.Sub(*dep.StartedAt).Seconds())
		}
	}
	d.Series, _ = points(perBucket, from, to, step)
	if d.Count > 0 {
		rate := float64(d.Failed) / float64(d.Count)
		d.FailureRate = &rate
	}
	if len(builds) > 0 {
		sort.Float64s(builds)
		m := builds[len(builds)/2]
		if len(builds)%2 == 0 {
			m = (builds[len(builds)/2-1] + builds[len(builds)/2]) / 2
		}
		d.MedianBuildSeconds = &m
	}
	return d
}
