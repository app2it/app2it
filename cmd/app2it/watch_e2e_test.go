package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/api"
	"github.com/app2it/app2it/pkg/auth"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

// TestDeploymentsWatch follows the newest deployment, whether it has finished
// already or not, and fails when it failed.
func TestDeploymentsWatch(t *testing.T) {
	bin := buildCLI(t)
	ctx := context.Background()
	st := store.NewMemStore()
	ada, token, err := auth.CreateUser(ctx, st, "ada@example.com", "Ada", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateProject(ctx, &models.Project{ID: "prj_1", Slug: "demo", OwnerID: ada.ID}); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/api/", api.NewHandler(st, nil, ""))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	d := newBuilder(t, bin, server.URL)
	d.env = append(d.env, "APP2IT_TOKEN="+token)
	watch := func() (string, error) {
		return d.try(t.TempDir(), "app2it", "deployments", "--watch", "--project", "demo")
	}
	add := func(id string, status models.DeploymentStatus, at time.Time) {
		t.Helper()
		if err := st.CreateDeployment(ctx, &models.Deployment{ID: id, ProjectID: "prj_1", CommitSHA: strings.Repeat("a", 40), Branch: "main",
			Status: status, DeployedURL: "https://demo.example.test", CreatedAt: at, BuildLog: "2026-12-30T05:34:07Z # fetching source\n"}); err != nil {
			t.Fatal(err)
		}
	}

	if out, err := watch(); err == nil || !strings.Contains(out, "git push app2it main") {
		t.Fatalf("nothing deployed: %v\n%s", err, out)
	}
	now := time.Now()
	add("dep_1", models.StatusReady, now.Add(-time.Hour))
	if out, err := watch(); err != nil || !strings.Contains(out, "dep_1") || !strings.Contains(out, "Live at https://demo.example.test") {
		t.Fatalf("finished: %v\n%s", err, out)
	}
	want := time.Date(2026, 12, 30, 5, 34, 7, 0, time.UTC).Local().Format("15:04:05") + " # fetching source"
	if out := d.run(t.TempDir(), "app2it", "logs", "dep_1", "--project", "demo"); !strings.Contains(out, "\n"+want) {
		t.Fatalf("log lacks %q:\n%s", want, out)
	}

	if out := d.run(t.TempDir(), "app2it", "logs", "--project", "demo"); !strings.Contains(out, "Deployment dep_1") || !strings.Contains(out, want) {
		t.Fatalf("logs with no ID should show the latest deployment:\n%s", out)
	}
	expired := newBuilder(t, bin, server.URL)
	expired.env = append(expired.env, "APP2IT_TOKEN=app2it_expired")
	if out, err := expired.try(t.TempDir(), "app2it", "logs", "-f", "--project", "demo"); err == nil || !strings.Contains(out, "expired or was revoked") {
		t.Fatalf("expired token: %v\n%s", err, out)
	}

	add("dep_2", models.StatusQueued, now)
	if _, err := st.ClaimNextDeployment(ctx); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(time.Second, func() {
		_ = st.FinishBuild(ctx, "dep_2", models.BuildResult{Status: models.StatusFailed, Error: "npm run build exited 1"})
	})
	out, err := watch()
	for _, part := range []string{"Following dep_2", "==> building", "==> failed", "npm run build exited 1", "app2it logs dep_2"} {
		if err == nil || !strings.Contains(out, part) {
			t.Fatalf("in progress: %v, missing %q\n%s", err, part, out)
		}
	}
}
