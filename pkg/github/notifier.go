package github

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

// PreviewCommentMarker identifies appit's one comment per pull request.
const PreviewCommentMarker = "<!-- appit-preview -->"

// Reporter is what the Notifier needs from the App.
type Reporter interface {
	SetStatus(ctx context.Context, installation int64, repo, sha, state, statusContext, description, targetURL string) error
	OpenPullRequests(ctx context.Context, installation int64, repo, branch string) ([]int, error)
	UpsertComment(ctx context.Context, installation int64, repo string, pr int, marker, body string) error
}

// Notifier reports deployments of GitHub-connected projects back to GitHub:
// a commit status per target, and for previews a comment on the branch's
// open pull requests.
type Notifier struct {
	App     Reporter
	Store   store.Store
	HostURL func(label string) string
	// Sync runs reports inline (tests); otherwise each runs in the background
	// so GitHub latency never slows a build.
	Sync bool
}

// Deployment reports dep's current state.
func (n *Notifier) Deployment(dep *models.Deployment) {
	if n.Sync {
		n.report(dep)
		return
	}
	go n.report(dep)
}

func (n *Notifier) report(dep *models.Deployment) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p, err := n.Store.GetProjectByID(ctx, dep.ProjectID)
	if err != nil || p.GitHubRepo == "" || p.GitHubInstallationID == 0 || dep.CommitSHA == "" {
		return
	}
	statusContext := "appit"
	switch dep.Target {
	case models.TargetPreview:
		statusContext = "appit/preview"
	case models.TargetNext:
		statusContext = "appit/next"
	}
	state, description, target := StatePending, "", ""
	switch dep.Status {
	case models.StatusQueued:
		description = "Queued"
	case models.StatusBuilding:
		description = "Building"
	case models.StatusDeploying:
		description = "Deploying"
	case models.StatusReady, models.StatusBuilt:
		state, description, target = StateSuccess, "Deployed", dep.DeployedURL
		if dep.Target != "" && dep.Target != models.TargetLive {
			description = "Deployed (private; open with appit preview url)"
		}
	case models.StatusSkipped:
		state, description = StateError, "Skipped: a newer push replaced it"
	case models.StatusFailed:
		state, description = StateFailure, "Failed: "+dep.ErrorMessage
	case models.StatusChecksFailed:
		state, description = StateFailure, "Stopped: "+dep.ErrorMessage
	default:
		return
	}
	if err := n.App.SetStatus(ctx, p.GitHubInstallationID, p.GitHubRepo, dep.CommitSHA, state, statusContext, description, target); err != nil {
		log.Printf("[github] status for %s %s: %v", dep.ID, dep.CommitSHA[:7], err)
	}
	if dep.Target != models.TargetPreview || dep.Status != models.StatusReady {
		return
	}
	preview, err := n.Store.GetPreview(ctx, p.ID, dep.Branch)
	if err != nil {
		return
	}
	prs, err := n.App.OpenPullRequests(ctx, p.GitHubInstallationID, p.GitHubRepo, dep.Branch)
	if err != nil {
		log.Printf("[github] pull requests for %s: %v", dep.Branch, err)
		return
	}
	body := PreviewComment(p.Slug, preview, n.HostURL(preview.Label))
	for _, pr := range prs {
		if err := n.App.UpsertComment(ctx, p.GitHubInstallationID, p.GitHubRepo, pr, PreviewCommentMarker, body); err != nil {
			log.Printf("[github] comment on #%d: %v", pr, err)
		}
	}
}

// PreviewComment is the pull request comment for a deployed preview. It names
// the host but never contains a signed link: anyone who can read the pull
// request would otherwise get access.
func PreviewComment(slug string, preview *models.Preview, host string) string {
	sha := preview.CommitSHA
	if len(sha) > 7 {
		sha = sha[:7]
	}
	return fmt.Sprintf("**appit preview** of `%s` (%s) is deployed at %s\n\nIt is private: open it with `appit preview url %s --project %s`. "+
		"It uses the production database.", preview.Branch, sha, host, preview.Branch, slug)
}
