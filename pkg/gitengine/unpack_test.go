package gitengine_test

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/app2it/app2it/pkg/gitengine"
)

func randomBytes(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

func (g *gitCLI) commitFiles(dir, msg string, files map[string][]byte) string {
	g.t.Helper()
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			g.t.Fatal(err)
		}
	}
	g.run(dir, "add", "-A")
	g.run(dir, "commit", "-q", "-m", msg)
	return g.head(dir, "HEAD")
}

// leftovers lists temporary files that a push should have removed.
func leftovers(t *testing.T, mgr *gitengine.Manager, slug string) []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(mgr.RepoPath(slug), func(path string, _ os.DirEntry, err error) error {
		if strings.HasPrefix(filepath.Base(path), "tmp_") {
			found = append(found, path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// Large files take another path than small ones, on their own and beside
// changes to files that the server already has.
func TestPushLargeFiles(t *testing.T) {
	g := newGitCLI(t)
	mgr, base := startGitServer(t, gitengine.HandlerOptions{AutoCreate: true})
	remote := base + "/git/big.git"
	work := g.initRepo()

	files := map[string][]byte{"a.bin": randomBytes(t, 9<<20), "app.js": bytes.Repeat([]byte("const value = 1;\n"), 2000)}
	g.commitFiles(work, "first", files)
	g.run(work, "push", remote, "main")
	packs, _ := filepath.Glob(filepath.Join(mgr.RepoPath("big"), "objects", "pack", "pack-*.pack"))
	if len(packs) != 1 {
		t.Errorf("a push with a large file made %d packs, want 1", len(packs))
	}

	files["a.bin"] = append(files["a.bin"], []byte("a little more")...)
	files["app.js"] = append(files["app.js"], []byte("const other = 2;\n")...)
	files["b.bin"] = randomBytes(t, 9<<20)
	want := g.commitFiles(work, "second", files)
	g.run(work, "push", remote, "main")
	if packs, _ = filepath.Glob(filepath.Join(mgr.RepoPath("big"), "objects", "pack", "pack-*.pack")); len(packs) != 2 {
		t.Errorf("two pushes with large files made %d packs, want 2", len(packs))
	}

	clone := filepath.Join(t.TempDir(), "clone")
	g.run(t.TempDir(), "clone", "-q", remote, clone)
	if got := g.head(clone, "HEAD"); got != want {
		t.Fatalf("clone HEAD = %s, want %s", got, want)
	}
	for name, data := range files {
		if got, err := os.ReadFile(filepath.Join(clone, name)); err != nil || !bytes.Equal(got, data) {
			t.Errorf("%s differs after a clone (err %v)", name, err)
		}
	}
	g.run(clone, "fsck", "--strict")
	var archive bytes.Buffer
	if err := mgr.WriteArchive("big", want, &archive); err != nil || !bytes.Contains(archive.Bytes(), files["b.bin"]) {
		t.Errorf("archive lacks the large file (err %v)", err)
	}
	if left := leftovers(t, mgr, "big"); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

// git sends complete packs because the server asks for them, but another client
// may not. Post thin packs directly, with a small and a large base.
func TestPushAcceptsThinPacks(t *testing.T) {
	for name, size := range map[string]int{"small": 20 << 10, "large": 9 << 20} {
		t.Run(name, func(t *testing.T) {
			g := newGitCLI(t)
			mgr, base := startGitServer(t, gitengine.HandlerOptions{AutoCreate: true})
			remote := base + "/git/thin.git"
			work := g.initRepo()
			data := randomBytes(t, size)
			first := g.commitFiles(work, "first", map[string][]byte{"a.bin": data})
			g.run(work, "push", remote, "main")
			data = append(data, []byte("a little more")...)
			second := g.commitFiles(work, "second", map[string][]byte{"a.bin": data})

			cmd := exec.Command("git", "pack-objects", "--thin", "--revs", "--stdout", "-q")
			cmd.Dir, cmd.Stdin = work, strings.NewReader(second+"\n^"+first+"\n")
			pack, err := cmd.Output()
			if err != nil {
				t.Fatal(err)
			}
			if len(pack) > size/2 {
				t.Fatalf("the pack isn't thin: %d bytes", len(pack))
			}
			line := first + " " + second + " refs/heads/main\x00 report-status"
			body := append(fmt.Appendf(nil, "%04x%s0000", len(line)+4, line), pack...)
			resp, err := http.Post(remote+"/git-receive-pack", "application/x-git-receive-pack-request", bytes.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if out, _ := io.ReadAll(resp.Body); !strings.Contains(string(out), "unpack ok") {
				t.Fatalf("push: %d %q", resp.StatusCode, out)
			}
			clone := filepath.Join(t.TempDir(), "clone")
			g.run(t.TempDir(), "clone", "-q", remote, clone)
			if got, err := os.ReadFile(filepath.Join(clone, "a.bin")); err != nil || !bytes.Equal(got, data) {
				t.Errorf("a.bin differs after a clone (err %v)", err)
			}
			if left := leftovers(t, mgr, "thin"); len(left) != 0 {
				t.Errorf("left behind: %v", left)
			}
		})
	}
}

func TestPushRefusesFilesOverTheLimit(t *testing.T) {
	g := newGitCLI(t)
	mgr, base := startGitServer(t, gitengine.HandlerOptions{AutoCreate: true})
	mgr.SetMaxFileBytes(1 << 20)
	remote := base + "/git/limit.git"
	work := g.initRepo()
	almost := randomBytes(t, 1<<20-100)
	first := g.commitFiles(work, "first", map[string][]byte{"a.bin": almost})
	g.run(work, "push", remote, "main")

	for name, files := range map[string]map[string][]byte{
		"small on the wire":  {"zeros": make([]byte, 3<<20)},
		"grown by a delta":   {"a.bin": append(bytes.Clone(almost), make([]byte, 200)...)},
		"large on the wire":  {"b.bin": randomBytes(t, 2<<20)},
		"beside small files": {"ok.txt": []byte("ok"), "c.bin": randomBytes(t, 1<<20+1)},
	} {
		t.Run(name, func(t *testing.T) {
			g.run(work, "reset", "-q", "--hard", first)
			g.commitFiles(work, name, files)
			out, err := g.tryRun(work, "push", remote, "main")
			if err == nil || !strings.Contains(out, "too large: the limit is 1 MB for each file") {
				t.Fatalf("push: err %v\n%s", err, out)
			}
			if got := strings.Fields(g.run(work, "ls-remote", remote, "refs/heads/main")); len(got) == 0 || got[0] != first {
				t.Errorf("main moved: %v", got)
			}
			if left := leftovers(t, mgr, "limit"); len(left) != 0 {
				t.Errorf("left behind: %v", left)
			}
		})
	}
	// The repository still accepts a push.
	g.run(work, "reset", "-q", "--hard", first)
	g.commitFiles(work, "small", map[string][]byte{"ok.txt": []byte("ok")})
	g.run(work, "push", remote, "main")
}
