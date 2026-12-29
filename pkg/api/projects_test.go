package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/auth"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

// fakeResolver resolves "main" and testSHA; anything else is not found.
type fakeResolver struct {
	err  error
	revs []string
}

func (f *fakeResolver) ResolveCommit(_ context.Context, slug, rev string) (*models.CommitInfo, error) {
	f.revs = append(f.revs, rev)
	if f.err != nil {
		return nil, f.err
	}
	switch rev {
	case "main":
		return &models.CommitInfo{SHA: testSHA, Branch: "main"}, nil
	case testSHA:
		return &models.CommitInfo{SHA: testSHA}, nil
	}
	return nil, ErrCommitNotFound
}

// apiFixture is the public API with an owner, a second user, and an admin.
type apiFixture struct {
	h                        http.Handler
	st                       *store.MemStore
	owner, other, adminToken string
}

func newProjectAPI(t *testing.T, resolver CommitResolver) (http.Handler, *store.MemStore) {
	t.Helper()
	f := newFixture(t, resolver)
	return withToken(f.h, f.owner), f.st
}

func newFixture(t *testing.T, resolver CommitResolver) *apiFixture {
	t.Helper()
	ctx := context.Background()
	st := store.NewMemStore()
	owner, ownerTok, err := auth.CreateUser(ctx, st, "owner@example.com", "Owner", false)
	if err != nil {
		t.Fatal(err)
	}
	_, otherTok, err := auth.CreateUser(ctx, st, "other@example.com", "Other", false)
	if err != nil {
		t.Fatal(err)
	}
	_, adminTok, err := auth.CreateUser(ctx, st, "admin@example.com", "Admin", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateProject(ctx, &models.Project{ID: "prj_1", OwnerID: owner.ID, Slug: "demo", DefaultBranch: "main", ManualDeploy: true}); err != nil {
		t.Fatal(err)
	}
	noEmailsLogged(t, st)
	return &apiFixture{h: NewHandler(st, resolver, "http://git.test"), st: st, owner: ownerTok, other: otherTok, adminToken: adminTok}
}

// withToken wraps h so every request carries token as a bearer credential.
func withToken(h http.Handler, token string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+token)
		h.ServeHTTP(w, r)
	})
}

func do(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestCreateDeploymentDefaultsToDefaultBranch(t *testing.T) {
	resolver := &fakeResolver{}
	h, st := newProjectAPI(t, resolver)

	// ManualDeploy only affects pushes; explicit deploys always run.
	rec := do(h, http.MethodPost, "/api/projects/demo/deployments", "")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	var dep models.Deployment
	if err := json.Unmarshal(rec.Body.Bytes(), &dep); err != nil {
		t.Fatal(err)
	}
	if dep.CommitSHA != testSHA || dep.Branch != "main" || dep.Trigger != models.TriggerManual || dep.Status != models.StatusQueued {
		t.Errorf("unexpected deployment %+v", dep)
	}
	if len(resolver.revs) != 1 || resolver.revs[0] != "main" {
		t.Errorf("resolved %v, want [main]", resolver.revs)
	}
	if deps, _ := st.ListDeploymentsByProject(context.Background(), "prj_1"); len(deps) != 1 {
		t.Fatalf("expected 1 stored deployment, got %d", len(deps))
	}
}

func TestCreateDeploymentBySHA(t *testing.T) {
	h, _ := newProjectAPI(t, &fakeResolver{})
	rec := do(h, http.MethodPost, "/api/projects/demo/deployments", `{"ref":"`+testSHA+`"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	var dep models.Deployment
	_ = json.Unmarshal(rec.Body.Bytes(), &dep)
	if dep.CommitSHA != testSHA || dep.Branch != "" {
		t.Errorf("unexpected deployment %+v", dep)
	}
}

func TestCreateDeploymentErrors(t *testing.T) {
	tests := []struct {
		name     string
		resolver *fakeResolver
		path     string
		body     string
		want     int
	}{
		{"unknown project", &fakeResolver{}, "/api/projects/ghost/deployments", "", http.StatusNotFound},
		{"unknown ref", &fakeResolver{}, "/api/projects/demo/deployments", `{"ref":"nope"}`, http.StatusNotFound},
		{"git server down", &fakeResolver{err: errors.New("connection refused")}, "/api/projects/demo/deployments", "", http.StatusBadGateway},
		{"invalid json", &fakeResolver{}, "/api/projects/demo/deployments", "{", http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, st := newProjectAPI(t, tt.resolver)
			rec := do(h, http.MethodPost, tt.path, tt.body)
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tt.want, rec.Body)
			}
			var body apiError
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Error == "" {
				t.Errorf("expected JSON error body, got %s", rec.Body)
			}
			if deps, _ := st.ListDeploymentsByProject(context.Background(), "prj_1"); len(deps) != 0 {
				t.Errorf("expected no deployments, got %d", len(deps))
			}
		})
	}
}

func TestUpdateProjectTogglesManualDeploy(t *testing.T) {
	h, st := newProjectAPI(t, &fakeResolver{})
	ctx := context.Background()

	rec := do(h, http.MethodPatch, "/api/projects/demo", `{"manual_deploy":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	if p, _ := st.GetProjectBySlug(ctx, "demo"); p.ManualDeploy {
		t.Fatal("expected manual_deploy to be turned off")
	}

	// Omitted fields are left unchanged.
	do(h, http.MethodPatch, "/api/projects/demo", `{"manual_deploy":true}`)
	do(h, http.MethodPatch, "/api/projects/demo", `{}`)
	if p, _ := st.GetProjectBySlug(ctx, "demo"); !p.ManualDeploy {
		t.Fatal("empty PATCH must not reset manual_deploy")
	}

	if rec := do(h, http.MethodPatch, "/api/projects/ghost", `{}`); rec.Code != http.StatusNotFound {
		t.Errorf("unknown project status = %d, want 404", rec.Code)
	}
}

func TestProjectRoutesRequireAccess(t *testing.T) {
	f := newFixture(t, &fakeResolver{})

	// Unauthenticated and invalid tokens are rejected before routing.
	rec := do(f.h, http.MethodPost, "/api/projects/demo/deployments", "")
	if rec.Code != http.StatusUnauthorized || rec.Header().Get("WWW-Authenticate") == "" {
		t.Fatalf("no token: status %d, WWW-Authenticate %q", rec.Code, rec.Header().Get("WWW-Authenticate"))
	}
	if rec := do(withToken(f.h, "app2it_bogus"), http.MethodPost, "/api/projects/demo/deployments", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bogus token: status %d", rec.Code)
	}

	// Another user's project looks like it does not exist.
	for _, req := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/projects/demo/deployments", ""},
		{http.MethodPatch, "/api/projects/demo", `{"manual_deploy":false}`},
	} {
		if rec := do(withToken(f.h, f.other), req.method, req.path, req.body); rec.Code != http.StatusNotFound {
			t.Errorf("non-owner %s %s: status %d, want 404", req.method, req.path, rec.Code)
		}
	}
	if deps, _ := f.st.ListDeploymentsByProject(context.Background(), "prj_1"); len(deps) != 0 {
		t.Fatalf("non-owner created deployments: %+v", deps)
	}

	// Admins can manage any project.
	if rec := do(withToken(f.h, f.adminToken), http.MethodPost, "/api/projects/demo/deployments", ""); rec.Code != http.StatusAccepted {
		t.Fatalf("admin deploy: status %d: %s", rec.Code, rec.Body)
	}
}

func TestOwnerlessProjectsAreAdminOnly(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	if err := f.st.CreateProject(context.Background(), &models.Project{ID: "prj_old", Slug: "legacy", DefaultBranch: "main"}); err != nil {
		t.Fatal(err)
	}
	if rec := do(withToken(f.h, f.owner), http.MethodPost, "/api/projects/legacy/deployments", ""); rec.Code != http.StatusNotFound {
		t.Errorf("regular user on ownerless project: status %d, want 404", rec.Code)
	}
	if rec := do(withToken(f.h, f.adminToken), http.MethodPost, "/api/projects/legacy/deployments", ""); rec.Code != http.StatusAccepted {
		t.Errorf("admin on ownerless project: status %d, want 202", rec.Code)
	}
}

func TestListAndGetDeployments(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	ctx := context.Background()
	other, _ := f.st.GetUserByEmail(ctx, "other@example.com")
	if err := f.st.CreateProject(ctx, &models.Project{ID: "prj_2", OwnerID: other.ID, Slug: "theirs"}); err != nil {
		t.Fatal(err)
	}
	base := time.Now().Add(-time.Hour)
	for i, d := range []*models.Deployment{
		{ID: "dep_old", ProjectID: "prj_1", BuildLog: "old log"},
		{ID: "dep_new", ProjectID: "prj_1", BuildLog: "new log", Status: models.StatusFailed, ErrorMessage: "boom"},
		{ID: "dep_theirs", ProjectID: "prj_2", BuildLog: "secret"},
	} {
		d.CreatedAt = base.Add(time.Duration(i) * time.Minute)
		if err := f.st.CreateDeployment(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	owner := withToken(f.h, f.owner)

	rec := do(owner, http.MethodGet, "/api/projects/demo/deployments", "")
	var list []models.Deployment
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &list) != nil {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	if len(list) != 2 || list[0].ID != "dep_new" || list[1].ID != "dep_old" {
		t.Fatalf("list should be newest first: %+v", list)
	}
	if list[0].BuildLog != "" || list[0].ErrorMessage != "boom" {
		t.Errorf("list must omit logs but keep errors: %+v", list[0])
	}

	rec = do(owner, http.MethodGet, "/api/projects/demo/deployments/dep_new", "")
	var d models.Deployment
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &d) != nil || d.BuildLog != "new log" {
		t.Fatalf("get: %d %s", rec.Code, rec.Body)
	}

	// Deployments of other projects are not reachable through this one, or at all.
	for _, path := range []string{"/api/projects/demo/deployments/dep_theirs", "/api/projects/theirs/deployments/dep_theirs", "/api/projects/theirs/deployments"} {
		if rec := do(owner, http.MethodGet, path, ""); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s: status %d, want 404", path, rec.Code)
		}
	}
}
