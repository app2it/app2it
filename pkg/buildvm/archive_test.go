package buildvm

import (
	"archive/tar"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestArchiveRejectsMaliciousOutput(t *testing.T) {
	tests := []tar.Header{
		{Name: "../escape", Typeflag: tar.TypeReg},
		{Name: "/absolute", Typeflag: tar.TypeReg},
		{Name: "dir/link", Typeflag: tar.TypeSymlink, Linkname: "../../escape"},
		{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"},
		{Name: "device", Typeflag: tar.TypeChar},
		{Name: "huge", Typeflag: tar.TypeReg, Size: 1025},
	}
	for _, h := range tests {
		t.Run(h.Name, func(t *testing.T) {
			var in bytes.Buffer
			tw := tar.NewWriter(&in)
			if err := tw.WriteHeader(&h); err != nil {
				t.Fatal(err)
			}
			tw.Close()
			if err := ReadArchive(&in, t.TempDir(), 1024); err == nil {
				t.Fatal("accepted hostile archive")
			}
		})
	}
}
func TestArchiveRoundTripAndBounds(t *testing.T) {
	src := t.TempDir()
	os.Mkdir(filepath.Join(src, "bin"), 0755)
	os.WriteFile(filepath.Join(src, "bin", "run"), []byte("hello"), 0755)
	os.Symlink("bin/run", filepath.Join(src, "link"))
	var archive bytes.Buffer
	if err := WriteArchive(src, &archive, 1024); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	if err := ReadArchive(&archive, dst, 1024); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dst, "link"))
	if err != nil || string(b) != "hello" {
		t.Fatalf("roundtrip: %q %v", b, err)
	}
	if err := WriteArchive(src, io.Discard, 4); err == nil {
		t.Fatal("ignored output size limit")
	}
	os.Symlink("/etc/passwd", filepath.Join(src, "outside"))
	if err := WriteArchive(src, io.Discard, 1024); err == nil {
		t.Fatal("followed escaping output link")
	}
}
func TestArchiveRejectsSymlinkParentEscape(t *testing.T) {
	var archive bytes.Buffer
	tw := tar.NewWriter(&archive)
	tw.WriteHeader(&tar.Header{Name: "dir", Typeflag: tar.TypeSymlink, Linkname: ".."})
	tw.WriteHeader(&tar.Header{Name: "dir/escape", Typeflag: tar.TypeReg, Size: 1})
	tw.Write([]byte("x"))
	tw.Close()
	if err := ReadArchive(&archive, t.TempDir(), 1024); err == nil {
		t.Fatal("accepted parent escape")
	}
}
