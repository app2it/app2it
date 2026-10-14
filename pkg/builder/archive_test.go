package builder

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeTar(t *testing.T, entries ...*tar.Header) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, h := range entries {
		body := ""
		if h.Typeflag == tar.TypeReg {
			body = "content of " + h.Name
			h.Size = int64(len(body))
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if body != "" {
			if _, err := io.WriteString(tw, body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf
}

func TestExtractTar(t *testing.T) {
	dir := t.TempDir()
	src := makeTar(t,
		&tar.Header{Name: "index.js", Typeflag: tar.TypeReg, Mode: 0o644},
		&tar.Header{Name: "bin/start", Typeflag: tar.TypeReg, Mode: 0o755},
		&tar.Header{Name: "server.js", Typeflag: tar.TypeSymlink, Linkname: "index.js"},
	)
	if err := ExtractTar(src, dir); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "server.js")); err != nil || string(b) != "content of index.js" {
		t.Fatalf("symlinked file: %q, %v", b, err)
	}
	info, err := os.Stat(filepath.Join(dir, "bin/start"))
	if err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("executable bit lost: %v, %v", info.Mode(), err)
	}
}

func TestExtractTarRejectsEscapes(t *testing.T) {
	outside := t.TempDir()
	tests := map[string][]*tar.Header{
		"dot-dot":  {{Name: "../evil", Typeflag: tar.TypeReg, Mode: 0o644}},
		"absolute": {{Name: filepath.Join(outside, "evil"), Typeflag: tar.TypeReg, Mode: 0o644}},
		"through symlink": {
			{Name: "link", Typeflag: tar.TypeSymlink, Linkname: outside},
			{Name: "link/evil", Typeflag: tar.TypeReg, Mode: 0o644},
		},
	}
	for name, entries := range tests {
		t.Run(name, func(t *testing.T) {
			if err := ExtractTar(makeTar(t, entries...), t.TempDir()); err == nil {
				t.Fatal("expected extraction to be refused")
			}
			if _, err := os.Stat(filepath.Join(outside, "evil")); err == nil {
				t.Fatal("file was written outside the build directory")
			}
		})
	}
}

func TestWriteZip(t *testing.T) {
	dir := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(dir, "node_modules", ".bin"), 0o755))
	must(os.MkdirAll(filepath.Join(dir, "node_modules", "tool"), 0o755))
	must(os.WriteFile(filepath.Join(dir, "index.js"), []byte("console.log(1)"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "node_modules", "tool", "cli.js"), []byte("#!/usr/bin/env node"), 0o755))
	must(os.Symlink("../tool/cli.js", filepath.Join(dir, "node_modules", ".bin", "tool")))

	var buf bytes.Buffer
	must(WriteZip(dir, &buf))
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	must(err)

	files := map[string]*zip.File{}
	for _, f := range zr.File {
		files[f.Name] = f
	}
	if len(files) != 3 {
		t.Fatalf("unexpected zip entries: %v", files)
	}
	if f := files["node_modules/tool/cli.js"]; f == nil || f.Mode().Perm()&0o100 == 0 {
		t.Fatalf("executable bit lost: %v", f)
	}
	link := files["node_modules/.bin/tool"]
	if link == nil || link.Mode()&fs.ModeSymlink == 0 {
		t.Fatalf("symlink not stored as symlink: %v", link)
	}
	rc, _ := link.Open()
	target, _ := io.ReadAll(rc)
	rc.Close()
	if string(target) != "../tool/cli.js" {
		t.Fatalf("symlink target = %q", target)
	}
	rc, _ = files["index.js"].Open()
	body, _ := io.ReadAll(rc)
	rc.Close()
	if !strings.Contains(string(body), "console.log") {
		t.Fatalf("index.js = %q", body)
	}
}
