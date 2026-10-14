package gitengine

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/appit-platform/appit/pkg/api"
)

// WriteArchive writes the files of commit sha in slug's repository to w as an
// uncompressed tar: regular files keep their executable bit, symlinks are
// kept as symlinks, and submodules are skipped. Entry times are the commit
// time, so the archive for a commit is always identical.
func (m *Manager) WriteArchive(slug, sha string, w io.Writer) error {
	if !fullSHA.MatchString(sha) {
		return ErrCommitNotFound
	}
	repo, err := m.Open(slug)
	if errors.Is(err, ErrRepoNotFound) {
		return ErrCommitNotFound
	}
	if err != nil {
		return err
	}
	commit, err := repo.CommitObject(plumbing.NewHash(sha))
	if errors.Is(err, plumbing.ErrObjectNotFound) {
		return ErrCommitNotFound
	}
	if err != nil {
		return fmt.Errorf("read commit %s: %w", sha, err)
	}
	tree, err := commit.Tree()
	if err != nil {
		return fmt.Errorf("read tree of %s: %w", sha, err)
	}

	tw := tar.NewWriter(w)
	mtime := commit.Committer.When
	err = tree.Files().ForEach(func(f *object.File) error {
		return writeTarEntry(tw, f, mtime)
	})
	if err != nil {
		return fmt.Errorf("archive %s: %w", sha, err)
	}
	return tw.Close()
}

func writeTarEntry(tw *tar.Writer, f *object.File, mtime time.Time) error {
	hdr := &tar.Header{Name: f.Name, ModTime: mtime, Format: tar.FormatPAX}
	switch f.Mode {
	case filemode.Symlink:
		target, err := f.Contents()
		if err != nil {
			return err
		}
		hdr.Typeflag, hdr.Linkname, hdr.Mode = tar.TypeSymlink, target, 0o777
		return tw.WriteHeader(hdr)
	case filemode.Executable:
		hdr.Mode = 0o755
	case filemode.Regular, filemode.Deprecated:
		hdr.Mode = 0o644
	default:
		return nil // submodules and anything else that isn't file content
	}
	hdr.Typeflag, hdr.Size = tar.TypeReg, f.Size
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	r, err := f.Reader()
	if err != nil {
		return err
	}
	defer r.Close()
	_, err = io.Copy(tw, r)
	return err
}

func (h *internalHandler) archive(w http.ResponseWriter, r *http.Request) {
	slug, sha := r.PathValue("slug"), r.PathValue("sha")
	if !fullSHA.MatchString(sha) {
		http.Error(w, "archive requires a full commit SHA", http.StatusNotFound)
		return
	}
	// Check the commit exists before committing to a 200 response.
	if _, err := h.mgr.ResolveCommit(slug, sha); err != nil {
		if errors.Is(err, ErrCommitNotFound) {
			http.Error(w, "commit not found", http.StatusNotFound)
			return
		}
		log.Printf("[gitengine] archive %s@%s: %v", slug, sha, err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/x-tar")
	if err := h.mgr.WriteArchive(slug, sha, w); err != nil {
		log.Printf("[gitengine] archive %s@%s: %v", slug, sha, err)
	}
}

// Archive streams the tar of commit sha (a full SHA) in slug's repository.
// The caller must close the returned reader.
func (c *Client) Archive(ctx context.Context, slug, sha string) (io.ReadCloser, error) {
	u := fmt.Sprintf("%s/internal/repos/%s/archive/%s",
		strings.TrimSuffix(c.BaseURL, "/"), url.PathEscape(slug), url.PathEscape(sha))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("build archive request: %w", err)
	}
	if c.Token != "" {
		req.Header.Set(api.InternalTokenHeader, c.Token)
	}
	// Archives can be large; rely on ctx for cancellation instead of a client timeout.
	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("reach git server: %w", err)
	}
	switch resp.StatusCode {
	case http.StatusOK:
		return resp.Body, nil
	case http.StatusNotFound:
		resp.Body.Close()
		return nil, fmt.Errorf("%w: %s@%s", api.ErrCommitNotFound, slug, sha)
	default:
		resp.Body.Close()
		return nil, fmt.Errorf("git server returned %s for archive", resp.Status)
	}
}
