package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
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

func newProjectAPI(t *testing.T, resolver CommitResolver) (http.Handler, *store.MemStore) {
	t.Helper()
	st := store.NewMemStore()
	if err := st.CreateProject(context.Background(), &models.Project{ID: "prj_1", Slug: "demo", DefaultBranch: "main", ManualDeploy: true}); err != nil {
		t.Fatal(err)
	}
	return NewHandler(st, resolver), st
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
