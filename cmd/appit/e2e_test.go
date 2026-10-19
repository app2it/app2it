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
	"github.com/appit-platform/appit/pkg/gitengine"
	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

// buildCLI compiles this package into a temporary appit binary.
func buildCLI(t *testing.T) string {
	t.Helper()
	for _, tool := range []string{"go", "git"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not installed", tool)
		}
	}
	bin := filepath.Join(t.TempDir(), "appit")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build appit: %v\n%s", err, out)
	}
	return bin
}

// developer is one person's machine: their own HOME, git config, and appit login.
type developer struct {
	t   *testing.T
	bin string
	env []string
}

func newDeveloper(t *testing.T, bin, apiURL string) *developer {
	t.Helper()
	home := t.TempDir()
	// A global helper that hands out a wrong password: appit init must make
	// git ignore it for the appit git server.
	gitconfig := filepath.Join(home, ".gitconfig")
	cfg := "[user]\n\tname = Dev\n\temail = dev@example.com\n[init]\n\tdefaultBranch = main\n" +
		"[credential]\n\thelper = \"!f() { echo username=x; echo password=wrong-password; }; f\"\n"
	if err := os.WriteFile(gitconfig, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, ".config"),
		"GIT_CONFIG_GLOBAL=" + gitconfig, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "APPIT_API_URL=" + apiURL}
	return &developer{t: t, bin: bin, env: env}
}

func (d *developer) try(dir, name string, args ...string) (string, error) {
	d.t.Helper()
	if name == "appit" {
		name = d.bin
	}
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = d.env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (d *developer) run(dir, name string, args ...string) string {
	d.t.Helper()
	out, err := d.try(dir, name, args...)
	if err != nil {
		d.t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
	return out
}

// newRepo creates a git repository with one commit in a directory named dirName.
func (d *developer) newRepo(dirName string) string {
	d.t.Helper()
	dir := filepath.Join(d.t.TempDir(), dirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		d.t.Fatal(err)
	}
	d.run(dir, "git", "init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "index.js"), []byte("console.log('hi')\n"), 0o644); err != nil {
		d.t.Fatal(err)
	}
	d.run(dir, "git", "add", ".")
	d.run(dir, "git", "commit", "-qm", "Initial commit")
	return dir
}

// TestInitAndPushEndToEnd: create user -> appit login -> appit init -> git
// push through the credential helper -> deployment queued, with the real
// control plane and git server wired together over HTTP.
func TestInitAndPushEndToEnd(t *testing.T) {
	bin := buildCLI(t)
	ctx := context.Background()
	const internalToken = "internal-secret"

	st := store.NewMemStore()
	_, aliceToken, err := auth.CreateUser(ctx, st, "alice@example.com", "Alice", false)
	if err != nil {
		t.Fatal(err)
	}
	_, bobToken, err := auth.CreateUser(ctx, st, "bob@example.com", "Bob", false)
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

	cpMux.Handle("/internal/", api.NewInternalHandler(st, internalToken))
	cpMux.Handle("/api/", api.NewHandler(st, &gitengine.Client{BaseURL: gitServer.URL, Token: internalToken}, gitServer.URL))

	// Alice logs in, creates a project from her repo, and pushes.
	alice := newDeveloper(t, bin, cp.URL)
	alice.run("", "appit", "login", "--token", aliceToken)
	repo := alice.newRepo("My App")

	out := alice.run(repo, "appit", "init")
	if !strings.Contains(out, "Created project my-app") {
		t.Fatalf("unexpected init output:\n%s", out)
	}
	if got := strings.TrimSpace(alice.run(repo, "git", "remote", "get-url", "appit")); got != gitServer.URL+"/git/my-app.git" {
		t.Fatalf("appit remote = %q", got)
	}

	out = alice.run(repo, "git", "push", "appit", "main")
	if !strings.Contains(out, "remote: appit: deployment dep_") {
		t.Fatalf("expected a queued deployment in push output:\n%s", out)
	}
	project, err := st.GetProjectBySlug(ctx, "my-app")
	if err != nil {
		t.Fatal(err)
	}
	head := strings.TrimSpace(alice.run(repo, "git", "rev-parse", "HEAD"))
	if deps, _ := st.ListDeploymentsByProject(ctx, project.ID); len(deps) != 1 || deps[0].CommitSHA != head {
		t.Fatalf("expected one deployment of %s, got %+v", head, deps)
	}

	// appit deploy works from the same repo with the same login.
	if out := alice.run(repo, "appit", "deploy"); !strings.Contains(out, "queued for my-app (main@") {
		t.Fatalf("unexpected deploy output:\n%s", out)
	}

	// Deployment status and logs are visible from the CLI.
	out = alice.run(repo, "appit", "deployments")
	if strings.Count(out, "QUEUED") != 2 || !strings.Contains(out, "push") || !strings.Contains(out, "manual") || !strings.Contains(out, "main@"+head[:7]) {
		t.Fatalf("unexpected deployments output:\n%s", out)
	}
	deps, _ := st.ListDeploymentsByProject(ctx, project.ID)
	out = alice.run(repo, "appit", "logs", deps[0].ID)
	if !strings.Contains(out, "Deployment "+deps[0].ID) || !strings.Contains(out, "QUEUED") || !strings.Contains(out, "no build output yet") {
		t.Fatalf("unexpected logs output:\n%s", out)
	}
	// Tokens can be created, listed and revoked from the CLI; a revoked
	// token stops working at once.
	// The notice goes to stderr (merged here); the token is the last line.
	created := strings.Split(strings.TrimSpace(alice.run(repo, "appit", "tokens", "create", "ci")), "\n")
	ciToken := created[len(created)-1]
	if !strings.HasPrefix(ciToken, "appit_") {
		t.Fatalf("tokens create printed %q", ciToken)
	}
	out = alice.run(repo, "appit", "tokens", "list")
	if !strings.Contains(out, "ci") || !strings.Contains(out, "(this machine)") {
		t.Fatalf("tokens list:\n%s", out)
	}
	var ciID string
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) > 1 && f[1] == "ci" {
			ciID = f[0]
		}
	}
	if out := alice.run(repo, "appit", "tokens", "revoke", ciID); !strings.Contains(out, "Revoked token "+ciID) {
		t.Fatalf("tokens revoke:\n%s", out)
	}
	if out, err := alice.try(repo, "appit", "login", "--token", ciToken); err == nil || !strings.Contains(out, "token rejected") {
		t.Fatalf("revoked token still accepted, err=%v:\n%s", err, out)
	}

	// With auto-deploy off, a push stores code without deploying.
	if out := alice.run(repo, "appit", "auto-deploy", "off"); !strings.Contains(out, "Auto-deploy is off for my-app") {
		t.Fatalf("auto-deploy off:\n%s", out)
	}
	if out := alice.run(repo, "appit", "auto-deploy"); !strings.Contains(out, "is off") {
		t.Fatalf("auto-deploy status:\n%s", out)
	}
	alice.run(repo, "git", "commit", "-q", "--allow-empty", "-m", "stored only")
	if out := alice.run(repo, "git", "push", "appit", "main"); !strings.Contains(out, "auto-deploy is off") {
		t.Fatalf("push with auto-deploy off:\n%s", out)
	}
	if deps, _ := st.ListDeploymentsByProject(ctx, project.ID); len(deps) != 2 {
		t.Fatalf("push with auto-deploy off queued a deployment: %d", len(deps))
	}
	if out := alice.run(repo, "appit", "auto-deploy", "on"); !strings.Contains(out, "Auto-deploy is on") {
		t.Fatalf("auto-deploy on:\n%s", out)
	}
	if out, err := alice.try(repo, "appit", "auto-deploy", "maybe"); err == nil || !strings.Contains(out, "expected on or off") {
		t.Fatalf("invalid auto-deploy value accepted:\n%s", out)
	}

	if out, err := alice.try(repo, "appit", "logs", "dep_missing"); err == nil || !strings.Contains(out, "not found") {
		t.Fatalf("logs for an unknown deployment should fail, err=%v:\n%s", err, out)
	}

	// Environment variables: set, list (secrets hidden), prompt for a secret, unset.
	out = alice.run(repo, "appit", "env", "set", "API_URL=https://api.example.com", "FEATURE_X=on")
	if !strings.Contains(out, "Set API_URL, FEATURE_X on my-app") || !strings.Contains(out, "next deploy") {
		t.Fatalf("unexpected env set output:\n%s", out)
	}
	alice.run(repo, "appit", "env", "set", "--secret", "STRIPE_KEY=sk_live_abc")
	cmd := exec.Command(bin, "env", "set", "--secret", "DB_PASSWORD")
	cmd.Dir, cmd.Env, cmd.Stdin = repo, alice.env, strings.NewReader("hunter2\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("env set from prompt: %v\n%s", err, out)
	}
	out = alice.run(repo, "appit", "env", "list")
	for _, want := range []string{"API_URL", "https://api.example.com", "STRIPE_KEY", "DB_PASSWORD", "(secret)"} {
		if !strings.Contains(out, want) {
			t.Errorf("env list missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "sk_live_abc") || strings.Contains(out, "hunter2") {
		t.Fatalf("env list leaked a secret:\n%s", out)
	}
	stored, _ := st.GetEnvVarsByProject(ctx, project.ID)
	values := map[string]string{}
	for _, v := range stored {
		values[v.Key] = v.Value
	}
	if values["DB_PASSWORD"] != "hunter2" || values["STRIPE_KEY"] != "sk_live_abc" {
		t.Fatalf("stored values = %v", values)
	}
	alice.run(repo, "appit", "env", "unset", "FEATURE_X")
	if out := alice.run(repo, "appit", "env", "list"); strings.Contains(out, "FEATURE_X") {
		t.Fatalf("FEATURE_X still listed:\n%s", out)
	}
	if out, err := alice.try(repo, "appit", "env", "set", "PORT=8080"); err == nil || !strings.Contains(out, "reserved") {
		t.Fatalf("PORT should be rejected, err=%v:\n%s", err, out)
	}

	// A second init must not replace the remote or create an orphan project.
	if out, err := alice.try(repo, "appit", "init", "--slug", "my-app-2"); err == nil || !strings.Contains(out, "already exists") {
		t.Fatalf("expected re-init to refuse, err=%v:\n%s", err, out)
	}
	if _, err := st.GetProjectBySlug(ctx, "my-app-2"); err == nil {
		t.Fatal("refused init still created a project")
	}

	// Bob cannot push to or clone Alice's project, or push to unregistered slugs.
	bob := newDeveloper(t, bin, cp.URL)
	bob.run("", "appit", "login", "--token", bobToken)
	bobRepo := bob.newRepo("bobs-app")
	bob.run(bobRepo, "appit", "init")
	bob.run(bobRepo, "git", "push", "appit", "main")

	for _, target := range []string{gitServer.URL + "/git/my-app.git", gitServer.URL + "/git/unregistered.git"} {
		bob.run(bobRepo, "git", "remote", "set-url", "appit", target)
		out, err := bob.try(bobRepo, "git", "push", "appit", "main")
		if err == nil || !strings.Contains(out, "not found") {
			t.Fatalf("push to %s should be refused as not found, err=%v:\n%s", target, err, out)
		}
	}
	if out, err := bob.try(bobRepo, "appit", "env", "list", "--project", "my-app"); err == nil || !strings.Contains(out, "not found") {
		t.Fatalf("bob must not see alice's variables, err=%v:\n%s", err, out)
	}
	if out, err := bob.try(bobRepo, "appit", "deployments", "--project", "my-app"); err == nil || !strings.Contains(out, "not found") {
		t.Fatalf("bob must not see alice's deployments, err=%v:\n%s", err, out)
	}
	if repos.Exists("unregistered") {
		t.Fatal("a refused push created a repository")
	}
	if deps, _ := st.ListDeploymentsByProject(ctx, project.ID); len(deps) != 2 {
		t.Fatalf("Alice's project should have exactly her 2 deployments, got %d", len(deps))
	}

	// Logged-out developers get a clear hint instead of a hang.
	carol := newDeveloper(t, bin, cp.URL)
	carolRepo := carol.newRepo("carol")
	carol.run(carolRepo, "git", "remote", "add", "appit", gitServer.URL+"/git/my-app.git")
	if err := configureHelperFor(carol, carolRepo, gitServer.URL); err != nil {
		t.Fatal(err)
	}
	out, err = carol.try(carolRepo, "git", "push", "appit", "main")
	if err == nil || !strings.Contains(out, "not logged in") {
		t.Fatalf("expected a login hint, err=%v:\n%s", err, out)
	}

	// Rollback restores the previous release and pauses auto-deploy.
	for i, id := range []string{"dep_rel1", "dep_rel2"} {
		done := time.Now().Add(time.Duration(i-2) * time.Hour)
		if err := st.CreateDeployment(ctx, &models.Deployment{ID: id, ProjectID: project.ID, CommitSHA: head, Branch: "main",
			Trigger: models.TriggerPush, Status: models.StatusReady, S3ArtifactKey: project.ID + "/" + id + ".zip",
			Entry: "server.js", CreatedAt: done.Add(-time.Minute), CompletedAt: &done}); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := alice.try(repo, "appit", "rollback"); err == nil || !strings.Contains(out, "rerun with --yes") {
		t.Fatalf("rollback without a terminal must ask for --yes, err=%v:\n%s", err, out)
	}
	out = alice.run(repo, "appit", "rollback", "--yes")
	if !strings.Contains(out, "queued for my-app: restoring dep_rel1 (main@"+head[:7]) || !strings.Contains(out, "Auto-deploy is now off") {
		t.Fatalf("unexpected rollback output:\n%s", out)
	}
	if p, _ := st.GetProjectByID(ctx, project.ID); !p.ManualDeploy {
		t.Fatal("rollback should pause auto-deploy")
	}
	if out, err := alice.try(repo, "appit", "rollback", "--yes", "dep_rel2"); err == nil || !strings.Contains(out, "already live") {
		t.Fatalf("rolling back to the live release should fail, err=%v:\n%s", err, out)
	}
	if out, err := bob.try(bobRepo, "appit", "rollback", "--yes", "--project", "my-app"); err == nil || !strings.Contains(out, "not found") {
		t.Fatalf("bob must not roll back alice's project, err=%v:\n%s", err, out)
	}

	// Pushing a branch deploys a private preview (D59).
	alice.run(repo, "git", "checkout", "-q", "-b", "feature/login")
	if out := alice.run(repo, "git", "push", "appit", "feature/login"); !strings.Contains(out, "preview dep_") || !strings.Contains(out, "my-app--feature-login") {
		t.Fatalf("branch push:\n%s", out)
	}
	if out := alice.run(repo, "appit", "preview", "list"); !strings.Contains(out, "feature/login") || !strings.Contains(out, "my-app--feature-login") || !strings.Contains(out, "deploying") {
		t.Fatalf("preview list:\n%s", out)
	}
	// This test server has no CloudFront routing, so there are no signed links;
	// the branch defaults to the checked-out one.
	if out, err := alice.try(repo, "appit", "preview", "url"); err == nil || !strings.Contains(out, "CloudFront routing") {
		t.Fatalf("preview url without routing, err=%v:\n%s", err, out)
	}
	if out := alice.run(repo, "appit", "verify-first", "on"); !strings.Contains(out, "every deploy waits at my-app--next") {
		t.Fatalf("verify-first on:\n%s", out)
	}
	if out := alice.run(repo, "appit", "deploy", "--no-traffic", "main"); !strings.Contains(out, "wait at my-app--next") || !strings.Contains(out, "production database") {
		t.Fatalf("no-traffic deploy:\n%s", out)
	}
	if out, err := alice.try(repo, "appit", "promote"); err == nil || !strings.Contains(out, "nothing is waiting") {
		t.Fatalf("promote before the release is ready, err=%v:\n%s", err, out)
	}
	if out := alice.run(repo, "appit", "deployments"); !strings.Contains(out, "TARGET") || !strings.Contains(out, "preview") || !strings.Contains(out, "next") {
		t.Fatalf("deployments with targets:\n%s", out)
	}
	if out := alice.run(repo, "appit", "preview", "rm", "feature/login"); !strings.Contains(out, "Removing the preview of feature/login") {
		t.Fatalf("preview rm:\n%s", out)
	}

	// Deleting the project needs confirmation and the owner (D62).
	if out, err := alice.try(repo, "appit", "projects", "delete", "my-app"); err == nil || !strings.Contains(out, "--confirm my-app") {
		t.Fatalf("unconfirmed delete, err=%v:\n%s", err, out)
	}
	if out, err := bob.try(bobRepo, "appit", "projects", "delete", "my-app", "--confirm", "my-app"); err == nil {
		t.Fatalf("bob deleted alice's project:\n%s", out)
	}
	if out := alice.run(repo, "appit", "projects", "delete", "my-app", "--confirm", "my-app", "--reason", "test over"); !strings.Contains(out, "Deleted my-app") {
		t.Fatalf("delete:\n%s", out)
	}
	if out, err := alice.try(repo, "appit", "deployments"); err == nil || !strings.Contains(out, "not found") {
		t.Fatalf("deleted project still answers, err=%v:\n%s", err, out)
	}
	// The git server caches authorizations for up to 30 seconds, so a push
	// right after deletion may still be stored, but it never deploys.
	before, _ := st.ListDeploymentsByProject(ctx, project.ID)
	alice.run(repo, "git", "commit", "-q", "--allow-empty", "-m", "after delete")
	if out, err := alice.try(repo, "git", "push", "appit", "HEAD:main"); err == nil && !strings.Contains(out, "is not registered") {
		t.Fatalf("push to a deleted project:\n%s", out)
	}
	if after, _ := st.ListDeploymentsByProject(ctx, project.ID); len(after) != len(before) {
		t.Fatal("a push to a deleted project queued a deployment")
	}
	if tomb, err := st.GetProjectByID(ctx, project.ID); err != nil || tomb.DeletedAt == nil || tomb.DeleteReason != "test over" {
		t.Fatalf("tombstone = %+v, %v", tomb, err)
	}
}

// configureHelperFor installs the appit credential helper the way init does,
// for a developer who has not logged in.
func configureHelperFor(d *developer, repo, gitURL string) error {
	key := "credential." + gitURL + ".helper"
	if _, err := d.try(repo, "git", "config", "--local", "--add", key, ""); err != nil {
		return err
	}
	_, err := d.try(repo, "git", "config", "--local", "--add", key, "!'"+d.bin+"' git-credential")
	return err
}
