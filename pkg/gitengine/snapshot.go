package gitengine

import (
	"archive/tar"
	"compress/gzip"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/go-git/go-git/v5"
)

// Restore limits bound what a (possibly tampered) backup can write to disk.
const (
	maxRestoreBytes   = 8 << 30
	maxRestoreEntries = 1 << 20
)

// ErrRepoExists is returned when restoring over an existing repository.
var ErrRepoExists = errors.New("repository already exists")

// Snapshot writes the bare repository for slug to w as a gzipped tar of its
// directories and regular files. It holds the repository's write lock, so
// the snapshot never contains a half-applied push; write to a local file
// and upload afterwards to keep the lock short.
func (m *Manager) Snapshot(slug string, w io.Writer) error {
	if !ValidSlug(slug) {
		return ErrInvalidSlug
	}
	unlock := m.lock(slug)
	defer unlock()
	if !m.Exists(slug) {
		return ErrRepoNotFound
	}
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	dir := m.RepoPath(slug)
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil || rel == "." {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		// Lock files belong to an interrupted writer; a restored repository
		// must not inherit them.
		if !info.Mode().IsDir() && (!info.Mode().IsRegular() || strings.HasSuffix(rel, ".lock")) {
			return nil
		}
		hdr, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		hdr.Name = filepath.ToSlash(rel)
		hdr.Uname, hdr.Gname, hdr.Uid, hdr.Gid = "", "", 0, 0
		if info.IsDir() {
			hdr.Name += "/"
			return tw.WriteHeader(hdr)
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.CopyN(tw, f, info.Size())
		return err
	})
	if err != nil {
		return fmt.Errorf("snapshot %q: %w", slug, err)
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

// Restore recreates the repository for slug from a Snapshot. It refuses to
// overwrite an existing repository. The snapshot is unpacked into a staging
// directory (through os.Root, so entries cannot escape it), checked to open
// as a Git repository, and then renamed into place.
func (m *Manager) Restore(slug string, r io.Reader) error {
	if !ValidSlug(slug) {
		return ErrInvalidSlug
	}
	unlock := m.lock(slug)
	defer unlock()
	if m.Exists(slug) {
		return ErrRepoExists
	}
	suffix := make([]byte, 6)
	_, _ = rand.Read(suffix)
	staging := filepath.Join(m.root, ".restore-"+slug+"-"+hex.EncodeToString(suffix))
	if err := os.Mkdir(staging, 0o755); err != nil {
		return fmt.Errorf("restore %q: %w", slug, err)
	}
	defer os.RemoveAll(staging)
	if err := unpackSnapshot(r, staging); err != nil {
		return fmt.Errorf("restore %q: %w", slug, err)
	}
	if _, err := git.PlainOpen(staging); err != nil {
		return fmt.Errorf("restore %q: snapshot is not a repository: %w", slug, err)
	}
	// A leftover directory without HEAD (an interrupted create) is replaced.
	if err := os.RemoveAll(m.RepoPath(slug)); err != nil {
		return fmt.Errorf("restore %q: %w", slug, err)
	}
	if err := os.Rename(staging, m.RepoPath(slug)); err != nil {
		return fmt.Errorf("restore %q: %w", slug, err)
	}
	return nil
}

func unpackSnapshot(r io.Reader, dir string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	defer gz.Close()
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	tr := tar.NewReader(gz)
	var total int64
	for entries := 0; ; entries++ {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if entries >= maxRestoreEntries {
			return errors.New("snapshot has too many entries")
		}
		name := path.Clean(strings.TrimSuffix(hdr.Name, "/"))
		if name == "." || !fs.ValidPath(name) {
			return fmt.Errorf("invalid snapshot entry %q", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(name, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			total += hdr.Size
			if total > maxRestoreBytes {
				return errors.New("snapshot exceeds the restore size limit")
			}
			if dir := path.Dir(name); dir != "." {
				if err := root.MkdirAll(dir, 0o755); err != nil {
					return err
				}
			}
			f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
			if err != nil {
				return err
			}
			_, err = io.CopyN(f, tr, hdr.Size)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		default:
			return fmt.Errorf("unsupported snapshot entry %q", hdr.Name)
		}
	}
}
