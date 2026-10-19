package gitengine_test

import (
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/appit-platform/appit/pkg/gitengine"
)

func TestPushCreatesRepoAndFiresHook(t *testing.T) {
	g := newGitCLI(t)
	hook := &recordingHook{reply: "deployment dep_123 queued"}
	mgr, base := startGitServer(t, gitengine.HandlerOptions{Hook: hook, AutoCreate: true})

	work := g.initRepo()
	out := g.run(work, "push", base+"/git/demo.git", "main")

	if !mgr.Exists("demo") {
		t.Fatal("expected bare repository to be created on first push")
	}
	if !strings.Contains(out, "remote: appit: deployment dep_123 queued") {
		t.Errorf("push output missing hook message:\n%s", out)
	}

	events := hook.Events()
	if len(events) != 1 {
		t.Fatalf("expected 1 push event, got %d: %+v", len(events), events)
	}
	ev := events[0]
	if ev.ProjectSlug != "demo" || ev.Branch != "main" || ev.CommitSHA != g.head(work, "HEAD") {
		t.Errorf("unexpected event %+v", ev)
	}
	if ev.PushedBy != "dev@example.com" {
		t.Errorf("PushedBy = %q, want commit author email", ev.PushedBy)
	}
	if ev.Message != "Initial commit" {
		t.Errorf("Message = %q, want first line of commit message", ev.Message)
	}

	repo, err := mgr.Open("demo")
	if err != nil {
		t.Fatal(err)
	}
	ref, err := repo.Reference("refs/heads/main", true)
	if err != nil || ref.Hash().String() != ev.CommitSHA {
		t.Fatalf("server main = %v (err %v), want %s", ref, err, ev.CommitSHA)
	}
}

func TestCloneAndFetch(t *testing.T) {
	g := newGitCLI(t)
	_, base := startGitServer(t, gitengine.HandlerOptions{AutoCreate: true})
	remote := base + "/git/demo.git"

	work := g.initRepo()
	g.run(work, "push", remote, "main")

	clone := filepath.Join(t.TempDir(), "clone")
	g.run(t.TempDir(), "clone", "-q", remote, clone)
	if got, want := g.head(clone, "HEAD"), g.head(work, "HEAD"); got != want {
		t.Fatalf("clone HEAD = %s, want %s", got, want)
	}
	if b, err := os.ReadFile(filepath.Join(clone, "index.js")); err != nil || string(b) != "console.log('hello')\n" {
		t.Fatalf("cloned file = %q, %v", b, err)
	}

	// Give the clone many local commits the server has never seen, so fetch
	// negotiation spans several rounds of unknown "have" lines.
	for i := range 40 {
		g.commit(clone, "local.txt", fmt.Sprintf("local %d\n", i), fmt.Sprintf("local %d", i))
	}
	newSHA := g.commit(work, "index.js", "console.log('v2')\n", "Second commit")
	g.run(work, "push", remote, "main")

	g.run(clone, "fetch", "-q", "origin")
	if got := g.head(clone, "origin/main"); got != newSHA {
		t.Fatalf("fetched origin/main = %s, want %s", got, newSHA)
	}
}

// Normal incremental pushes use deltas against objects from an earlier
// push. Filesystem's packfile writer cannot index these thin packs by itself.
func TestPushThinPackResolvesExistingBase(t *testing.T) {
	g := newGitCLI(t)
	hook := &recordingHook{}
	_, base := startGitServer(t, gitengine.HandlerOptions{Hook: hook, AutoCreate: true})
	remote := base + "/git/thin-pack.git"
	work := g.initRepo()
	var source strings.Builder
	for i := range 1000 {
		fmt.Fprintf(&source, "const value%d = %d;\n", i, i)
	}
	original := source.String()
	g.commit(work, "server.js", original, "Large source file")
	g.run(work, "push", remote, "main")
	changed := strings.Replace(original, "const value500 = 500;", "const value500 = 501;", 1)
	want := g.commit(work, "server.js", changed, "Small source change")
	g.run(work, "push", remote, "main")
	clone := filepath.Join(t.TempDir(), "clone")
	g.run(t.TempDir(), "clone", "-q", remote, clone)
	if got := g.head(clone, "HEAD"); got != want {
		t.Fatalf("clone HEAD = %s, want %s", got, want)
	}
	if body, err := os.ReadFile(filepath.Join(clone, "server.js")); err != nil || string(body) != changed {
		t.Fatalf("cloned changed file differs: %v", err)
	}
	if body := g.run(clone, "show", "HEAD~1:server.js"); body != original {
		t.Fatal("earlier delta base was lost")
	}
	if events := hook.Events(); len(events) != 2 || events[1].CommitSHA != want {
		t.Fatalf("push events = %+v", events)
	}
}

func TestCloneEmptyRepository(t *testing.T) {
	g := newGitCLI(t)
	mgr, base := startGitServer(t, gitengine.HandlerOptions{})
	if _, err := mgr.EnsureRepo("empty"); err != nil {
		t.Fatal(err)
	}

	out := g.run(t.TempDir(), "clone", base+"/git/empty.git", "clone")
	if !strings.Contains(out, "empty repository") {
		t.Errorf("expected empty repository warning, got:\n%s", out)
	}
}

func TestFastForwardAndForcePush(t *testing.T) {
	g := newGitCLI(t)
	hook := &recordingHook{}
	_, base := startGitServer(t, gitengine.HandlerOptions{Hook: hook, AutoCreate: true})
	remote := base + "/git/demo.git"

	work := g.initRepo()
	g.run(work, "push", remote, "main")
	second := g.commit(work, "a.txt", "a\n", "Fast forward")
	g.run(work, "push", remote, "main")

	// Rewrite history: a normal push is refused, a force push is accepted.
	g.run(work, "reset", "-q", "--hard", "HEAD~1")
	rewritten := g.commit(work, "b.txt", "b\n", "Rewritten")
	if out, err := g.tryRun(work, "push", remote, "main"); err == nil {
		t.Fatalf("expected non-fast-forward push to fail:\n%s", out)
	}
	g.run(work, "push", "--force", remote, "main")

	events := hook.Events()
	if len(events) != 3 {
		t.Fatalf("expected 3 push events, got %d: %+v", len(events), events)
	}
	if events[1].CommitSHA != second || events[2].CommitSHA != rewritten {
		t.Errorf("unexpected event SHAs: %+v", events)
	}
}

func TestBranchesTagsAndDeletes(t *testing.T) {
	g := newGitCLI(t)
	hook := &recordingHook{}
	_, base := startGitServer(t, gitengine.HandlerOptions{Hook: hook, AutoCreate: true})
	remote := base + "/git/demo.git"

	work := g.initRepo()
	g.run(work, "push", remote, "main")

	// Feature branches still notify; the control plane decides what deploys.
	g.run(work, "push", remote, "main:refs/heads/feature")
	g.run(work, "push", remote, ":refs/heads/feature")
	g.run(work, "tag", "v1.0.0")
	g.run(work, "push", remote, "v1.0.0")

	// Deleting a branch notifies too (its preview is removed); tags never do.
	events := hook.Events()
	if len(events) != 3 || events[1].Branch != "feature" || events[1].Deleted || events[2].Branch != "feature" || !events[2].Deleted || events[2].CommitSHA != "" {
		t.Fatalf("expected events for main, feature and its deletion, got %+v", events)
	}

	out, err := g.tryRun(work, "push", remote, ":refs/heads/main")
	if err == nil || !strings.Contains(out, "refusing to delete the current branch") {
		t.Fatalf("expected deleting main to be refused, err=%v:\n%s", err, out)
	}
}

func TestHookErrorDoesNotRejectPush(t *testing.T) {
	g := newGitCLI(t)
	hook := &recordingHook{err: errors.New("control plane unavailable")}
	mgr, base := startGitServer(t, gitengine.HandlerOptions{Hook: hook, AutoCreate: true})

	work := g.initRepo()
	out := g.run(work, "push", base+"/git/demo.git", "main")
	if !strings.Contains(out, "could not start deployment for main: control plane unavailable") {
		t.Errorf("expected hook error in push output:\n%s", out)
	}
	repo, err := mgr.Open("demo")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Reference("refs/heads/main", true); err != nil {
		t.Fatalf("push should have been stored: %v", err)
	}
}

func TestPushWithoutAutoCreateRequiresRepo(t *testing.T) {
	g := newGitCLI(t)
	_, base := startGitServer(t, gitengine.HandlerOptions{})

	work := g.initRepo()
	if out, err := g.tryRun(work, "push", base+"/git/missing.git", "main"); err == nil {
		t.Fatalf("expected push to unknown repository to fail:\n%s", out)
	}
}

func TestInfoRefsErrors(t *testing.T) {
	mgr, base := startGitServer(t, gitengine.HandlerOptions{AutoCreate: true})
	if _, err := mgr.EnsureRepo("demo"); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		path string
		want int
	}{
		{"missing repo", "/git/missing.git/info/refs?service=git-upload-pack", http.StatusNotFound},
		{"invalid slug", "/git/Bad_Name.git/info/refs?service=git-receive-pack", http.StatusNotFound},
		{"path traversal", "/git/..%2Fetc.git/info/refs?service=git-receive-pack", http.StatusNotFound},
		{"dumb protocol", "/git/demo.git/info/refs", http.StatusForbidden},
		{"upload-pack ok", "/git/demo.git/info/refs?service=git-upload-pack", http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := http.Get(base + tt.path)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != tt.want {
				t.Errorf("status = %d, want %d", resp.StatusCode, tt.want)
			}
		})
	}
	if mgr.Exists("Bad_Name") {
		t.Error("invalid slug must not create a repository")
	}
}

// A push larger than git's http.postBuffer (1 MiB) is sent chunked after a
// 4-byte probe request holding only a flush packet; the probe must succeed.
func TestLargePushUsesProbe(t *testing.T) {
	g := newGitCLI(t)
	hook := &recordingHook{}
	_, base := startGitServer(t, gitengine.HandlerOptions{Hook: hook, AutoCreate: true})
	work := g.initRepo()
	big := make([]byte, 3<<20)
	if _, err := rand.Read(big); err != nil { // incompressible, so the pack stays large
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "big.bin"), big, 0o644); err != nil {
		t.Fatal(err)
	}
	g.run(work, "add", "big.bin")
	g.run(work, "commit", "-q", "-m", "big")
	if out, err := g.tryRun(work, "push", base+"/git/demo.git", "main"); err != nil {
		t.Fatalf("large push failed: %v\n%s", err, out)
	}
	if events := hook.Events(); len(events) != 1 || events[0].Branch != "main" {
		t.Fatalf("events = %+v", events)
	}
}
