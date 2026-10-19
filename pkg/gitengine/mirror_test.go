package gitengine_test

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-git/go-git/v5/plumbing"

	"github.com/appit-platform/appit/pkg/gitengine"
	"github.com/appit-platform/appit/pkg/models"
)

func TestMirrorFromAnotherServer(t *testing.T) {
	ctx := context.Background()
	g := newGitCLI(t)
	// "GitHub": a plain smart-HTTP server holding acme/shop.
	_, upstream := startGitServer(t, gitengine.HandlerOptions{AutoCreate: true})
	work := g.initRepo()
	g.run(work, "push", upstream+"/git/shop.git", "main", "main:refs/heads/feature/x")
	sha := g.head(work, "HEAD")

	mgr, err := gitengine.NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(gitengine.NewInternalHandler(mgr, "tok"))
	t.Cleanup(srv.Close)
	client := &gitengine.Client{BaseURL: srv.URL, Token: "tok"}
	src := upstream + "/git/shop.git"

	for _, branch := range []string{"main", "feature/x"} {
		if err := client.Mirror(ctx, "demo", models.MirrorRequest{URL: src, Branch: branch, SHA: sha}); err != nil {
			t.Fatalf("mirror %s: %v", branch, err)
		}
	}
	if c, err := mgr.ResolveCommit("demo", "feature/x"); err != nil || c.SHA != sha {
		t.Fatalf("mirrored feature/x = %+v, %v", c, err)
	}

	// A newer commit on GitHub replaces the branch (force), and must arrive.
	next := g.commit(work, "b.txt", "b", "second")
	g.run(work, "push", "-f", src, "main:refs/heads/feature/x")
	if err := client.Mirror(ctx, "demo", models.MirrorRequest{URL: src, Branch: "feature/x", SHA: next}); err != nil {
		t.Fatal(err)
	}
	if c, _ := mgr.ResolveCommit("demo", "feature/x"); c.SHA != next {
		t.Fatalf("feature/x = %s, want %s", c.SHA, next)
	}
	// A commit that is not on the branch fails clearly.
	missing := strings.Repeat("e", 40)
	if err := client.Mirror(ctx, "demo", models.MirrorRequest{URL: src, Branch: "feature/x", SHA: missing}); err == nil || !strings.Contains(err.Error(), "did not arrive") {
		t.Fatalf("missing commit: %v", err)
	}

	// Deleting removes the branch; the default branch is kept.
	for _, branch := range []string{"feature/x", "main"} {
		if err := client.Mirror(ctx, "demo", models.MirrorRequest{URL: src, Branch: branch, Deleted: true}); err != nil {
			t.Fatal(err)
		}
	}
	repo, _ := mgr.Open("demo")
	if _, err := repo.Reference(plumbing.NewBranchReferenceName("feature/x"), false); err == nil {
		t.Fatal("feature/x survived deletion")
	}
	if _, err := repo.Reference(plumbing.NewBranchReferenceName("main"), false); err != nil {
		t.Fatal("the default branch was deleted")
	}

	for _, bad := range []models.MirrorRequest{
		{URL: "http://github.com/acme/shop.git", Branch: "main", SHA: sha},          // plain HTTP off loopback
		{URL: "https://user:pw@github.com/acme/shop.git", Branch: "main", SHA: sha}, // credentials in URL
		{URL: src, Branch: "main", SHA: "abc"},
		{URL: src, Branch: "../x", SHA: sha},
		{URL: "file:///etc", Branch: "main", SHA: sha},
	} {
		if err := client.Mirror(ctx, "demo", bad); err == nil || !strings.Contains(err.Error(), "invalid mirror request") {
			t.Errorf("accepted %+v: %v", bad, err)
		}
	}
	if err := (&gitengine.Client{BaseURL: srv.URL}).Mirror(ctx, "demo", models.MirrorRequest{URL: src, Branch: "main", SHA: sha}); err == nil {
		t.Fatal("mirror without the internal token succeeded")
	}
}

func TestTreeHashTracksDirectoryChanges(t *testing.T) {
	ctx := context.Background()
	g := newGitCLI(t)
	mgr, base := startGitServer(t, gitengine.HandlerOptions{AutoCreate: true})
	work := g.initRepo()
	for _, d := range []string{"apps/web", "apps/api"} {
		if err := os.MkdirAll(filepath.Join(work, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	first := g.commit(work, "apps/web/index.js", "v1", "web v1")
	g.run(work, "push", base+"/git/demo.git", "main")
	second := g.commit(work, "apps/api/index.js", "api", "api only")
	third := g.commit(work, "apps/web/index.js", "v2", "web v2")
	g.run(work, "push", base+"/git/demo.git", "main")

	srv := httptest.NewServer(gitengine.NewInternalHandler(mgr, "tok"))
	t.Cleanup(srv.Close)
	client := &gitengine.Client{BaseURL: srv.URL, Token: "tok"}
	hash := func(sha, dir string) string {
		t.Helper()
		h, err := client.TreeHash(ctx, "demo", sha, dir)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	if a, b := hash(first, "apps/web"), hash(second, "apps/web"); a == "" || a != b {
		t.Fatalf("apps/web changed when only apps/api did: %s %s", a, b)
	}
	if hash(second, "apps/web") == hash(third, "apps/web") {
		t.Fatal("apps/web change not detected")
	}
	if hash(first, "apps/api") != "" {
		t.Fatal("a missing directory must hash to empty")
	}
	if hash(first, "") == hash(second, "") {
		t.Fatal("whole-tree hashes must differ")
	}
	if _, err := client.TreeHash(ctx, "demo", strings.Repeat("e", 40), "apps/web"); err == nil {
		t.Fatal("unknown commit accepted")
	}
}
