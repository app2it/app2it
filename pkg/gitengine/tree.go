package gitengine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
)

// TreeHash returns the hash of dir's tree at commit sha ("" for the whole
// commit tree), or "" when dir does not exist there. Equal hashes mean nothing
// under dir changed (D59 monorepos).
func (m *Manager) TreeHash(slug, sha, dir string) (string, error) {
	if !fullSHA.MatchString(sha) {
		return "", ErrCommitNotFound
	}
	repo, err := m.Open(slug)
	if errors.Is(err, ErrRepoNotFound) {
		return "", ErrCommitNotFound
	}
	if err != nil {
		return "", err
	}
	commit, err := repo.CommitObject(plumbing.NewHash(sha))
	if errors.Is(err, plumbing.ErrObjectNotFound) {
		return "", ErrCommitNotFound
	}
	if err != nil {
		return "", err
	}
	tree, err := commit.Tree()
	if err != nil {
		return "", err
	}
	if dir == "" {
		return tree.Hash.String(), nil
	}
	sub, err := tree.Tree(dir)
	if errors.Is(err, object.ErrDirectoryNotFound) || errors.Is(err, object.ErrEntryNotFound) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read %s at %s: %w", dir, sha[:7], err)
	}
	return sub.Hash.String(), nil
}

func (h *internalHandler) tree(w http.ResponseWriter, r *http.Request) {
	hash, err := h.mgr.TreeHash(r.PathValue("slug"), r.PathValue("sha"), r.URL.Query().Get("path"))
	w.Header().Set("Content-Type", "application/json")
	switch {
	case errors.Is(err, ErrCommitNotFound):
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprintln(w, `{"error":"commit not found"}`)
	case err != nil:
		log.Printf("[gitengine] tree hash: %v", err)
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprintln(w, `{"error":"internal error"}`)
	default:
		_ = json.NewEncoder(w).Encode(map[string]string{"hash": hash})
	}
}

// TreeHash asks the git server for dir's tree hash at sha (see Manager.TreeHash).
func (c *Client) TreeHash(ctx context.Context, slug, sha, dir string) (string, error) {
	u := strings.TrimSuffix(c.BaseURL, "/") + "/internal/repos/" + url.PathEscape(slug) + "/tree/" + url.PathEscape(sha) + "?path=" + url.QueryEscape(dir)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	resp, err := c.do(req)
	if err != nil {
		return "", fmt.Errorf("reach git server: %w", err)
	}
	defer resp.Body.Close()
	var out struct {
		Hash  string `json:"hash"`
		Error string `json:"error"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("git server tree hash: %s (%s)", out.Error, resp.Status)
	}
	return out.Hash, nil
}
