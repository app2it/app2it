package api

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/appit-platform/appit/internal/ids"
	"github.com/appit-platform/appit/pkg/dbprov"
	"github.com/appit-platform/appit/pkg/logger"
	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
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

func WithLogHistory(h *logger.History) Option { return func(o *options) { o.history = h } }

type options struct {
	history   *logger.History
	logs      *logger.Broker
	onQueued  func()
	databases dbprov.Manager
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
func queueDeployment(ctx context.Context, st store.Store, o options, p *models.Project, sha, branch string, trigger models.DeploymentTrigger) (*models.Deployment, error) {
	dep := &models.Deployment{
		ID:        ids.New("dep"),
		ProjectID: p.ID,
		CommitSHA: sha,
		Branch:    branch,
		Trigger:   trigger,
		Status:    models.StatusQueued,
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
