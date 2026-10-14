package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"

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

// queueDeployment records a QUEUED deployment for a commit. Every trigger,
// push or manual, goes through here so deployments are created consistently.
func queueDeployment(ctx context.Context, st store.Store, p *models.Project, sha, branch string, trigger models.DeploymentTrigger) (*models.Deployment, error) {
	dep := &models.Deployment{
		ID:        newID("dep"),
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

// newID returns a random identifier such as "dep_1f2e3d4c5b6a7980".
func newID(prefix string) string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	return prefix + "_" + hex.EncodeToString(b)
}
