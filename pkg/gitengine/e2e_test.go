package gitengine_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/appit-platform/appit/pkg/api"
	"github.com/appit-platform/appit/pkg/auth"
	"github.com/appit-platform/appit/pkg/gitengine"
	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

// TestPushQueuesDeploymentEndToEnd wires the git server to a real control
// plane handler over HTTP, the same way the two daemons are deployed.
func TestPushQueuesDeploymentEndToEnd(t *testing.T) {
	g := newGitCLI(t)
	ctx := context.Background()

	st := store.NewMemStore()
	if err := st.CreateProject(ctx, &models.Project{ID: "prj_1", Slug: "demo", DefaultBranch: "main"}); err != nil {
		t.Fatal(err)
	}
	const token = "internal-secret"
	controlPlane := httptest.NewServer(api.NewInternalHandler(st, token))
	t.Cleanup(controlPlane.Close)

	_, base := startGitServer(t, gitengine.HandlerOptions{
		Hook:       &gitengine.ControlPlane{BaseURL: controlPlane.URL, Token: token},
		AutoCreate: true,
	})

	work := g.initRepo()
	out := g.run(work, "push", base+"/git/demo.git", "main")
	if !strings.Contains(out, "remote: appit: deployment dep_") {
		t.Errorf("expected deployment message in push output:\n%s", out)
	}

	deps, err := st.ListDeploymentsByProject(ctx, "prj_1")
	if err != nil {
		t.Fatal(err)
	}
	if len(deps) != 1 || deps[0].CommitSHA != g.head(work, "HEAD") || deps[0].Status != models.StatusQueued {
		t.Fatalf("unexpected deployments %+v", deps)
	}

	// Other branches deploy private previews (D59); deleting one removes it.
	out = g.run(work, "push", base+"/git/demo.git", "main:refs/heads/dev")
	if !strings.Contains(out, "remote: appit: preview dep_") || !strings.Contains(out, "at demo--dev (private") {
		t.Errorf("expected a preview message:\n%s", out)
	}
	out = g.run(work, "push", base+"/git/demo.git", ":refs/heads/dev")
	if !strings.Contains(out, "remote: appit: deleted dev; its preview will be removed") {
		t.Errorf("expected a preview removal message:\n%s", out)
	}

	// Unregistered projects still store the push but report why nothing deployed.
	out = g.run(work, "push", base+"/git/ghost.git", "main")
	if !strings.Contains(out, `could not start deployment for main: control plane: project "ghost" is not registered`) {
		t.Errorf("expected unregistered project message:\n%s", out)
	}

	if deps, _ := st.ListDeploymentsByProject(ctx, "prj_1"); len(deps) != 2 || deps[0].Target != models.TargetPreview {
		t.Fatalf("expected the main deployment and the dev preview, got %+v", deps)
	}
}

// TestManualDeployAndRollbackEndToEnd covers projects with auto-deploy off:
// pushes only store code, and the public API deploys and rolls back by
// resolving refs through the git server's internal API.
func TestManualDeployAndRollbackEndToEnd(t *testing.T) {
	g := newGitCLI(t)
	ctx := context.Background()
	const token = "internal-secret"

	st := store.NewMemStore()
	owner, ownerToken, err := auth.CreateUser(ctx, st, "owner@example.com", "Owner", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateProject(ctx, &models.Project{ID: "prj_1", OwnerID: owner.ID, Slug: "demo", DefaultBranch: "main", ManualDeploy: true}); err != nil {
		t.Fatal(err)
	}

	mgr, err := gitengine.NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	controlPlane := http.NewServeMux()
	cpServer := httptest.NewServer(controlPlane)
	t.Cleanup(cpServer.Close)

	gitMux := http.NewServeMux()
	gitMux.Handle("/git/", gitengine.NewHandler(mgr, gitengine.HandlerOptions{
		Hook:       &gitengine.ControlPlane{BaseURL: cpServer.URL, Token: token},
		AutoCreate: true,
	}))
	gitMux.Handle("/internal/", gitengine.NewInternalHandler(mgr, token))
	gitServer := httptest.NewServer(gitMux)
	t.Cleanup(gitServer.Close)

	controlPlane.Handle("/internal/", api.NewInternalHandler(st, token))
	controlPlane.Handle("/api/", api.NewHandler(st, &gitengine.Client{BaseURL: gitServer.URL, Token: token}, gitServer.URL))
	remote := gitServer.URL + "/git/demo.git"

	work := g.initRepo()
	first := g.head(work, "HEAD")
	out := g.run(work, "push", remote, "main")
	if !strings.Contains(out, "remote: appit: auto-deploy is off; run `appit deploy "+first[:7]+"` to deploy") {
		t.Errorf("expected auto-deploy-off message:\n%s", out)
	}
	if deps, _ := st.ListDeploymentsByProject(ctx, "prj_1"); len(deps) != 0 {
		t.Fatalf("push must not deploy when auto-deploy is off, got %d", len(deps))
	}

	second := g.commit(work, "index.js", "console.log('v2')\n", "Second")
	g.run(work, "push", remote, "main")
	g.run(work, "push", remote, "main:refs/heads/feature/x")

	deploy := func(body string) (int, models.Deployment) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, cpServer.URL+"/api/projects/demo/deployments", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+ownerToken)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var dep models.Deployment
		_ = json.NewDecoder(resp.Body).Decode(&dep)
		return resp.StatusCode, dep
	}

	// Default ref is the tip of main.
	if code, dep := deploy(""); code != http.StatusAccepted || dep.CommitSHA != second || dep.Branch != "main" || dep.Trigger != models.TriggerManual {
		t.Fatalf("deploy main: %d %+v", code, dep)
	}
	// Rollback to an earlier commit by SHA.
	if code, dep := deploy(`{"ref":"` + first + `"}`); code != http.StatusAccepted || dep.CommitSHA != first || dep.Branch != "" {
		t.Fatalf("rollback: %d %+v", code, dep)
	}
	// Branch names containing slashes resolve through the internal API.
	if code, dep := deploy(`{"ref":"feature/x"}`); code != http.StatusAccepted || dep.CommitSHA != second || dep.Branch != "feature/x" {
		t.Fatalf("deploy feature/x: %d %+v", code, dep)
	}
	if code, _ := deploy(`{"ref":"does-not-exist"}`); code != http.StatusNotFound {
		t.Fatalf("unknown ref status = %d, want 404", code)
	}
	// Three manual deployments, plus the feature/x preview from its push.
	if deps, _ := st.ListDeploymentsByProject(ctx, "prj_1"); len(deps) != 4 {
		t.Fatalf("expected 3 manual deployments and a preview, got %d", len(deps))
	}

	// The git server's internal API requires the shared token.
	resp, err := http.Get(gitServer.URL + "/internal/repos/demo/commits/main")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("unauthenticated resolve status = %d, want 401", resp.StatusCode)
	}
}
