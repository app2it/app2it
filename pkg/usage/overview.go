package usage

import (
	"context"
	"fmt"
	"log"
	"sort"
	"sync"
	"time"
)

const (
	overviewParallel = 8
	overviewTTL      = time.Minute
	// overviewPeopleTimeout bounds the distinct-people query, which runs on its
	// own context after the fan-out: a build takes at most the overview timeout
	// (10s) plus this (3s), so 13s in the worst case, inside the control
	// plane's 15s http.Server WriteTimeout.
	overviewPeopleTimeout = 3 * time.Second
	attentionMinRequests  = 20
	attentionErrorRate    = 0.05
)

// OverviewProject is one project in an overview's scope.
type OverviewProject struct {
	ID, Slug, Name, OrgID, OrgName, Function string
	Protected                                bool
}

// OverviewRequest names an overview. Scope is its cache key ("admin" or
// "org:<id>").
type OverviewRequest struct {
	Scope    string
	Projects []OverviewProject
	Range    Range
	ByOrg    bool
}

// ProjectRow is one project's figures in an overview. Traffic fields are zero
// when TrafficError is set.
type ProjectRow struct {
	Slug         string   `json:"slug"`
	Name         string   `json:"name"`
	OrgID        string   `json:"org_id"`
	OrgName      string   `json:"org_name"`
	Requests     float64  `json:"requests"`
	Errors5xx    float64  `json:"errors_5xx"`
	ErrorRate    *float64 `json:"error_rate"`
	People       *int     `json:"people"`
	Deployments  int      `json:"deployments"`
	Failed       int      `json:"failed"`
	CostUSD      float64  `json:"cost_usd"`
	TrafficError string   `json:"traffic_error,omitempty"`
}

// Attention is one reason a project needs a look.
type Attention struct {
	Slug   string `json:"slug"`
	Name   string `json:"name"`
	Reason string `json:"reason"` // errors, failed_deployments, idle, traffic_unavailable
	Detail string `json:"detail"`
}

// OrgTotals sums an organization's projects in an overview.
type OrgTotals struct {
	OrgID    string  `json:"org_id"`
	OrgName  string  `json:"org_name"`
	Projects int     `json:"projects"`
	Requests float64 `json:"requests"`
	CostUSD  float64 `json:"cost_usd"`
}

// OverviewTotals sums the overview's projects. Traffic figures count only the
// ProjectsCounted projects with traffic data; People is nil when the distinct
// count could not be read.
type OverviewTotals struct {
	Requests        float64  `json:"requests"`
	Errors5xx       float64  `json:"errors_5xx"`
	ErrorRate       *float64 `json:"error_rate"`
	People          *int     `json:"people"`
	Deployments     int      `json:"deployments"`
	Failed          int      `json:"failed"`
	CostUSD         float64  `json:"cost_usd"`
	ProjectsCounted int      `json:"projects_counted"`
	ProjectsTotal   int      `json:"projects_total"`
}

// Overview is usage across a scope (D92). It is shared between callers;
// do not modify it.
type Overview struct {
	Range     Range          `json:"range"`
	From      time.Time      `json:"from"`
	To        time.Time      `json:"to"`
	Step      string         `json:"step"`
	Totals    OverviewTotals `json:"totals"`
	Requests  []Point        `json:"requests"`
	Projects  []ProjectRow   `json:"projects"`
	Attention []Attention    `json:"attention"`
	ByOrg     []OrgTotals    `json:"by_org,omitempty"`
}

type cachedOverview struct {
	at time.Time
	ov *Overview
}

// Overview returns usage across req's projects, cached for a minute.
func (s *Service) Overview(ctx context.Context, req OverviewRequest) (*Overview, error) {
	key := fmt.Sprintf("overview|%s|%s|%t", req.Scope, req.Range, req.ByOrg)
	now := s.now()
	s.mu.Lock()
	if c, ok := s.overviews[key]; ok && now.Sub(c.at) < overviewTTL {
		s.mu.Unlock()
		return c.ov, nil
	}
	s.mu.Unlock()
	ch := s.group.DoChan(key, func() (any, error) {
		// The leader's cancellation must not fail the callers sharing this build.
		bctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.overviewTimeoutOrDefault())
		defer cancel()
		ov, err := s.buildOverview(bctx, req, now)
		// A build that ran out of time returns its partial result but is not
		// cached, so the next request rebuilds (finished reports stay cached).
		if err == nil && bctx.Err() == nil {
			s.mu.Lock()
			if s.overviews == nil {
				s.overviews = map[string]cachedOverview{}
			}
			for k, c := range s.overviews {
				if now.Sub(c.at) >= overviewTTL {
					delete(s.overviews, k)
				}
			}
			s.overviews[key] = cachedOverview{at: now, ov: ov}
			s.mu.Unlock()
		}
		return ov, err
	})
	select {
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		return res.Val.(*Overview), nil
	case <-ctx.Done():
		// The shared build continues and still caches on success.
		return nil, ctx.Err()
	}
}

func (s *Service) overviewTimeoutOrDefault() time.Duration {
	if s.overviewTimeout <= 0 {
		return 10 * time.Second
	}
	return s.overviewTimeout
}

func (s *Service) buildOverview(ctx context.Context, req OverviewRequest, now time.Time) (*Overview, error) {
	from, to, step := req.Range.Window(now)
	ov := &Overview{Range: req.Range, From: from, To: to, Step: stepName(step), Projects: []ProjectRow{}, Attention: []Attention{}}

	// Project reports may come from the 5-minute report cache, so a report's
	// buckets can be offset by one from this overview's window near a bucket
	// boundary. That staleness is acceptable.
	reports := make([]*Report, len(req.Projects))
	sem := make(chan struct{}, overviewParallel)
	var wg sync.WaitGroup
	for i, p := range req.Projects {
		wg.Add(1)
		go func(i int, p OverviewProject) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			if ctx.Err() != nil {
				return
			}
			r, err := s.Report(ctx, Request{ProjectID: p.ID, Function: p.Function, Range: req.Range, Protected: p.Protected, WithCost: true})
			if err != nil {
				log.Printf("[usage] overview report for %s: %v", p.Slug, err)
				return
			}
			reports[i] = r
		}(i, p)
	}
	wg.Wait()

	ids := make([]string, len(req.Projects))
	for i, p := range req.Projects {
		ids[i] = p.ID
	}
	t := &ov.Totals
	t.ProjectsTotal = len(req.Projects)
	pctx, pcancel := context.WithTimeout(context.WithoutCancel(ctx), overviewPeopleTimeout)
	defer pcancel()
	if people, err := s.Store.AppVisitDistinct(pctx, ids, from, to); err != nil {
		log.Printf("[usage] overview distinct people: %v", err)
	} else {
		t.People = &people
	}
	trend := Series{}
	orgs := map[string]*OrgTotals{}
	for i, p := range req.Projects {
		row := ProjectRow{Slug: p.Slug, Name: p.Name, OrgID: p.OrgID, OrgName: p.OrgName}
		r := reports[i]
		if r == nil {
			row.TrafficError = "report unavailable"
		} else {
			row.TrafficError = r.TrafficError
			row.Deployments, row.Failed = r.Deploys.Count, r.Deploys.Failed
			t.Deployments += r.Deploys.Count
			t.Failed += r.Deploys.Failed
			if r.People != nil {
				n := r.People.Distinct
				row.People = &n
			}
			if r.Traffic != nil {
				t.ProjectsCounted++
				row.Requests, row.Errors5xx, row.ErrorRate = r.Traffic.Totals.Requests, r.Traffic.Totals.Errors5xx, r.Traffic.Totals.ErrorRate
				t.Requests += row.Requests
				t.Errors5xx += row.Errors5xx
				for _, pt := range r.Traffic.Requests {
					trend[pt.At] += pt.Value
				}
			}
			if r.Cost != nil {
				row.CostUSD = r.Cost.TotalUSD
				t.CostUSD += row.CostUSD
			}
		}
		ov.Projects = append(ov.Projects, row)
		ov.Attention = append(ov.Attention, attention(p, row, r)...)
		if req.ByOrg {
			o := orgs[p.OrgID]
			if o == nil {
				o = &OrgTotals{OrgID: p.OrgID, OrgName: p.OrgName}
				orgs[p.OrgID] = o
			}
			o.Projects++
			o.Requests += row.Requests
			o.CostUSD += row.CostUSD
		}
	}
	if t.Requests > 0 {
		rate := t.Errors5xx / t.Requests
		t.ErrorRate = &rate
	}
	ov.Requests, _ = points(trend, from, to, step)
	sort.SliceStable(ov.Projects, func(i, j int) bool {
		if ov.Projects[i].Requests != ov.Projects[j].Requests {
			return ov.Projects[i].Requests > ov.Projects[j].Requests
		}
		return ov.Projects[i].Slug < ov.Projects[j].Slug
	})
	for _, o := range orgs {
		ov.ByOrg = append(ov.ByOrg, *o)
	}
	sort.Slice(ov.ByOrg, func(i, j int) bool {
		if ov.ByOrg[i].Requests != ov.ByOrg[j].Requests {
			return ov.ByOrg[i].Requests > ov.ByOrg[j].Requests
		}
		return ov.ByOrg[i].OrgName < ov.ByOrg[j].OrgName
	})
	return ov, nil
}

// trafficDetail turns a report's traffic error into an attention sentence.
func trafficDetail(msg string) string {
	switch msg {
	case "not configured":
		return "This installation does not read app metrics"
	case "unavailable":
		return "Traffic could not be read"
	}
	return "Traffic unavailable: " + msg
}

// attention lists why a project needs a look, in a fixed order.
func attention(p OverviewProject, row ProjectRow, r *Report) []Attention {
	var out []Attention
	add := func(reason, detail string) {
		out = append(out, Attention{Slug: p.Slug, Name: p.Name, Reason: reason, Detail: detail})
	}
	if r == nil {
		add("traffic_unavailable", "Usage could not be loaded for this project")
	} else if row.TrafficError != "" && row.TrafficError != "no deployments yet" {
		add("traffic_unavailable", trafficDetail(row.TrafficError))
	}
	if row.ErrorRate != nil && row.Requests >= attentionMinRequests && *row.ErrorRate > attentionErrorRate {
		add("errors", fmt.Sprintf("%.1f%% of %.0f requests returned 5xx", *row.ErrorRate*100, row.Requests))
	}
	if row.Failed > 0 {
		add("failed_deployments", fmt.Sprintf("%d failed deployment(s)", row.Failed))
	}
	if r != nil && r.Traffic != nil && r.Traffic.Totals.Requests+r.Traffic.Totals.RequestsNext == 0 {
		add("idle", "Live, but no requests in this period")
	}
	return out
}
