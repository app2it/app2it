package github

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

type recordedReport struct {
	statuses []string
	comments []string
}

func (r *recordedReport) SetStatus(_ context.Context, inst int64, repo, sha, state, statusContext, description, target string) error {
	r.statuses = append(r.statuses, strings.Join([]string{repo, sha[:7], state, statusContext, description, target}, "|"))
	return nil
}
func (r *recordedReport) OpenPullRequests(context.Context, int64, string, string) ([]int, error) {
	return []int{3, 4}, nil
}
func (r *recordedReport) UpsertComment(_ context.Context, _ int64, _ string, pr int, marker, body string) error {
	r.comments = append(r.comments, marker+" "+body)
	return nil
}

func TestNotifierReportsConnectedProjects(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemStore()
	for _, p := range []*models.Project{{ID: "prj_1", Slug: "shop", GitHubRepo: "acme/shop", GitHubInstallationID: 42}, {ID: "prj_2", Slug: "plain"}} {
		if err := st.CreateProject(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.TouchPreview(ctx, "prj_1", "shop", "feature/x", time.Now()); err != nil {
		t.Fatal(err)
	}
	rec := &recordedReport{}
	n := &Notifier{App: rec, Store: st, Sync: true, HostURL: func(l string) string { return "https://" + l + ".example.test" }}
	sha := strings.Repeat("a", 40)
	for _, d := range []*models.Deployment{
		{ProjectID: "prj_1", CommitSHA: sha, Status: models.StatusBuilding},
		{ProjectID: "prj_1", CommitSHA: sha, Status: models.StatusReady, DeployedURL: "https://shop.example.test"},
		{ProjectID: "prj_1", CommitSHA: sha, Status: models.StatusFailed, Target: models.TargetNext, ErrorMessage: "build failed"},
		{ProjectID: "prj_1", CommitSHA: sha, Branch: "feature/x", Status: models.StatusReady, Target: models.TargetPreview, DeployedURL: "https://shop--feature-x.example.test"},
		{ProjectID: "prj_2", CommitSHA: sha, Status: models.StatusReady}, // not connected
	} {
		n.Deployment(d)
	}
	want := []string{
		"acme/shop|aaaaaaa|pending|appit|Building|",
		"acme/shop|aaaaaaa|success|appit|Deployed|https://shop.example.test",
		"acme/shop|aaaaaaa|failure|appit/next|Failed: build failed|",
		"acme/shop|aaaaaaa|success|appit/preview|Deployed (private; open with appit preview url)|https://shop--feature-x.example.test",
	}
	if strings.Join(rec.statuses, "\n") != strings.Join(want, "\n") {
		t.Fatalf("statuses:\n%s", strings.Join(rec.statuses, "\n"))
	}
	if len(rec.comments) != 2 || !strings.HasPrefix(rec.comments[0], PreviewCommentMarker) || !strings.Contains(rec.comments[0], "https://shop--feature-x.example.test") {
		t.Fatalf("comments = %v", rec.comments)
	}
}
