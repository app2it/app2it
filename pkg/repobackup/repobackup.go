// Package repobackup keeps durable copies of the Git server's bare
// repositories. After each push the repository is snapshotted (under its
// write lock) and uploaded; on startup, repositories missing from local disk
// are restored. Store versioning (S3 bucket versioning) provides history.
package repobackup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/appit-platform/appit/pkg/gitengine"
)

// ErrNotFound is returned by Store.Get for a missing key.
var ErrNotFound = errors.New("backup not found")

// Store holds snapshot objects by key.
type Store interface {
	Put(ctx context.Context, key string, r io.Reader) error
	Get(ctx context.Context, key string) (io.ReadCloser, error)
	List(ctx context.Context, prefix string) ([]string, error)
	// Delete removes key; a missing key is not an error. Versioned stores keep
	// the old versions (a delete marker), so it is recoverable.
	Delete(ctx context.Context, key string) error
}

const suffix = ".tar.gz"

// Service backs up and restores the repositories of one Manager.
type Service struct {
	Repos *gitengine.Manager
	Store Store
	// Prefix is prepended to every key; default "repos/".
	Prefix string
	// RetryDelay is the wait after a failed upload; default 30s.
	RetryDelay time.Duration

	mu      sync.Mutex
	pending map[string]bool
	wake    chan struct{}
}

func (s *Service) init() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending == nil {
		s.pending = map[string]bool{}
		s.wake = make(chan struct{}, 1)
	}
}

func (s *Service) prefix() string {
	if s.Prefix == "" {
		return "repos/"
	}
	return s.Prefix
}

func (s *Service) key(slug string) string { return s.prefix() + slug + suffix }

// Notify schedules a backup of slug. It never blocks; repeated pushes
// before the worker runs coalesce into one upload.
// Delete forgets slug's snapshot, so a deleted project's repository is not
// restored at the next start (D62), and drops any pending backup of it.
func (s *Service) Delete(ctx context.Context, slug string) error {
	s.init()
	s.mu.Lock()
	delete(s.pending, slug)
	s.mu.Unlock()
	if err := s.Store.Delete(ctx, s.key(slug)); err != nil {
		return fmt.Errorf("delete backup of %s: %w", slug, err)
	}
	return nil
}

func (s *Service) Notify(slug string) {
	s.init()
	s.mu.Lock()
	s.pending[slug] = true
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Run uploads scheduled backups until ctx is done, then makes one last
// attempt (bounded by flushTimeout) for anything still pending.
func (s *Service) Run(ctx context.Context, flushTimeout time.Duration) {
	s.init()
	delay := s.RetryDelay
	if delay <= 0 {
		delay = 30 * time.Second
	}
	for {
		failed := s.drain(ctx)
		var retry <-chan time.Time
		if failed {
			retry = time.After(delay)
		}
		select {
		case <-ctx.Done():
			flush, cancel := context.WithTimeout(context.Background(), flushTimeout)
			s.drain(flush)
			cancel()
			return
		case <-s.wake:
		case <-retry:
		}
	}
}

// drain backs up every pending repository, re-queueing failures. It
// reports whether any failed.
func (s *Service) drain(ctx context.Context) bool {
	s.mu.Lock()
	slugs := make([]string, 0, len(s.pending))
	for slug := range s.pending {
		slugs = append(slugs, slug)
	}
	clear(s.pending)
	s.mu.Unlock()
	sort.Strings(slugs)

	failed := false
	for _, slug := range slugs {
		if ctx.Err() != nil {
			s.requeue(slug)
			failed = true
			continue
		}
		if err := s.Backup(ctx, slug); err != nil {
			log.Printf("[repobackup] back up %q: %v (will retry)", slug, err)
			s.requeue(slug)
			failed = true
		}
	}
	return failed
}

func (s *Service) requeue(slug string) {
	s.mu.Lock()
	s.pending[slug] = true
	s.mu.Unlock()
}

// Backup snapshots slug to a temporary file and uploads it.
func (s *Service) Backup(ctx context.Context, slug string) error {
	f, err := os.CreateTemp("", "appit-repo-*"+suffix)
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := s.Repos.Snapshot(slug, f); err != nil {
		return err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return s.Store.Put(ctx, s.key(slug), f)
}

// Local lists the repositories on disk.
func (s *Service) Local() ([]string, error) {
	entries, err := os.ReadDir(s.Repos.Root())
	if err != nil {
		return nil, err
	}
	var slugs []string
	for _, e := range entries {
		slug, ok := strings.CutSuffix(e.Name(), ".git")
		if ok && e.IsDir() && s.Repos.Exists(slug) {
			slugs = append(slugs, slug)
		}
	}
	return slugs, nil
}

// RestoreMissing restores every backed-up repository that is absent from
// local disk and returns the restored slugs. Callers should refuse to serve
// if it fails: accepting pushes into an empty repository would replace the
// latest backup with one that lacks the earlier history.
func (s *Service) RestoreMissing(ctx context.Context) ([]string, error) {
	keys, err := s.Store.List(ctx, s.prefix())
	if err != nil {
		return nil, fmt.Errorf("list backups: %w", err)
	}
	var restored []string
	for _, key := range keys {
		slug, ok := strings.CutSuffix(strings.TrimPrefix(key, s.prefix()), suffix)
		if !ok || !gitengine.ValidSlug(slug) || s.Repos.Exists(slug) {
			continue
		}
		if err := s.restore(ctx, slug, key); err != nil {
			return restored, err
		}
		restored = append(restored, slug)
	}
	return restored, nil
}

func (s *Service) restore(ctx context.Context, slug, key string) error {
	body, err := s.Store.Get(ctx, key)
	if err != nil {
		return fmt.Errorf("download %s: %w", key, err)
	}
	defer body.Close()
	return s.Repos.Restore(slug, body)
}

// FileStore keeps snapshots in a local directory (development and tests).
type FileStore struct{ Dir string }

// Put writes the object atomically.
func (f FileStore) Put(_ context.Context, key string, r io.Reader) error {
	p := filepath.Join(f.Dir, filepath.FromSlash(key))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".put-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := io.Copy(tmp, r); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), p)
}

// Delete removes the object.
func (f FileStore) Delete(_ context.Context, key string) error {
	err := os.Remove(filepath.Join(f.Dir, filepath.FromSlash(key)))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Get opens the object.
func (f FileStore) Get(_ context.Context, key string) (io.ReadCloser, error) {
	file, err := os.Open(filepath.Join(f.Dir, filepath.FromSlash(key)))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	return file, err
}

// List returns keys under prefix.
func (f FileStore) List(_ context.Context, prefix string) ([]string, error) {
	var keys []string
	err := filepath.WalkDir(f.Dir, func(p string, d os.DirEntry, err error) error {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil || d.IsDir() || strings.HasPrefix(d.Name(), ".put-") {
			return err
		}
		rel, err := filepath.Rel(f.Dir, p)
		if key := filepath.ToSlash(rel); err == nil && strings.HasPrefix(key, prefix) {
			keys = append(keys, key)
		}
		return err
	})
	return keys, err
}
