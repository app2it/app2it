package gitengine_test

import (
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/appit-platform/appit/pkg/gitengine"
	"github.com/appit-platform/appit/pkg/models"
)

// gitCLI runs the real git binary with an isolated, deterministic environment.
type gitCLI struct {
	t   *testing.T
	env []string
}

func newGitCLI(t *testing.T) *gitCLI {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git CLI not installed")
	}
	home := t.TempDir()
	return &gitCLI{t: t, env: append(os.Environ(),
		"HOME="+home,
		"XDG_CONFIG_HOME="+home,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+filepath.Join(home, "gitconfig"),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=Dev Eloper",
		"GIT_AUTHOR_EMAIL=dev@example.com",
		"GIT_COMMITTER_NAME=Dev Eloper",
		"GIT_COMMITTER_EMAIL=dev@example.com",
	)}
}

// tryRun runs git in dir and returns its combined output.
func (g *gitCLI) tryRun(dir string, args ...string) (string, error) {
	g.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = g.env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// run runs git in dir and fails the test on error.
func (g *gitCLI) run(dir string, args ...string) string {
	g.t.Helper()
	out, err := g.tryRun(dir, args...)
	if err != nil {
		g.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

// initRepo creates a working repository on main with one commit.
func (g *gitCLI) initRepo() string {
	g.t.Helper()
	dir := g.t.TempDir()
	g.run(dir, "init", "-q", "-b", "main")
	g.commit(dir, "index.js", "console.log('hello')\n", "Initial commit\n\nWith a body.")
	return dir
}

// commit writes a file and commits it, returning the new commit SHA.
func (g *gitCLI) commit(dir, name, content, message string) string {
	g.t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		g.t.Fatal(err)
	}
	g.run(dir, "add", name)
	g.run(dir, "commit", "-q", "-m", message)
	return g.head(dir, "HEAD")
}

func (g *gitCLI) head(dir, rev string) string {
	g.t.Helper()
	return strings.TrimSpace(g.run(dir, "rev-parse", rev))
}

// recordingHook captures push events and replies with a fixed message.
type recordingHook struct {
	mu     sync.Mutex
	events []models.PushEvent
	reply  string
	err    error
}

func (h *recordingHook) OnPush(_ context.Context, ev models.PushEvent) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, ev)
	return h.reply, h.err
}

func (h *recordingHook) Events() []models.PushEvent {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]models.PushEvent(nil), h.events...)
}

// startGitServer serves a fresh repository root over Smart HTTP.
func startGitServer(t *testing.T, opts gitengine.HandlerOptions) (*gitengine.Manager, string) {
	t.Helper()
	mgr, err := gitengine.NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(gitengine.NewHandler(mgr, opts))
	t.Cleanup(srv.Close)
	return mgr, srv.URL
}
