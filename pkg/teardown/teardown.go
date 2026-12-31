// Package teardown removes what a deleted project leaves behind. Deleting a project in the API only turns it into a tombstone; Cleaner
// then removes its routes, Web Function, logs, bundles and repository, and
// finally its remaining rows. Every step tolerates "already gone", so a
// failure part-way is finished on a later sweep.
package teardown

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/app2it/app2it/internal/ids"
	"github.com/app2it/app2it/pkg/deployer"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

// Routes forgets host labels (the router).
type Routes interface {
	Remove(ctx context.Context, label string) error
}

// Functions deletes the project's Web Function and execution role (the deployer).
type Functions interface {
	DeleteProject(ctx context.Context, projectID string) error
}

// LogGroups deletes the function's runtime log groups.
type LogGroups interface {
	Delete(ctx context.Context, function string) error
}

// Bundles deletes the project's release bundles.
type Bundles interface {
	DeleteProject(ctx context.Context, projectID string) error
}

// Pages deletes a page's files.
type Pages interface {
	DeleteProject(ctx context.Context, projectID string) error
}

// Repos deletes the project's git repository and its backup (the git server).
type Repos interface {
	DeleteRepo(ctx context.Context, slug string) error
}

// Cleaner tears down deleted projects. Nil dependencies are skipped (for
// installations without routing, a deployer or S3).
type Cleaner struct {
	Store     store.Store
	Routes    Routes
	Functions Functions
	LogGroups LogGroups
	Bundles   Bundles
	Pages     Pages
	Repos     Repos
	Interval  time.Duration // default one minute
	// MinAge delays teardown after deletion (default 2 minutes): longer than
	// the git server's 30-second authorization cache, so a push accepted just
	// before deletion cannot recreate the repository after it is removed.
	MinAge time.Duration
	// LogSettle is how long after removing the function its log groups are
	// deleted a second time (default 5 minutes). Lambda delivers an app's last
	// lines late, about 30 seconds in one test, which recreates the groups.
	LogSettle time.Duration

	// removed holds when each project's resources went. It is lost on a
	// restart, which only repeats the removal and the wait. Sweep's only.
	removed map[string]time.Time
}

// Sweep cleans every tombstone that has no build or release in progress.
func (c *Cleaner) Sweep(ctx context.Context) error {
	deleted, err := c.Store.ListDeletedProjects(ctx)
	if err != nil {
		return fmt.Errorf("list deleted projects: %w", err)
	}
	minAge := c.MinAge
	if minAge == 0 {
		minAge = 2 * time.Minute
	}
	var errs []error
	for _, p := range deleted {
		if p.DeletedAt != nil && time.Since(*p.DeletedAt) < minAge {
			continue
		}
		busy, err := c.busy(ctx, p.ID)
		if err != nil || busy {
			continue // a running build finishes first; retry next sweep
		}
		done, err := c.clean(ctx, p)
		if err != nil {
			errs = append(errs, fmt.Errorf("project %s (%s): %w", p.DeletedSlug, p.ID, err))
			continue
		}
		if done {
			log.Printf("[teardown] finished project %s (%s)", p.DeletedSlug, p.ID)
		}
	}
	return errors.Join(errs...)
}

func (c *Cleaner) busy(ctx context.Context, projectID string) (bool, error) {
	deps, err := c.Store.ListDeploymentsByProject(ctx, projectID)
	if err != nil {
		return false, err
	}
	for _, d := range deps {
		if d.Status == models.StatusBuilding || d.Status == models.StatusDeploying {
			return true, nil
		}
	}
	return false, nil
}

// clean removes p's resources on one sweep and, once late logs have settled,
// its log groups again and its rows on a later one. It reports whether p is done.
func (c *Cleaner) clean(ctx context.Context, p *models.Project) (bool, error) {
	at, ok := c.removed[p.ID]
	if !ok {
		if err := c.remove(ctx, p); err != nil {
			return false, err
		}
		if c.LogGroups != nil && !p.IsPage() {
			if c.removed == nil {
				c.removed = map[string]time.Time{}
			}
			c.removed[p.ID] = time.Now()
			log.Printf("[teardown] removed project %s (%s); its logs are checked once more", p.DeletedSlug, p.ID)
			return false, nil
		}
	} else {
		settle := c.LogSettle
		if settle == 0 {
			settle = 5 * time.Minute
		}
		if time.Since(at) < settle {
			return false, nil
		}
		if err := c.LogGroups.Delete(ctx, deployer.FunctionName(p.ID)); err != nil {
			return false, fmt.Errorf("log groups: %w", err)
		}
	}
	if err := c.Store.PurgeProjectData(ctx, p.ID); err != nil {
		return false, err
	}
	delete(c.removed, p.ID)
	ev := &models.AuditEvent{ID: ids.New("aud"), ActorID: "app2it", Action: models.AuditProjectRemoved, TargetType: "project", TargetID: p.ID,
		Detail: map[string]string{"slug": p.DeletedSlug}}
	if err := c.Store.AppendAuditEvent(ctx, ev); err != nil {
		log.Printf("[teardown] ERROR: audit removal of %s: %v", p.ID, err)
	}
	return true, nil
}

func (c *Cleaner) remove(ctx context.Context, p *models.Project) error {
	slug := p.DeletedSlug
	// Routes and the repository are found by slug. A store refuses to reuse one
	// before cleanup ends, but older versions didn't: never take them from a
	// live project.
	_, err := c.Store.GetProjectBySlug(ctx, slug)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("look up %s: %w", slug, err)
	}
	reused := err == nil
	if reused {
		log.Printf("[teardown] another project now uses the name %s; keeping its routes and repository", slug)
	}
	if c.Routes != nil && !reused {
		labels := []string{slug, models.NextLabel(slug)}
		previews, err := c.Store.ListPreviews(ctx, p.ID)
		if err != nil {
			return err
		}
		for _, pv := range previews {
			labels = append(labels, pv.Label)
		}
		for _, label := range labels {
			if err := c.Routes.Remove(ctx, label); err != nil {
				return fmt.Errorf("remove route %s: %w", label, err)
			}
		}
	}
	if p.IsPage() {
		// It never had a function, logs, bundles or a repository.
		if c.Pages == nil {
			return errors.New("page files: this installation has no page storage")
		}
		if err := c.Pages.DeleteProject(ctx, p.ID); err != nil {
			return fmt.Errorf("page files: %w", err)
		}
		return nil
	}
	steps := []struct {
		name string
		run  func() error
		set  bool
	}{
		{"web function", func() error { return c.Functions.DeleteProject(ctx, p.ID) }, c.Functions != nil},
		{"log groups", func() error { return c.LogGroups.Delete(ctx, deployer.FunctionName(p.ID)) }, c.LogGroups != nil},
		{"bundles", func() error { return c.Bundles.DeleteProject(ctx, p.ID) }, c.Bundles != nil},
		{"repository", func() error { return c.Repos.DeleteRepo(ctx, slug) }, c.Repos != nil && !reused},
	}
	for _, s := range steps {
		if !s.set {
			continue
		}
		if err := s.run(); err != nil {
			return fmt.Errorf("%s: %w", s.name, err)
		}
	}
	return nil
}

// Run sweeps every Interval until ctx ends.
func (c *Cleaner) Run(ctx context.Context) {
	interval := c.Interval
	if interval <= 0 {
		interval = time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := c.Sweep(ctx); err != nil && ctx.Err() == nil {
			log.Printf("[teardown] %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
