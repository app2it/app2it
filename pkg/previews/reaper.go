// Package previews tears down branch previews (DECISIONS.md D59) whose branch
// was deleted, that a user removed, or that saw no push for IdleAfter.
package previews

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

// DefaultIdleAfter removes previews a week after their last push.
const DefaultIdleAfter = 7 * 24 * time.Hour

// Endpoints deletes a preview's Web Function endpoint (the deployer).
type Endpoints interface {
	RemoveEndpoint(ctx context.Context, projectID, endpoint string) error
}

// Routes forgets a preview's host (the router).
type Routes interface {
	Remove(ctx context.Context, label string) error
}

// Reaper removes expired previews. Routes or Endpoints may be nil when the
// installation has no routing or no deployer.
type Reaper struct {
	Store     store.Store
	Endpoints Endpoints
	Routes    Routes
	IdleAfter time.Duration
	Interval  time.Duration
}

// Sweep removes every expired preview: route first (no new traffic), then
// endpoint, then the record. Each step tolerates "already gone", so a
// preview interrupted midway is finished on the next sweep.
func (r *Reaper) Sweep(ctx context.Context) error {
	idle := r.IdleAfter
	if idle <= 0 {
		idle = DefaultIdleAfter
	}
	expired, err := r.Store.ListExpiredPreviews(ctx, time.Now().Add(-idle))
	if err != nil {
		return fmt.Errorf("list expired previews: %w", err)
	}
	var errs []error
	for _, p := range expired {
		if err := r.remove(ctx, p); err != nil {
			errs = append(errs, fmt.Errorf("preview %s: %w", p.Label, err))
			continue
		}
		reason := "idle"
		if p.RemoveRequested {
			reason = "requested"
		}
		log.Printf("[previews] removed %s (%s of project %s, %s)", p.Label, p.Branch, p.ProjectID, reason)
	}
	return errors.Join(errs...)
}

func (r *Reaper) remove(ctx context.Context, p *models.Preview) error {
	if r.Routes != nil {
		if err := r.Routes.Remove(ctx, p.Label); err != nil {
			return fmt.Errorf("remove route: %w", err)
		}
	}
	if r.Endpoints != nil {
		if err := r.Endpoints.RemoveEndpoint(ctx, p.ProjectID, p.Endpoint); err != nil {
			return err
		}
	}
	if err := r.Store.DeletePreview(ctx, p.ProjectID, p.Branch); err != nil && !errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("delete record: %w", err)
	}
	return nil
}

// Run sweeps every Interval (default one minute) until ctx ends.
func (r *Reaper) Run(ctx context.Context) {
	interval := r.Interval
	if interval <= 0 {
		interval = time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := r.Sweep(ctx); err != nil && ctx.Err() == nil {
			log.Printf("[previews] %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
