// Package gitengine manages bare project repositories and serves them over the
// Git Smart HTTP protocol, dispatching push events once refs are updated.
package gitengine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"

	"github.com/app2it/app2it/pkg/models"
)

var (
	// ErrInvalidSlug is returned for repository names that are not valid project slugs.
	ErrInvalidSlug = errors.New("invalid project slug")
	// ErrRepoNotFound is returned when a repository has not been created yet.
	ErrRepoNotFound = errors.New("repository not found")
)

// ValidSlug reports whether slug is usable as a repository and subdomain name.
func ValidSlug(slug string) bool {
	return models.ValidSlug(slug)
}

// Manager owns the bare repositories stored under a root directory.
type Manager struct {
	root string

	mu    sync.Mutex
	locks map[string]*sync.Mutex

	maxFileBytes int64
	largePush    sync.Mutex // held while a push with large files is stored
}

// NewManager returns a Manager rooted at root, creating the directory if needed.
func NewManager(root string) (*Manager, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve repo root: %w", err)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return nil, fmt.Errorf("create repo root: %w", err)
	}
	return &Manager{root: abs, locks: make(map[string]*sync.Mutex), maxFileBytes: DefaultMaxFileBytes}, nil
}

// Root returns the absolute repository root directory.
func (m *Manager) Root() string { return m.root }

// RepoPath returns the on-disk path of the bare repository for slug.
func (m *Manager) RepoPath(slug string) string {
	return filepath.Join(m.root, slug+".git")
}

// Exists reports whether a bare repository has been created for slug.
func (m *Manager) Exists(slug string) bool {
	if !ValidSlug(slug) {
		return false
	}
	_, err := os.Stat(filepath.Join(m.RepoPath(slug), "HEAD"))
	return err == nil
}

// EnsureRepo creates the bare repository for slug if it does not exist yet.
// New repositories point HEAD at refs/heads/main. It reports whether a
// repository was created.
func (m *Manager) EnsureRepo(slug string) (bool, error) {
	if !ValidSlug(slug) {
		return false, ErrInvalidSlug
	}
	unlock := m.lock(slug)
	defer unlock()

	if m.Exists(slug) {
		return false, nil
	}
	_, err := git.PlainInitWithOptions(m.RepoPath(slug), &git.PlainInitOptions{
		Bare:        true,
		InitOptions: git.InitOptions{DefaultBranch: plumbing.Main},
	})
	if err != nil {
		return false, fmt.Errorf("init bare repo %q: %w", slug, err)
	}
	return true, nil
}

// DeleteRepo removes slug's bare repository; one that does not exist is not
// an error.
func (m *Manager) DeleteRepo(slug string) error {
	if !ValidSlug(slug) {
		return ErrInvalidSlug
	}
	unlock := m.lock(slug)
	defer unlock()
	if err := os.RemoveAll(m.RepoPath(slug)); err != nil {
		return fmt.Errorf("delete repo %q: %w", slug, err)
	}
	return nil
}

// Open opens the existing bare repository for slug.
func (m *Manager) Open(slug string) (*git.Repository, error) {
	if !ValidSlug(slug) {
		return nil, ErrInvalidSlug
	}
	if !m.Exists(slug) {
		return nil, ErrRepoNotFound
	}
	repo, err := git.Open(m.storage(slug), nil)
	if err != nil {
		return nil, fmt.Errorf("open repo %q: %w", slug, err)
	}
	return repo, nil
}

// lock serializes writers to a single repository and returns the unlock func.
func (m *Manager) lock(slug string) func() {
	m.mu.Lock()
	l, ok := m.locks[slug]
	if !ok {
		l = &sync.Mutex{}
		m.locks[slug] = l
	}
	m.mu.Unlock()

	l.Lock()
	return l.Unlock
}
