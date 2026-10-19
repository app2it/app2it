package gitengine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/go-git/go-git/v5/plumbing"

	"github.com/appit-platform/appit/pkg/api"
	"github.com/appit-platform/appit/pkg/models"
)

// ErrCommitNotFound is returned when a branch or commit does not exist.
var ErrCommitNotFound = errors.New("commit not found")

var fullSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

// ResolveCommit resolves rev, a branch name or full commit SHA, to a commit in
// the repository for slug.
func (m *Manager) ResolveCommit(slug, rev string) (*models.CommitInfo, error) {
	repo, err := m.Open(slug)
	if errors.Is(err, ErrRepoNotFound) {
		return nil, ErrCommitNotFound
	}
	if err != nil {
		return nil, err
	}

	var hash plumbing.Hash
	var branch string
	if fullSHA.MatchString(rev) {
		hash = plumbing.NewHash(rev)
	} else {
		name := plumbing.NewBranchReferenceName(rev)
		if name.Validate() != nil {
			return nil, ErrCommitNotFound
		}
		ref, err := repo.Reference(name, true)
		if errors.Is(err, plumbing.ErrReferenceNotFound) {
			return nil, ErrCommitNotFound
		}
		if err != nil {
			return nil, fmt.Errorf("resolve %s: %w", name, err)
		}
		hash, branch = ref.Hash(), rev
	}

	commit, err := repo.CommitObject(hash)
	if errors.Is(err, plumbing.ErrObjectNotFound) {
		return nil, ErrCommitNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read commit %s: %w", hash, err)
	}
	return &models.CommitInfo{
		SHA:     commit.Hash.String(),
		Branch:  branch,
		Message: firstLine(commit.Message),
		Author:  pusher("", commit),
	}, nil
}

// NewInternalHandler returns the git server's internal API, used by the
// control plane to look up commits. When token is non-empty every request
// must present it in api.InternalTokenHeader.
func NewInternalHandler(m *Manager, token string, opts ...InternalOption) http.Handler {
	h := &internalHandler{mgr: m}
	for _, opt := range opts {
		opt(h)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("DELETE /internal/repos/{slug}", h.deleteRepo)
	mux.HandleFunc("GET /internal/repos/{slug}/archive/{sha}", h.archive)
	mux.HandleFunc("POST /internal/repos/{slug}/mirror", h.mirror)
	mux.HandleFunc("GET /internal/repos/{slug}/tree/{sha}", h.tree)
	mux.HandleFunc("GET /internal/repos/{slug}/commits/{rev...}", func(w http.ResponseWriter, r *http.Request) {
		commit, err := m.ResolveCommit(r.PathValue("slug"), r.PathValue("rev"))
		w.Header().Set("Content-Type", "application/json")
		switch {
		case errors.Is(err, ErrCommitNotFound):
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprintln(w, `{"error":"commit not found"}`)
		case err != nil:
			log.Printf("[gitengine] resolve commit: %v", err)
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprintln(w, `{"error":"internal error"}`)
		default:
			_ = json.NewEncoder(w).Encode(commit)
		}
	})
	return api.RequireToken(token, mux)
}

type internalHandler struct {
	mgr         *Manager
	repoDeleted func(ctx context.Context, slug string) error
}

// InternalOption configures NewInternalHandler.
type InternalOption func(*internalHandler)

// WithRepoDeleted runs f after a repository is deleted, e.g. to delete its
// backup so it is not restored at the next start.
func WithRepoDeleted(f func(ctx context.Context, slug string) error) InternalOption {
	return func(h *internalHandler) { h.repoDeleted = f }
}

func (h *internalHandler) deleteRepo(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	err := h.mgr.DeleteRepo(slug)
	if err == nil && h.repoDeleted != nil {
		err = h.repoDeleted(r.Context(), slug)
	}
	switch {
	case errors.Is(err, ErrInvalidSlug):
		http.Error(w, `{"error":"invalid repository name"}`, http.StatusBadRequest)
	case err != nil:
		log.Printf("[gitengine] delete %s: %v", slug, err)
		http.Error(w, `{"error":"internal error"}`, http.StatusInternalServerError)
	default:
		log.Printf("[gitengine] deleted repository %s", slug)
		w.WriteHeader(http.StatusNoContent)
	}
}

// DeleteRepo asks the git server to delete slug's repository and backup.
func (c *Client) DeleteRepo(ctx context.Context, slug string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, strings.TrimSuffix(c.BaseURL, "/")+"/internal/repos/"+url.PathEscape(slug), nil)
	if err != nil {
		return err
	}
	resp, err := c.do(req)
	if err != nil {
		return fmt.Errorf("reach git server: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("git server could not delete %s: %s", slug, resp.Status)
	}
	return nil
}

// Client calls the git server's internal API. It implements api.CommitResolver.
type Client struct {
	// BaseURL is the git server origin, e.g. http://localhost:8080.
	BaseURL string
	// Token is sent in api.InternalTokenHeader when non-empty.
	Token string
	// HTTP defaults to an http.Client with a 10 second timeout.
	HTTP *http.Client
}

// ResolveCommit asks the git server to resolve rev in the repository for slug.
// It returns an error wrapping api.ErrCommitNotFound when rev does not exist.
func (c *Client) ResolveCommit(ctx context.Context, slug, rev string) (*models.CommitInfo, error) {
	segments := strings.Split(rev, "/")
	for i, s := range segments {
		segments[i] = url.PathEscape(s)
	}
	u := fmt.Sprintf("%s/internal/repos/%s/commits/%s",
		strings.TrimSuffix(c.BaseURL, "/"), url.PathEscape(slug), strings.Join(segments, "/"))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("build resolve request: %w", err)
	}
	if c.Token != "" {
		req.Header.Set(api.InternalTokenHeader, c.Token)
	}
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("reach git server: %w", err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, fmt.Errorf("%w: %s@%s", api.ErrCommitNotFound, slug, rev)
	default:
		return nil, fmt.Errorf("git server returned %s", resp.Status)
	}
	var commit models.CommitInfo
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&commit); err != nil {
		return nil, fmt.Errorf("decode commit: %w", err)
	}
	return &commit, nil
}
