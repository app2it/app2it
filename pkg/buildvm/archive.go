package buildvm

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const MaxFiles = 200000

// WriteArchive walks without following links and opens files through os.Root.
// A build can change the workspace while it is being read; no open may escape it.
func WriteArchive(dir string, out io.Writer, limit int64) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	tw := tar.NewWriter(out)
	var total int64
	count := 0
	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if name == "." {
			return nil
		}
		count++
		if count > MaxFiles {
			return errors.New("workspace has too many files")
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		var target string
		if info.Mode()&os.ModeSymlink != 0 {
			target, err = root.Readlink(name)
			if err != nil {
				return err
			}
			if !safeLink(name, target) {
				return fmt.Errorf("unsafe workspace link %q", name)
			}
		}
		if !info.Mode().IsRegular() && !info.IsDir() && target == "" {
			return fmt.Errorf("unsupported workspace file %q", name)
		}
		h, err := tar.FileInfoHeader(info, target)
		if err != nil {
			return err
		}
		h.Name = name
		if h.Size > limit-total {
			return errors.New("workspace exceeds transfer limit")
		}
		total += h.Size
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		f, err := root.Open(name)
		if err != nil {
			return err
		}
		_, copyErr := io.CopyN(tw, f, h.Size)
		closeErr := f.Close()
		return errors.Join(copyErr, closeErr)
	})
	if err != nil {
		return err
	}
	return tw.Close()
}

// ReadArchive bounds files and expanded content and rejects links outside the
// workspace. Callers extract into a fresh staging directory, never over source.
func ReadArchive(in io.Reader, dir string, limit int64) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	// Headers can be large even with zero-sized files. Bound wire bytes as well.
	lr := &io.LimitedReader{R: in, N: limit + int64(MaxFiles)*2048 + 1}
	tr := tar.NewReader(lr)
	var total int64
	for count := 0; ; count++ {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			if lr.N <= 0 {
				return errors.New("archive exceeds wire limit")
			}
			return nil
		}
		if err != nil {
			return err
		}
		if count >= MaxFiles {
			return errors.New("archive has too many files")
		}
		name := path.Clean(h.Name)
		if name == "." || name == ".." || path.IsAbs(name) || strings.HasPrefix(name, "../") || strings.ContainsRune(name, '\\') {
			return errors.New("unsafe archive path")
		}
		if h.Size < 0 || h.Size > limit-total {
			return errors.New("archive exceeds expanded limit")
		}
		total += h.Size
		if err := root.MkdirAll(path.Dir(name), 0755); err != nil {
			return err
		}
		switch h.Typeflag {
		case tar.TypeDir:
			err = root.MkdirAll(name, 0755)
		case tar.TypeReg:
			var f *os.File
			f, err = root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, fs.FileMode(h.Mode)&0777)
			if err == nil {
				_, err = io.CopyN(f, tr, h.Size)
				err = errors.Join(err, f.Close())
			}
		case tar.TypeSymlink:
			if !safeLink(name, h.Linkname) {
				return errors.New("unsafe archive link")
			}
			err = root.Symlink(h.Linkname, name)
		default:
			return errors.New("unsupported archive file type")
		}
		if err != nil {
			return fmt.Errorf("extract workspace %s: %w", name, err)
		}
	}
}

func safeLink(name, target string) bool {
	if target == "" || path.IsAbs(target) || strings.ContainsRune(target, '\\') {
		return false
	}
	p := path.Clean(path.Join(path.Dir(name), target))
	return p != ".." && !strings.HasPrefix(p, "../") && !filepath.IsAbs(target)
}
