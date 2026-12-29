// Package health observes the platform's own components for the admin
// Platform status page and /readyz. A Monitor runs each
// registered Check on a schedule and keeps only the latest result in memory.
package health

import (
	"context"
	"errors"
	"fmt"
	"log"
	"runtime/debug"
	"sync"
	"time"
)

type State string

const (
	Healthy  State = "healthy"
	Degraded State = "degraded"
	Unknown  State = "unknown"
)

// Observation is one component's latest state, ready to display.
type Observation struct {
	Component string            `json:"component"`
	Name      string            `json:"name"`
	State     State             `json:"state"`
	Reason    string            `json:"reason,omitempty"`
	Detail    map[string]string `json:"detail,omitempty"`
	CheckedAt time.Time         `json:"checked_at"`
}

// Check observes one component. Run returns display-ready facts, or an
// error that makes the component degraded. It must honour ctx.
type Check interface {
	ID() string
	Name() string
	Run(ctx context.Context) (map[string]string, error)
}

// Advisory is a Check that can need attention without the platform being any
// less ready to serve, so it doesn't count in Ready.
type Advisory interface {
	Check
	Advisory()
}

const maxReason = 120

type Monitor struct {
	checks   []Check
	interval time.Duration
	timeout  time.Duration
	stale    time.Duration
	minGap   time.Duration
	retry    time.Duration // delay before re-running a first round that was not all healthy
	now      func() time.Time

	mu          sync.RWMutex
	results     map[string]Observation
	refreshMu   sync.Mutex
	lastRefresh time.Time
}

type Option func(*Monitor)

func WithInterval(d time.Duration) Option { return func(m *Monitor) { m.interval = d } }
func WithTimeout(d time.Duration) Option  { return func(m *Monitor) { m.timeout = d } }
func WithStale(d time.Duration) Option    { return func(m *Monitor) { m.stale = d } }

// WithRetryDelay sets how long Run waits before repeating an unhealthy first round.
func WithRetryDelay(d time.Duration) Option { return func(m *Monitor) { m.retry = d } }
func WithClock(now func() time.Time) Option { return func(m *Monitor) { m.now = now } }

// NewMonitor checks every 30s with a 5s timeout per check; a result older
// than 90s is reported unknown.
func NewMonitor(checks []Check, opts ...Option) *Monitor {
	m := &Monitor{checks: checks, interval: 30 * time.Second, timeout: 5 * time.Second,
		stale: 90 * time.Second, minGap: 10 * time.Second, retry: 5 * time.Second, now: time.Now, results: map[string]Observation{}}
	for _, o := range opts {
		o(m)
	}
	if m.interval <= 0 {
		m.interval = 30 * time.Second
	}
	if m.timeout <= 0 {
		m.timeout = 5 * time.Second
	}
	if m.stale <= 0 {
		m.stale = 90 * time.Second
	}
	seen := map[string]bool{}
	for _, c := range checks {
		if seen[c.ID()] {
			panic(fmt.Sprintf("health: duplicate check id %q", c.ID()))
		}
		seen[c.ID()] = true
	}
	return m
}

// Run checks at once, then every interval, until ctx is done.
func (m *Monitor) Run(ctx context.Context) {
	ticker := time.NewTicker(m.interval)
	defer ticker.Stop()
	first := true
	for {
		m.round(ctx)
		if first && !m.Ready() && ctx.Err() == nil {
			// Components may still be starting alongside the control plane.
			select {
			case <-ctx.Done():
				return
			case <-time.After(m.retry):
			}
			m.round(ctx)
		}
		first = false
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Refresh runs every check now, unless it already did within 10 seconds. The
// round is detached from ctx's cancellation so an abandoned request cannot
// record healthy components as degraded; each check keeps its own timeout.
func (m *Monitor) Refresh(ctx context.Context) {
	m.refreshMu.Lock()
	now := m.now()
	if !m.lastRefresh.IsZero() && now.Sub(m.lastRefresh) < m.minGap {
		m.refreshMu.Unlock()
		return
	}
	m.lastRefresh = now
	m.refreshMu.Unlock()
	m.round(context.WithoutCancel(ctx))
}

// round runs all checks concurrently and records each result.
func (m *Monitor) round(ctx context.Context) {
	var wg sync.WaitGroup
	for _, c := range m.checks {
		wg.Add(1)
		go func(c Check) {
			defer wg.Done()
			o := m.observe(ctx, c)
			if ctx.Err() != nil {
				return // cancelled: keep the previous observation
			}
			m.store(o)
		}(c)
	}
	wg.Wait()
}

// store records o unless a newer observation of the component is already held
// (a refresh and a scheduled round can overlap).
func (m *Monitor) store(o Observation) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if prev, ok := m.results[o.Component]; ok && o.CheckedAt.Before(prev.CheckedAt) {
		return
	}
	m.results[o.Component] = o
}

func (m *Monitor) observe(ctx context.Context, c Check) (o Observation) {
	o = Observation{Component: c.ID(), Name: c.Name()}
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[health] check %s panicked: %v\n%s", o.Component, r, debug.Stack())
			o.State, o.Reason, o.Detail = Degraded, "check failed", nil
		}
		o.CheckedAt = m.now()
	}()
	cctx, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()
	detail, err := c.Run(cctx)
	if detail != nil {
		cp := make(map[string]string, len(detail))
		for k, v := range detail {
			cp[k] = v
		}
		detail = cp
	}
	switch {
	case err == nil:
		o.State, o.Detail = Healthy, detail
	case errors.Is(cctx.Err(), context.DeadlineExceeded):
		o.State, o.Reason, o.Detail = Degraded, fmt.Sprintf("timeout after %s", m.timeout), detail
	default:
		o.State, o.Reason, o.Detail = Degraded, shorten(err.Error()), detail
	}
	return o
}

func shorten(s string) string {
	if len(s) > maxReason {
		return s[:maxReason]
	}
	return s
}

// Snapshot returns every registered component in registration order. A
// missing or stale result is unknown.
func (m *Monitor) Snapshot() []Observation {
	now := m.now()
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Observation, 0, len(m.checks))
	for _, c := range m.checks {
		o, ok := m.results[c.ID()]
		switch {
		case !ok:
			o = Observation{Component: c.ID(), Name: c.Name(), State: Unknown, Reason: "not checked yet"}
		case now.Sub(o.CheckedAt) > m.stale:
			o.State = Unknown
			o.Reason = fmt.Sprintf("no observation for %d seconds", int(now.Sub(o.CheckedAt).Seconds()))
		}
		out = append(out, o)
	}
	return out
}

// Ready reports whether every component but the advisory ones is healthy and fresh. A monitor
// with no checks is never ready.
func (m *Monitor) Ready() bool {
	obs := m.Snapshot()
	if len(obs) == 0 {
		return false
	}
	for i, o := range obs {
		if _, advisory := m.checks[i].(Advisory); !advisory && o.State != Healthy {
			return false
		}
	}
	return true
}
