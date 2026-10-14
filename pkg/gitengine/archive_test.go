package gitengine_test

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/appit-platform/appit/pkg/api"
	"github.com/appit-platform/appit/pkg/gitengine"
)

type tarEntry struct {
	mode     int64
	typeflag byte
	content  string
	link     string
}

func readTar(t *testing.T, r io.Reader) map[string]tarEntry {
	t.Helper()
	entries := map[string]tarEntry{}
	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return entries
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		entries[hdr.Name] = tarEntry{mode: hdr.Mode, typeflag: hdr.Typeflag, content: string(b), link: hdr.Linkname}
	}
}

func TestArchive(t *testing.T) {
	g := newGitCLI(t)
	mgr, base := startGitServer(t, gitengine.HandlerOptions{AutoCreate: true})

	work := g.initRepo()
	if err := os.MkdirAll(filepath.Join(work, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "bin", "start.sh"), []byte("#!/bin/sh\nnode index.js\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("index.js", filepath.Join(work, "server.js")); err != nil {
		t.Fatal(err)
	}
	g.run(work, "add", ".")
	g.run(work, "commit", "-qm", "Add files")
	sha := g.head(work, "HEAD")
	g.run(work, "push", base+"/git/demo.git", "main")

	var buf bytes.Buffer
	if err := mgr.WriteArchive("demo", sha, &buf); err != nil {
		t.Fatal(err)
	}
	first := buf.Bytes()
	entries := readTar(t, bytes.NewReader(first))

	if e := entries["index.js"]; e.typeflag != tar.TypeReg || e.mode != 0o644 || e.content != "console.log('hello')\n" {
		t.Errorf("index.js = %+v", e)
	}
	if e := entries["bin/start.sh"]; e.mode != 0o755 {
		t.Errorf("bin/start.sh mode = %o, want 755", e.mode)
	}
	if e := entries["server.js"]; e.typeflag != tar.TypeSymlink || e.link != "index.js" {
		t.Errorf("server.js = %+v, want symlink to index.js", e)
	}
	if len(entries) != 3 {
		t.Errorf("unexpected entries: %v", entries)
	}

	// Archives are deterministic.
	var again bytes.Buffer
	if err := mgr.WriteArchive("demo", sha, &again); err != nil || !bytes.Equal(first, again.Bytes()) {
		t.Errorf("archive of the same commit differs (err %v)", err)
	}

	// Over the internal API, with the token required.
	srv := httptest.NewServer(gitengine.NewInternalHandler(mgr, "tok"))
	t.Cleanup(srv.Close)
	client := &gitengine.Client{BaseURL: srv.URL, Token: "tok"}
	rc, err := client.Archive(context.Background(), "demo", sha)
	if err != nil {
		t.Fatal(err)
	}
	if got := readTar(t, rc); len(got) != 3 {
		t.Errorf("archive over HTTP has %d entries", len(got))
	}
	rc.Close()

	for _, tc := range []struct{ slug, sha string }{
		{"demo", "main"}, // branch names are not accepted
		{"demo", "1111111111111111111111111111111111111111"}, // unknown commit
		{"ghost", sha}, // unknown repo
	} {
		if _, err := client.Archive(context.Background(), tc.slug, tc.sha); !errors.Is(err, api.ErrCommitNotFound) {
			t.Errorf("Archive(%s, %s) err = %v, want ErrCommitNotFound", tc.slug, tc.sha, err)
		}
	}
	if _, err := (&gitengine.Client{BaseURL: srv.URL}).Archive(context.Background(), "demo", sha); err == nil {
		t.Error("archive without the internal token should fail")
	}
}
