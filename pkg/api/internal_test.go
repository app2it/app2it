package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

const testSHA = "0123456789abcdef0123456789abcdef01234567"

func newTestHandler(t *testing.T, token string) (http.Handler, *store.MemStore) {
	t.Helper()
	st := store.NewMemStore()
	ctx := context.Background()
	for _, p := range []*models.Project{
		{ID: "prj_1", Slug: "demo", Name: "Demo", DefaultBranch: "main"},
		{ID: "prj_2", Slug: "legacy", Name: "Legacy", DefaultBranch: "trunk"},
		{ID: "prj_3", Slug: "gated", Name: "Gated", DefaultBranch: "main", ManualDeploy: true},
	} {
		if err := st.CreateProject(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	return NewInternalHandler(st, token), st
}

func postDeploy(h http.Handler, token, body string) (*httptest.ResponseRecorder, models.PushResult) {
	req := httptest.NewRequest(http.MethodPost, "/internal/deploy", strings.NewReader(body))
	if token != "" {
		req.Header.Set(InternalTokenHeader, token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var res models.PushResult
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	return rec, res
}

func pushJSON(slug, branch, sha string) string {
	b, _ := json.Marshal(models.PushEvent{ProjectSlug: slug, Branch: branch, CommitSHA: sha, PushedBy: "dev@example.com"})
	return string(b)
}

func TestDeployQueuesDefaultBranchPush(t *testing.T) {
	h, st := newTestHandler(t, "")
	rec, res := postDeploy(h, "", pushJSON("demo", "main", testSHA))

	if rec.Code != http.StatusAccepted || res.Status != models.PushQueued || res.DeploymentID == "" {
		t.Fatalf("got %d %+v", rec.Code, res)
	}
	deps, err := st.ListDeploymentsByProject(context.Background(), "prj_1")
	if err != nil {
		t.Fatal(err)
	}
	if len(deps) != 1 {
		t.Fatalf("expected 1 deployment, got %d", len(deps))
	}
	d := deps[0]
	if d.ID != res.DeploymentID || d.CommitSHA != testSHA || d.Branch != "main" || d.Status != models.StatusQueued || d.Trigger != models.TriggerPush {
		t.Errorf("unexpected deployment %+v", d)
	}
}

func TestDeployRespectsProjectDefaultBranch(t *testing.T) {
	h, st := newTestHandler(t, "")

	// On a trunk project, main is just another branch: it gets a preview (D59).
	if rec, res := postDeploy(h, "", pushJSON("legacy", "main", testSHA)); rec.Code != http.StatusAccepted || !strings.Contains(res.Message, "preview") {
		t.Fatalf("push to main on trunk project: got %d %+v", rec.Code, res)
	}
	if rec, res := postDeploy(h, "", pushJSON("legacy", "trunk", testSHA)); rec.Code != http.StatusAccepted || res.Status != models.PushQueued {
		t.Fatalf("push to trunk: got %d %+v", rec.Code, res)
	}
	deps, _ := st.ListDeploymentsByProject(context.Background(), "prj_2")
	targets := map[string]string{}
	for _, d := range deps {
		targets[d.Branch] = d.Target
	}
	if len(deps) != 2 || targets["trunk"] != models.TargetLive || targets["main"] != models.TargetPreview {
		t.Fatalf("only trunk deploys live; got %v", targets)
	}
}

func TestDeployIgnoresPushWhenManualDeploy(t *testing.T) {
	h, st := newTestHandler(t, "")
	rec, res := postDeploy(h, "", pushJSON("gated", "main", testSHA))

	if rec.Code != http.StatusOK || res.Status != models.PushIgnored {
		t.Fatalf("got %d %+v", rec.Code, res)
	}
	if !strings.Contains(res.Message, "appit deploy 0123456") {
		t.Errorf("message should tell the developer how to deploy, got %q", res.Message)
	}
	if deps, _ := st.ListDeploymentsByProject(context.Background(), "prj_3"); len(deps) != 0 {
		t.Fatalf("expected no deployments, got %d", len(deps))
	}
}

func TestDeployErrors(t *testing.T) {
	h, _ := newTestHandler(t, "s3cret")

	tests := []struct {
		name  string
		token string
		body  string
		want  int
	}{
		{"missing token", "", pushJSON("demo", "main", testSHA), http.StatusUnauthorized},
		{"wrong token", "nope", pushJSON("demo", "main", testSHA), http.StatusUnauthorized},
		{"unknown project", "s3cret", pushJSON("ghost", "main", testSHA), http.StatusNotFound},
		{"malformed json", "s3cret", "{", http.StatusBadRequest},
		{"short sha", "s3cret", pushJSON("demo", "main", "abc123"), http.StatusBadRequest},
		{"missing branch", "s3cret", pushJSON("demo", "", testSHA), http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec, res := postDeploy(h, tt.token, tt.body)
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d (%+v)", rec.Code, tt.want, res)
			}
			if res.Status != models.PushError || res.Message == "" {
				t.Errorf("expected error result with message, got %+v", res)
			}
		})
	}
}

func TestOnQueuedIsCalled(t *testing.T) {
	st := store.NewMemStore()
	if err := st.CreateProject(context.Background(), &models.Project{ID: "prj_1", Slug: "demo", DefaultBranch: "main"}); err != nil {
		t.Fatal(err)
	}
	calls := 0
	h := NewInternalHandler(st, "", WithOnQueued(func() { calls++ }))
	postDeploy(h, "", pushJSON("demo", "feature", testSHA)) // a preview
	postDeploy(h, "", pushJSON("demo", "main", testSHA))
	postDeploy(h, "", `{"project_slug":"demo","branch":"feature","deleted":true}`) // nothing to build
	if calls != 2 {
		t.Fatalf("onQueued called %d times, want 2", calls)
	}
}

func TestPushRoutesPreviewsAndVerifyFirst(t *testing.T) {
	ctx := context.Background()
	h, st := newTestHandler(t, "")
	if err := st.CreateProject(ctx, &models.Project{ID: "prj_4", Slug: "careful", DefaultBranch: "main", VerifyFirst: true}); err != nil {
		t.Fatal(err)
	}

	// Branch pushes deploy previews even while auto-deploy is off.
	rec, res := postDeploy(h, "", pushJSON("gated", "feature/Login", testSHA))
	if rec.Code != http.StatusAccepted || !strings.Contains(res.Message, "gated--feature-login") || !strings.Contains(res.Message, "appit preview url feature/Login") {
		t.Fatalf("preview push: %d %+v", rec.Code, res)
	}
	dep, _ := st.GetDeploymentByID(ctx, res.DeploymentID)
	if dep.Target != models.TargetPreview || dep.Branch != "feature/Login" {
		t.Fatalf("preview deployment = %+v", dep)
	}
	if pv, err := st.GetPreview(ctx, "prj_3", "feature/Login"); err != nil || pv.Label != "gated--feature-login" {
		t.Fatalf("preview = %+v, %v", pv, err)
	}

	// Verify-first sends default-branch pushes to the next host.
	rec, res = postDeploy(h, "", pushJSON("careful", "main", testSHA))
	if rec.Code != http.StatusAccepted || !strings.Contains(res.Message, "careful--next") || !strings.Contains(res.Message, "appit promote") {
		t.Fatalf("verify-first push: %d %+v", rec.Code, res)
	}
	if dep, _ := st.GetDeploymentByID(ctx, res.DeploymentID); dep.Target != models.TargetNext {
		t.Fatalf("verify-first deployment = %+v", dep)
	}

	// Deleting the branch requests removal; deleting an unknown one is ignored.
	rec, res = postDeploy(h, "", `{"project_slug":"gated","branch":"feature/Login","deleted":true}`)
	if rec.Code != http.StatusOK || !strings.Contains(res.Message, "will be removed") {
		t.Fatalf("delete: %d %+v", rec.Code, res)
	}
	if pv, _ := st.GetPreview(ctx, "prj_3", "feature/Login"); !pv.RemoveRequested {
		t.Fatal("deleting the branch must request removal")
	}
	if rec, res := postDeploy(h, "", `{"project_slug":"gated","branch":"other","deleted":true}`); rec.Code != http.StatusOK || !strings.Contains(res.Message, "no preview") {
		t.Fatalf("delete without preview: %d %+v", rec.Code, res)
	}
	if rec, _ := postDeploy(h, "", `{"project_slug":"gated","branch":"x","deleted":true,"commit_sha":"`+testSHA+`"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("deletion with a commit: %d", rec.Code)
	}
}

func TestPreviewLimit(t *testing.T) {
	h, st := newTestHandler(t, "")
	for i := 0; i < models.MaxPreviews; i++ {
		if rec, res := postDeploy(h, "", pushJSON("demo", fmt.Sprintf("b%d", i), testSHA)); rec.Code != http.StatusAccepted {
			t.Fatalf("preview %d: %d %+v", i, rec.Code, res)
		}
	}
	rec, res := postDeploy(h, "", pushJSON("demo", "one-too-many", testSHA))
	if rec.Code != http.StatusConflict || !strings.Contains(res.Message, "appit preview rm") {
		t.Fatalf("over the limit: %d %+v", rec.Code, res)
	}
	// Existing previews keep updating.
	if rec, _ := postDeploy(h, "", pushJSON("demo", "b0", testSHA)); rec.Code != http.StatusAccepted {
		t.Fatalf("update of an existing preview: %d", rec.Code)
	}
	if list, _ := st.ListPreviews(context.Background(), "prj_1"); len(list) != models.MaxPreviews {
		t.Fatalf("previews = %d", len(list))
	}
}
