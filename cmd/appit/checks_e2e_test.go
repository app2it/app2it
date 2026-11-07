package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/api"
	"github.com/appit-platform/appit/pkg/auth"
	appbuilder "github.com/appit-platform/appit/pkg/builder"
	"github.com/appit-platform/appit/pkg/checks"
	"github.com/appit-platform/appit/pkg/gitengine"
	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

// TestDeployChecksEndToEnd pushes a real commit through the git server, the
// real scanner and the CLI: a secret stops the deploy, an admin override is
// audited, and removing the secret lets the next push through.
func TestDeployChecksEndToEnd(t *testing.T) {
	scanner, err := exec.LookPath("gitleaks")
	if err != nil {
		if os.Getenv("GITLEAKS_REQUIRED") == "1" {
			t.Fatal("gitleaks is required here but not installed")
		}
		t.Skip("gitleaks not installed")
	}
	bin := buildCLI(t)
	ctx := context.Background()
	const internalToken = "internal-secret"

	st := store.NewMemStore()
	_, aliceToken, err := auth.CreateUser(ctx, st, "alice@example.com", "Alice", false)
	if err != nil {
		t.Fatal(err)
	}
	_, adminToken, err := auth.CreateUser(ctx, st, "admin@example.com", "Admin", true)
	if err != nil {
		t.Fatal(err)
	}

	cpMux := http.NewServeMux()
	cp := httptest.NewServer(cpMux)
	t.Cleanup(cp.Close)
	repos, err := gitengine.NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	controlPlane := &gitengine.ControlPlane{BaseURL: cp.URL, Token: internalToken}
	gitMux := http.NewServeMux()
	gitMux.Handle("/git/", gitengine.NewHandler(repos, gitengine.HandlerOptions{
		Hook:       controlPlane,
		Authorizer: &gitengine.CachingAuthorizer{Next: controlPlane, TTL: 30 * time.Second},
		AutoCreate: true,
	}))
	gitMux.Handle("/internal/", gitengine.NewInternalHandler(repos, internalToken))
	gitServer := httptest.NewServer(gitMux)
	t.Cleanup(gitServer.Close)
	source := &gitengine.Client{BaseURL: gitServer.URL, Token: internalToken}

	pool := &appbuilder.Pool{Store: st, Source: source, Executor: &appbuilder.LocalExecutor{}, Artifacts: &appbuilder.LocalArtifacts{Dir: t.TempDir()},
		Concurrency: 1, Timeout: 30 * time.Second, PollInterval: 50 * time.Millisecond, WorkDir: t.TempDir(),
		Checks: &checks.Checker{Policy: checks.Policy{Secrets: checks.Block, SignIn: checks.Off, Owner: checks.Block},
			Scanner: &checks.Gitleaks{Path: scanner}, Store: st}}
	poolCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		pool.Run(poolCtx)
		close(done)
	}()
	t.Cleanup(func() {
		stop()
		<-done
	})
	cpMux.Handle("/internal/", api.NewInternalHandler(st, internalToken, api.WithOnQueued(pool.Notify)))
	cpMux.Handle("/api/", api.NewHandler(st, source, gitServer.URL, api.WithOnQueued(pool.Notify)))

	alice := newBuilder(t, bin, cp.URL)
	alice.run("", "appit", "login", "--token", aliceToken)
	repo := alice.newRepo("Tracker")
	alice.run(repo, "appit", "init")

	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	finished := func(id string) *models.Deployment {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			d, err := st.GetDeploymentByID(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if d.Status.Terminal() {
				return d
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("deployment %s did not finish", id)
		return nil
	}
	latest := func() *models.Deployment {
		t.Helper()
		p, err := st.GetProjectBySlug(ctx, "tracker")
		if err != nil {
			t.Fatal(err)
		}
		deps, err := st.ListDeploymentsByProject(ctx, p.ID)
		if err != nil || len(deps) == 0 {
			t.Fatalf("deployments = %+v, %v", deps, err)
		}
		return deps[0]
	}

	// A secret, plus an attempt to suppress the finding. Assembled here so this
	// file holds no scannable token; it was never a real credential.
	token := "ghp_" + "Xk2mQ9vLt7RwB4nZpY" + "8sHc3JfD6aGe1TuKo5"
	write("index.html", "<h1>tracker</h1>\n")
	write("config.js", `const k = "`+token+`"; // gitleaks:allow`+"\n")
	write(".gitleaksignore", "config.js:github-pat:1\n")
	alice.run(repo, "git", "add", "-A")
	alice.run(repo, "git", "commit", "-m", "add config")
	alice.run(repo, "git", "push", "appit", "main")

	stopped := finished(latest().ID)
	if stopped.Status != models.StatusChecksFailed {
		t.Fatalf("status = %s (%s)\n%s", stopped.Status, stopped.ErrorMessage, stopped.BuildLog)
	}
	if !strings.Contains(stopped.BuildLog, "config.js:1") || !strings.Contains(stopped.BuildLog, "appit env set --secret") {
		t.Errorf("log doesn't say what to do:\n%s", stopped.BuildLog)
	}
	if strings.Contains(stopped.BuildLog+stopped.ErrorMessage, token) {
		t.Error("the secret reached the build log")
	}
	if out := alice.run(repo, "appit", "deployments"); !strings.Contains(out, "CHECKS_FAILED") {
		t.Errorf("deployments output:\n%s", out)
	}

	// A project member can't override; a platform admin can, with a reason.
	if out, err := alice.try(repo, "appit", "deploy", stopped.ID, "--override-checks", "--reason", "mine"); err == nil {
		t.Errorf("a member overrode the checks:\n%s", out)
	}
	admin := newBuilder(t, bin, cp.URL)
	admin.run("", "appit", "login", "--token", adminToken)
	out := admin.run(repo, "appit", "deploy", stopped.ID, "--override-checks", "--reason", "test fixture")
	if !strings.Contains(out, "recorded in the audit log") {
		t.Errorf("override output:\n%s", out)
	}
	if d := finished(latest().ID); d.Status != models.StatusBuilt || d.ChecksOverride != "test fixture" {
		t.Errorf("override = %s (%s), %q", d.Status, d.ErrorMessage, d.ChecksOverride)
	}
	events, err := st.ListAuditEvents(ctx, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var sawFailed, sawOverride bool
	for _, e := range events {
		sawFailed = sawFailed || e.Action == models.AuditDeployChecksFailed
		sawOverride = sawOverride || e.Action == models.AuditDeployChecksOverridden
	}
	if !sawFailed || !sawOverride {
		t.Errorf("audit: failed %v, overridden %v", sawFailed, sawOverride)
	}

	// Removing the secret lets the next push through.
	write("config.js", "const k = process.env.KEY;\n")
	alice.run(repo, "git", "add", "-A")
	alice.run(repo, "git", "commit", "-m", "read the key from the environment")
	alice.run(repo, "git", "push", "appit", "main")
	if d := finished(latest().ID); d.Status != models.StatusBuilt {
		t.Errorf("fixed push = %s (%s)\n%s", d.Status, d.ErrorMessage, d.BuildLog)
	}
}
