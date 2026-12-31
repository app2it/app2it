package main

import (
	"context"
	"errors"
	"log"
	"strings"
	"time"
	"unicode"

	"github.com/app2it/app2it/pkg/api"
	"github.com/app2it/app2it/pkg/logger"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

// fixtureResolver accepts the default branch and any 40-character hex commit.
// The console test server has no git repository (MemStore does not init one).
type fixtureResolver struct{}

func (fixtureResolver) ResolveCommit(_ context.Context, _, rev string) (*models.CommitInfo, error) {
	if rev == "main" {
		return &models.CommitInfo{SHA: strings.Repeat("a", 40), Branch: "main"}, nil
	}
	if len(rev) == 40 && isHex(rev) {
		return &models.CommitInfo{SHA: strings.ToLower(rev)}, nil
	}
	return nil, api.ErrCommitNotFound
}

func isHex(s string) bool {
	for _, c := range s {
		if !unicode.Is(unicode.ASCII_Hex_Digit, c) {
			return false
		}
	}
	return s != ""
}

// fixtureHistory returns one runtime line for a deployed revision. A cursor
// ends the page so the console does not offer a second fetch as a viewer.
type fixtureHistory struct{}

func (fixtureHistory) Read(_ context.Context, revisionARN, token string, _ time.Time) (*logger.HistoryPage, error) {
	if token != "" || revisionARN == "" {
		return &logger.HistoryPage{Events: []logger.Event{}}, nil
	}
	return &logger.HistoryPage{Events: []logger.Event{{
		ID: 1, Time: time.Unix(1, 0).UTC(), Source: "runtime", Message: "listening on 8080",
	}}}, nil
}

// fixtureRoutes gives a page an address that leads nowhere.
type fixtureRoutes struct{}

func (fixtureRoutes) PublishPage(context.Context, *models.Project) error { return nil }
func (fixtureRoutes) HostURL(slug string) string                         { return "https://" + slug + ".example.test" }

// settleDeployments runs the real claim and finish store path for every
// queued deployment. Promote and rollback keep the source artifact and revision
// so a second promote is refused and rollback can tell the bundles apart.
func settleDeployments(st store.Store) {
	ctx := context.Background()
	for {
		d, err := st.ClaimNextDeployment(ctx)
		if errors.Is(err, store.ErrNotFound) {
			return
		}
		if err != nil {
			log.Printf("claim deployment: %v", err)
			return
		}
		artifact, revision, entry := "", "", "server.js"
		if d.SourceDeploymentID != "" {
			source, err := st.GetDeploymentByID(ctx, d.SourceDeploymentID)
			if err != nil {
				log.Printf("load source %s: %v", d.SourceDeploymentID, err)
				_ = st.FinishBuild(ctx, d.ID, models.BuildResult{Status: models.StatusFailed, Error: "source deployment is missing", Log: "source deployment is missing"})
				continue
			}
			artifact, revision, entry = source.S3ArtifactKey, source.RevisionID, source.Entry
		}
		if artifact == "" {
			artifact = "bundles/" + d.CommitSHA + ".zip"
		}
		if revision == "" {
			prefix := d.CommitSHA
			if len(prefix) > 12 {
				prefix = prefix[:12]
			}
			revision = "rev-" + prefix
		}
		if entry == "" {
			entry = "server.js"
		}
		text := "build ok"
		if d.Trigger == models.TriggerPromote || d.Trigger == models.TriggerRollback {
			text = "reused bundle"
		}
		if err := st.FinishBuild(ctx, d.ID, models.BuildResult{
			Status: models.StatusDeploying, Log: text, ArtifactKey: artifact, Entry: entry,
		}); err != nil {
			log.Printf("finish build %s: %v", d.ID, err)
			continue
		}
		if err := st.FinishDeploy(ctx, d.ID, models.DeployOutcome{
			Status:      models.StatusReady,
			FunctionARN: "arn:aws:lambda:us-east-1:000000000000:function:app2it-test:" + d.ID,
			RevisionID:  revision,
			Log:         text,
		}); err != nil {
			log.Printf("finish deploy %s: %v", d.ID, err)
		}
	}
}
