package api

import (
	"context"
	"encoding/json"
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

	if rec, res := postDeploy(h, "", pushJSON("legacy", "main", testSHA)); rec.Code != http.StatusOK || res.Status != models.PushIgnored {
		t.Fatalf("push to main on trunk project: got %d %+v", rec.Code, res)
	}
	if rec, res := postDeploy(h, "", pushJSON("legacy", "trunk", testSHA)); rec.Code != http.StatusAccepted || res.Status != models.PushQueued {
		t.Fatalf("push to trunk: got %d %+v", rec.Code, res)
	}
	deps, _ := st.ListDeploymentsByProject(context.Background(), "prj_2")
	if len(deps) != 1 {
		t.Fatalf("expected only the trunk push to create a deployment, got %d", len(deps))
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
	postDeploy(h, "", pushJSON("demo", "feature", testSHA)) // ignored: not the default branch
	postDeploy(h, "", pushJSON("demo", "main", testSHA))
	if calls != 1 {
		t.Fatalf("onQueued called %d times, want 1", calls)
	}
}
