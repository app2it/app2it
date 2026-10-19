// Package teardown removes what a deleted project leaves behind (DECISIONS.md
// D62). Deleting a project in the API only turns it into a tombstone; Cleaner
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

	"github.com/appit-platform/appit/pkg/deployer"
	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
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
	Repos     Repos
	Interval  time.Duration // default one minute
	// MinAge delays teardown after deletion (default 2 minutes): longer than
	// the git server's 30-second authorization cache, so a push accepted just
	// before deletion cannot recreate the repository after it is removed.
	MinAge time.Duration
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
		if err := c.clean(ctx, p); err != nil {
			errs = append(errs, fmt.Errorf("project %s (%s): %w", p.DeletedSlug, p.ID, err))
			continue
		}
		log.Printf("[teardown] removed project %s (%s)", p.DeletedSlug, p.ID)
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

func (c *Cleaner) clean(ctx context.Context, p *models.Project) error {
	slug := p.DeletedSlug
	if c.Routes != nil {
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
	steps := []struct {
		name string
		run  func() error
		set  bool
	}{
		{"web function", func() error { return c.Functions.DeleteProject(ctx, p.ID) }, c.Functions != nil},
		{"log groups", func() error { return c.LogGroups.Delete(ctx, deployer.FunctionName(p.ID)) }, c.LogGroups != nil},
		{"bundles", func() error { return c.Bundles.DeleteProject(ctx, p.ID) }, c.Bundles != nil},
		{"repository", func() error { return c.Repos.DeleteRepo(ctx, slug) }, c.Repos != nil},
	}
	for _, s := range steps {
		if !s.set {
			continue
		}
		if err := s.run(); err != nil {
			return fmt.Errorf("%s: %w", s.name, err)
		}
	}
	return c.Store.PurgeProjectData(ctx, p.ID)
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
