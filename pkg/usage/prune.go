// Package usage builds per-project usage reports (DECISIONS.md D91).
package usage

import (
	"context"
	"log"
	"time"
)

// VisitRetention is how long people-per-day records are kept.
const VisitRetention = 35 * 24 * time.Hour

// Pruner deletes expired app visits every Interval (default 1h).
type Pruner struct {
	Store interface {
		PruneAppVisits(ctx context.Context, before time.Time) error
	}
	Interval time.Duration
	Now      func() time.Time
}

// Run prunes at once, then every Interval, until ctx is done.
func (p *Pruner) Run(ctx context.Context) {
	interval := p.Interval
	if interval <= 0 {
		interval = time.Hour
	}
	now := p.Now
	if now == nil {
		now = time.Now
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := p.Store.PruneAppVisits(ctx, now().Add(-VisitRetention)); err != nil && ctx.Err() == nil {
			log.Printf("[usage] prune app visits: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
