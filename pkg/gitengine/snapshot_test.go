package gitengine_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/appit-platform/appit/pkg/gitengine"
)

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	g := newGitCLI(t)
	var mu sync.Mutex
	var pushed []string
	mgr, base := startGitServer(t, gitengine.HandlerOptions{AutoCreate: true, AfterPush: func(slug string) {
		mu.Lock()
		pushed = append(pushed, slug)
		mu.Unlock()
	}})
	work := g.initRepo()
	g.run(work, "push", "-q", base+"/git/demo.git", "main")
	second := g.commit(work, "two.js", "2\n", "Second")
	g.run(work, "tag", "v1")
	g.run(work, "push", "-q", base+"/git/demo.git", "main", "v1")
	mu.Lock()
	if strings.Join(pushed, ",") != "demo,demo" {
		t.Errorf("AfterPush calls = %v", pushed)
	}
	mu.Unlock()

	var snap bytes.Buffer
	if err := mgr.Snapshot("demo", &snap); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Restore("demo", bytes.NewReader(snap.Bytes())); !errors.Is(err, gitengine.ErrRepoExists) {
		t.Errorf("restore over existing repo: %v", err)
	}

	restored, err := gitengine.NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := restored.Restore("demo", bytes.NewReader(snap.Bytes())); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(gitengine.NewHandler(restored, gitengine.HandlerOptions{}))
	t.Cleanup(srv.Close)
	clone := t.TempDir()
	g.run(clone, "clone", "-q", srv.URL+"/git/demo.git", ".")
	if got := g.head(clone, "HEAD"); got != second {
		t.Errorf("restored main = %s, want %s", got, second)
	}
	if got := g.head(clone, "v1"); got != second {
		t.Errorf("restored tag = %s, want %s", got, second)
	}
	g.run(clone, "fsck", "--strict")
	// The restored repository accepts further pushes.
	g.commit(work, "three.js", "3\n", "Third")
	g.run(work, "push", "-q", srv.URL+"/git/demo.git", "main")
}

func TestRestoreRejectsUnsafeSnapshots(t *testing.T) {
	build := func(entries ...*tar.Header) []byte {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		for _, h := range entries {
			_ = tw.WriteHeader(h)
			if h.Typeflag == tar.TypeReg {
				_, _ = tw.Write(make([]byte, h.Size))
			}
		}
		tw.Close()
		gz.Close()
		return buf.Bytes()
	}
	for name, snap := range map[string][]byte{
		"parent escape": build(&tar.Header{Name: "../evil", Typeflag: tar.TypeReg, Size: 1, Mode: 0o644}),
		"absolute":      build(&tar.Header{Name: "/etc/evil", Typeflag: tar.TypeReg, Size: 1, Mode: 0o644}),
		"symlink":       build(&tar.Header{Name: "HEAD", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}),
		"not a repo":    build(&tar.Header{Name: "README", Typeflag: tar.TypeReg, Size: 3, Mode: 0o644}),
		"not gzip":      []byte("plain"),
	} {
		mgr, err := gitengine.NewManager(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if err := mgr.Restore("demo", bytes.NewReader(snap)); err == nil {
			t.Errorf("%s: restored", name)
		}
		if mgr.Exists("demo") {
			t.Errorf("%s: left a repository behind", name)
		}
	}
}
