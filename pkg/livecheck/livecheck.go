// Package livecheck looks for known vulnerable and malicious packages in the
// apps that are live, each time new vulnerability data arrives. Deploys have
// their own check; this one finds what became known after them. It only
// records what it finds, and never changes an app.
package livecheck

import (
	"context"
	"errors"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/app2it/app2it/internal/ids"
	"github.com/app2it/app2it/pkg/builder"
	"github.com/app2it/app2it/pkg/checks"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

const (
	// interval is how often Run looks for new data and new releases.
	interval = 10 * time.Minute
	// again is the least time between two checks of one release, so that data
	// downloaded again after a partly failed download doesn't repeat them all.
	again = 20 * time.Hour
	// appTimeout bounds one app: its source, a wait for a deploy's scan, and its own.
	appTimeout = 10 * time.Minute
)

// Store is what the watcher reads and writes.
type Store interface {
	ListLiveReleases(ctx context.Context) ([]*models.LiveRelease, error)
	ListLiveChecks(ctx context.Context) ([]*models.LiveCheck, error)
	SaveLiveCheck(ctx context.Context, c *models.LiveCheck, evs []*models.AuditEvent) error
}

// Watcher checks live apps.
type Watcher struct {
	Store   Store
	Checker *checks.Checker
	// Source is where the live commits are read from, into temporary
	// directories in WorkDir (empty: the system's).
	Source  builder.Source
	WorkDir string
	// Changed is when the vulnerability data last changed. An error means
	// there is none yet.
	Changed func() (time.Time, error)
	// Now overrides the clock, for tests.
	Now func() time.Time
}

// Run checks what is due, then looks again every 10 minutes, until ctx is done.
func (w *Watcher) Run(ctx context.Context) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := w.Sweep(ctx); err != nil && ctx.Err() == nil {
			log.Printf("[livecheck] ERROR: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Sweep checks, one at a time, every live release that is new or hasn't been
// checked with the current data. Progress is stored for each app, so after a
// restart it goes on with the rest.
func (w *Watcher) Sweep(ctx context.Context) error {
	changed, err := w.Changed()
	if err != nil {
		return nil // no data yet; Platform status says so
	}
	releases, err := w.Store.ListLiveReleases(ctx)
	if err != nil {
		return err
	}
	list, err := w.Store.ListLiveChecks(ctx)
	if err != nil {
		return err
	}
	last := make(map[string]*models.LiveCheck, len(list))
	for _, c := range list {
		last[c.ProjectID] = c
	}
	var errs []error
	for _, r := range releases {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		c := last[r.ProjectID]
		if c != nil && c.TriedDeploymentID == r.DeploymentID && (!c.TriedAt.Before(changed) || w.now().Sub(c.TriedAt) < again) {
			continue
		}
		// A project can be deleted while its app is being checked.
		if err := w.check(ctx, r, c); err != nil && !errors.Is(err, store.ErrNotFound) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (w *Watcher) check(ctx context.Context, r *models.LiveRelease, last *models.LiveCheck) error {
	next := models.LiveCheck{ProjectID: r.ProjectID, CreatedAt: w.now()}
	if last != nil {
		next = *last
	}
	next.TriedAt, next.TriedDeploymentID, next.Problem = w.now(), r.DeploymentID, ""

	appCtx, cancel := context.WithTimeout(ctx, appTimeout)
	defer cancel()
	var result checks.LiveResult
	packages, err := builder.CommitPackages(appCtx, w.Source, w.WorkDir, r.Slug, r.CommitSHA, r.RootDir)
	if err == nil {
		result, err = w.Checker.Live(appCtx, *packages)
	}
	if ctx.Err() != nil {
		return ctx.Err() // stopping isn't a failed attempt
	}
	if err != nil {
		log.Printf("[livecheck] ERROR: check the packages of %s: %v", r.Slug, err)
		next.Problem = "The last check of this app's packages didn't finish. It is tried again every day."
		return w.Store.SaveLiveCheck(ctx, &next, nil)
	}

	at := w.now()
	next.CheckedAt, next.DeploymentID, next.CommitSHA = &at, r.DeploymentID, r.CommitSHA
	next.Result, next.Message = result.Result, result.Message
	if result.Result == models.CheckNotRun {
		// Without a lockfile nobody knows whether earlier problems are gone.
		return w.Store.SaveLiveCheck(ctx, &next, nil)
	}
	var before []models.LiveFinding
	if last != nil {
		before = last.Findings
	}
	next.Findings = nil
	var evs []*models.AuditEvent
	for _, f := range result.Findings {
		found := models.LiveFinding{CheckFinding: f, FoundAt: at}
		known := slices.ContainsFunc(next.Findings, found.SameProblem) // another version of the package
		if i := slices.IndexFunc(before, found.SameProblem); i >= 0 {
			known, found.FoundAt = true, before[i].FoundAt
		}
		if !known {
			evs = append(evs, event(models.AuditAppVulnerable, r, found))
		}
		next.Findings = append(next.Findings, found)
	}
	var cleared []models.LiveFinding
	for _, f := range before {
		if !slices.ContainsFunc(next.Findings, f.SameProblem) && !slices.ContainsFunc(cleared, f.SameProblem) {
			cleared = append(cleared, f)
			evs = append(evs, event(models.AuditAppVulnerableCleared, r, f))
		}
	}
	return w.Store.SaveLiveCheck(ctx, &next, evs)
}

func event(action string, r *models.LiveRelease, f models.LiveFinding) *models.AuditEvent {
	detail := map[string]string{"slug": r.Slug, "deployment": r.DeploymentID, "commit": r.CommitSHA,
		"package": strings.TrimSpace(f.Package + " " + f.Version), "advisory": f.Rule, "severity": f.Severity}
	if f.Fixed != "" {
		detail["fixed"] = f.Fixed
	}
	return &models.AuditEvent{ID: ids.New("aud"), ActorEmail: "app2it", Action: action, TargetType: "project", TargetID: r.ProjectID, Detail: detail}
}

func (w *Watcher) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}
