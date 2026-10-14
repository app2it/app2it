package gitengine_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/gitengine"
	"github.com/appit-platform/appit/pkg/models"
)

// fakeAuthorizer grants "good-token" access to repositories in allowed.
type fakeAuthorizer struct {
	mu      sync.Mutex
	allowed map[string]bool
	calls   int
}

func (f *fakeAuthorizer) Authorize(_ context.Context, token, slug, action string) (*gitengine.Identity, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if token != "good-token" {
		return nil, gitengine.ErrUnauthenticated
	}
	if !f.allowed[slug] {
		return nil, gitengine.ErrNoAccess
	}
	return &gitengine.Identity{UserID: "usr_1", Email: "pusher@example.com"}, nil
}

func (f *fakeAuthorizer) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func TestGitRequiresCredentials(t *testing.T) {
	g := newGitCLI(t)
	hook := &recordingHook{}
	authz := &fakeAuthorizer{allowed: map[string]bool{"demo": true}}
	mgr, base := startGitServer(t, gitengine.HandlerOptions{Hook: hook, Authorizer: authz, AutoCreate: true})
	work := g.initRepo()
	withCreds := func(token, slug string) string {
		return strings.Replace(base, "http://", "http://appit:"+token+"@", 1) + "/git/" + slug + ".git"
	}

	// No credentials: git gets a 401 challenge and, with prompting disabled, fails.
	out, err := g.tryRun(work, "push", base+"/git/demo.git", "main")
	if err == nil || !strings.Contains(out, "Authentication failed") && !strings.Contains(out, "could not read Username") {
		t.Fatalf("expected authentication failure, err=%v:\n%s", err, out)
	}
	if out, err := g.tryRun(work, "push", withCreds("bad-token", "demo"), "main"); err == nil {
		t.Fatalf("bad token push succeeded:\n%s", out)
	}
	if mgr.Exists("demo") {
		t.Fatal("rejected pushes must not create the repository")
	}

	// A project the user cannot access, or that doesn't exist, is not found.
	out, err = g.tryRun(work, "push", withCreds("good-token", "ghost"), "main")
	if err == nil || !strings.Contains(out, "not found") {
		t.Fatalf("expected not found, err=%v:\n%s", err, out)
	}
	if mgr.Exists("ghost") {
		t.Fatal("unauthorized slug must not create a repository")
	}

	// Valid credentials push, record the authenticated pusher, and can clone.
	g.run(work, "push", withCreds("good-token", "demo"), "main")
	if ev := hook.Events(); len(ev) != 1 || ev[0].PushedBy != "pusher@example.com" {
		t.Fatalf("expected authenticated pusher, got %+v", ev)
	}
	cloneRoot := t.TempDir()
	g.run(cloneRoot, "clone", "-q", withCreds("good-token", "demo"), "clone")
	g.run(cloneRoot+"/clone", "fetch", "-q", "origin")
	if out, err := g.tryRun(cloneRoot+"/clone", "fetch", "-q", base+"/git/demo.git"); err == nil {
		t.Fatalf("anonymous fetch succeeded:\n%s", out)
	}
	if out, err := g.tryRun(t.TempDir(), "clone", "-q", base+"/git/demo.git", "anon"); err == nil {
		t.Fatalf("anonymous clone succeeded:\n%s", out)
	}
}

func TestCachingAuthorizer(t *testing.T) {
	next := &fakeAuthorizer{allowed: map[string]bool{"demo": true}}
	c := &gitengine.CachingAuthorizer{Next: next, TTL: 50 * time.Millisecond}
	ctx := context.Background()

	for range 3 {
		id, err := c.Authorize(ctx, "good-token", "demo", models.GitWrite)
		if err != nil || id.Email != "pusher@example.com" {
			t.Fatalf("authorize: %+v, %v", id, err)
		}
	}
	if next.Calls() != 1 {
		t.Fatalf("successful results should be cached, got %d calls", next.Calls())
	}

	// Different action or slug is a different cache entry.
	_, _ = c.Authorize(ctx, "good-token", "demo", models.GitRead)
	if next.Calls() != 2 {
		t.Fatalf("action must be part of the cache key, got %d calls", next.Calls())
	}

	// Failures are never cached.
	for range 2 {
		if _, err := c.Authorize(ctx, "bad-token", "demo", models.GitRead); !errors.Is(err, gitengine.ErrUnauthenticated) {
			t.Fatalf("err = %v", err)
		}
	}
	if next.Calls() != 4 {
		t.Fatalf("failures must not be cached, got %d calls", next.Calls())
	}

	// Entries expire.
	time.Sleep(60 * time.Millisecond)
	_, _ = c.Authorize(ctx, "good-token", "demo", models.GitWrite)
	if next.Calls() != 5 {
		t.Fatalf("expired entry should be refreshed, got %d calls", next.Calls())
	}
}
