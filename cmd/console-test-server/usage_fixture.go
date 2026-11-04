package main

import (
	"context"
	"time"

	"github.com/appit-platform/appit/pkg/usage"
)

// fixtureMetrics returns steady, deterministic traffic for the browser suite.
type fixtureMetrics struct{}

func (fixtureMetrics) Fetch(_ context.Context, _ string, from, to time.Time, step time.Duration, qs []usage.Query) (map[string]usage.Series, error) {
	out := map[string]usage.Series{}
	i := 0
	for t := from; t.Before(to); t = t.Add(step) {
		for _, q := range qs {
			if out[q.ID] == nil {
				out[q.ID] = usage.Series{}
			}
			switch q.ID {
			case "req":
				out[q.ID][t] = float64(40 + 10*(i%5))
			case "e5":
				// One 5xx every third bucket.
				out[q.ID][t] = float64(i % 3 / 2)
			case "e4":
				out[q.ID][t] = 2
			case "cpu":
				out[q.ID][t] = 1500
			case "active":
				out[q.ID][t] = float64(step.Milliseconds())
			case "mem":
				out[q.ID][t] = 150
			case "bytes":
				out[q.ID][t] = 50_000
			}
		}
		i++
	}
	return out, nil
}
