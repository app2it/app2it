package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/app2it/app2it/internal/ids"
	"github.com/app2it/app2it/pkg/dbprov"
	"github.com/app2it/app2it/pkg/logger"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/pages"
	"github.com/app2it/app2it/pkg/store"
	"github.com/app2it/app2it/pkg/usage"
)

// ErrCommitNotFound is returned by a CommitResolver when a ref does not exist.
var ErrCommitNotFound = errors.New("commit not found")

// CommitResolver looks up commits in project repositories, which the git
// server owns.
type CommitResolver interface {
	// ResolveCommit resolves rev, a branch name or full commit SHA, in the
	// repository for slug.
	ResolveCommit(ctx context.Context, slug, rev string) (*models.CommitInfo, error)
}

// Option configures the API handlers.
type Option func(*options)

func WithLogs(b *logger.Broker) Option { return func(o *options) { o.logs = b } }

// LogHistory reads one page of runtime logs for a deployed revision.
// *logger.History implements it.
type LogHistory interface {
	Read(ctx context.Context, revisionARN, token string, start time.Time) (*logger.HistoryPage, error)
}

func WithLogHistory(h LogHistory) Option { return func(o *options) { o.history = h } }

type options struct {
	tokens     TokenPolicy
	identity   IdentityInfo
	browser    *BrowserSessions
	history    LogHistory
	health     HealthMonitor
	logs       *logger.Broker
	onQueued   func()
	databases  dbprov.Manager
	dumper     DatabaseDumper
	links      PreviewLinks
	github     *GitHubSettings
	trees      TreeResolver
	jobs       JobRunner
	tasks      TaskRunner
	liveChecks bool
	protection AppProtection
	pages      *pages.Publisher
	usage      *usage.Service
	// signInRequired is the sign-in deploy check in block mode.
	signInRequired bool
}

// TreeResolver reports a directory's tree hash at a commit (the git server),
// so pushes that change nothing under a project's root dir are skipped.
type TreeResolver interface {
	TreeHash(ctx context.Context, slug, sha, dir string) (string, error)
}

// WithTrees enables skipping monorepo pushes that leave a project's root
// directory unchanged.
func WithTrees(r TreeResolver) Option { return func(o *options) { o.trees = r } }

// PreviewLinks signs access to private hosts; the router implements it.
type PreviewLinks interface {
	SignedURL(ctx context.Context, label, path string, ttl time.Duration) (string, error)
	HostURL(label string) string
}

// WithPreviewLinks enables signed links to previews and the next host.
func WithPreviewLinks(l PreviewLinks) Option { return func(o *options) { o.links = l } }

// AppProtection applies a project's app2it sign-in setting to its routes
// ; the router implements it.
type AppProtection interface {
	ApplyProtection(ctx context.Context, p *models.Project) error
}

// WithAppProtection lets project owners turn on app2it sign-in. Without it
// (no CloudFront routing, or no control-plane host at api.<domain>) the edge
// can't enforce it, so turning it on is refused.
func WithAppProtection(p AppProtection) Option { return func(o *options) { o.protection = p } }

// WithPages enables publishing single pages.
func WithPages(p *pages.Publisher) Option { return func(o *options) { o.pages = p } }

// WithSignInRequired refuses turning off sign-in on an app without an
// exemption, so it can't be turned off between deploys.
func WithSignInRequired(required bool) Option {
	return func(o *options) { o.signInRequired = required }
}

// hostURL is the address of a host label, or the label alone without routing.
func (o options) hostURL(label string) string {
	if o.links == nil {
		return label
	}
	return o.links.HostURL(label)
}

// WithDatabases enables the database endpoints using m (Phase 5).
func WithDatabases(m dbprov.Manager) Option {
	return func(o *options) { o.databases = m }
}

// WithOnQueued registers f to be called after every deployment is queued,
// e.g. to wake the build workers. f must not block.
func WithOnQueued(f func()) Option {
	return func(o *options) { o.onQueued = f }
}

func buildOptions(opts []Option) options {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	return o
}

// queueDeployment records a QUEUED deployment for a commit. Every trigger,
// push or manual, goes through here so deployments are created consistently.
func queueDeployment(ctx context.Context, st store.Store, o options, p *models.Project, sha, branch string, trigger models.DeploymentTrigger, by, target string) (*models.Deployment, error) {
	dep := &models.Deployment{
		ID:          ids.New("dep"),
		ProjectID:   p.ID,
		CommitSHA:   sha,
		Branch:      branch,
		Trigger:     trigger,
		TriggeredBy: by,
		Status:      models.StatusQueued,
		Target:      target,
	}
	if err := st.CreateDeployment(ctx, dep); err != nil {
		return nil, fmt.Errorf("create deployment: %w", err)
	}
	log.Printf("[api] queued %s deployment %s for %s at %s", trigger, dep.ID, p.Slug, shortSHA(sha))
	if o.onQueued != nil {
		o.onQueued()
	}
	return dep, nil
}

// fillTriggeredBy adds the email address of who started each deployment. The
// stored record and the build log keep only the user ID.
func (h *handler) fillTriggeredBy(ctx context.Context, deps ...*models.Deployment) {
	emails := map[string]string{}
	for _, d := range deps {
		id := d.TriggeredBy
		if id == "" || strings.HasPrefix(id, "github:") {
			continue
		}
		email, ok := emails[id]
		if !ok {
			if u, err := h.store.GetUserByID(ctx, id); err == nil {
				email = u.Email
			}
			emails[id] = email
		}
		d.TriggeredByEmail = email
	}
}

// fillTasks adds the runs of each deployment's deploy tasks.
func (h *handler) fillTasks(ctx context.Context, projectID string, deps ...*models.Deployment) {
	byID := make(map[string]*models.Deployment, len(deps))
	ids := make([]string, 0, len(deps))
	for _, d := range deps {
		byID[d.ID] = d
		ids = append(ids, d.ID)
	}
	runs, err := h.store.ListTaskRuns(ctx, projectID, ids)
	if err != nil {
		log.Printf("[api] list task runs of %s: %v", projectID, err)
		return
	}
	for _, r := range runs {
		d := byID[r.DeploymentID]
		d.Tasks = append(d.Tasks, r)
	}
}

func defaultBranch(p *models.Project) string {
	if p.DefaultBranch == "" {
		return "main"
	}
	return p.DefaultBranch
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
