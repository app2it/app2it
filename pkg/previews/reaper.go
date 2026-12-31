// Package previews tears down branch previews whose branch was deleted, that a
// user removed, or that saw no push for IdleAfter.
package previews

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/app2it/app2it/pkg/dbprov"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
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

// locks holds a mutex for each preview, so that a build of a branch waits
// until the branch's old preview is gone.
var locks sync.Map // [project ID, branch] -> *sync.Mutex

// Lock waits for any removal of the branch's preview to finish, and keeps
// others from starting until the returned function is called.
func Lock(projectID, branch string) func() {
	m, _ := locks.LoadOrStore([2]string{projectID, branch}, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// Reaper removes expired previews. Routes, Endpoints or Databases may be nil
// when the installation has no routing, no deployer or no databases.
type Reaper struct {
	Databases dbprov.Manager
	Store     store.Store
	Endpoints Endpoints
	Routes    Routes
	IdleAfter time.Duration
	Interval  time.Duration
}

// Sweep removes every expired preview that isn't being built: route first (no
// new traffic), then endpoint, database and record. Each step tolerates
// "already gone", so a preview interrupted midway is finished on the next
// sweep.
func (r *Reaper) Sweep(ctx context.Context) error {
	idle := r.IdleAfter
	if idle <= 0 {
		idle = DefaultIdleAfter
	}
	idleBefore := time.Now().Add(-idle)
	expired, err := r.Store.ListExpiredPreviews(ctx, idleBefore)
	if err != nil {
		return fmt.Errorf("list expired previews: %w", err)
	}
	var errs []error
	for _, p := range expired {
		removed, err := r.remove(ctx, p, idleBefore)
		if err != nil {
			errs = append(errs, fmt.Errorf("preview %s: %w", p.Label, err))
			continue
		}
		if !removed {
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

// remove reports whether it removed p. It leaves a preview that a push has
// revived, and one whose branch is being built, which a later sweep removes.
func (r *Reaper) remove(ctx context.Context, p *models.Preview, idleBefore time.Time) (bool, error) {
	unlock := Lock(p.ProjectID, p.Branch)
	defer unlock()
	current, err := r.Store.GetPreview(ctx, p.ProjectID, p.Branch)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !current.RemoveRequested && !current.LastPushAt.Before(idleBefore) {
		return false, nil
	}
	if building, err := r.building(ctx, p); err != nil || building {
		return false, err
	}
	if r.Routes != nil {
		if err := r.Routes.Remove(ctx, p.Label); err != nil {
			return false, fmt.Errorf("remove route: %w", err)
		}
	}
	if r.Endpoints != nil {
		if err := r.Endpoints.RemoveEndpoint(ctx, p.ProjectID, p.Endpoint); err != nil {
			return false, err
		}
	}
	if err := dbprov.RemovePreview(ctx, r.Store, r.Databases, p.ProjectID, p.Branch); err != nil {
		return false, err
	}
	// A push during these steps keeps the record. Its build is waiting for
	// the lock, and makes everything again.
	if err := r.Store.DeletePreview(ctx, p.ProjectID, p.Branch, idleBefore); err != nil && !errors.Is(err, store.ErrNotFound) {
		return false, fmt.Errorf("delete record: %w", err)
	}
	return true, nil
}

func (r *Reaper) building(ctx context.Context, p *models.Preview) (bool, error) {
	deps, err := r.Store.ListDeploymentsByProject(ctx, p.ProjectID)
	if err != nil {
		return false, fmt.Errorf("list deployments: %w", err)
	}
	for _, d := range deps {
		if d.Target != models.TargetPreview || d.Branch != p.Branch {
			continue
		}
		switch d.Status {
		case models.StatusQueued, models.StatusBuilding, models.StatusDeploying:
			return true, nil
		}
	}
	return false, nil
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
