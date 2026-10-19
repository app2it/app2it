package gitengine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"

	"github.com/appit-platform/appit/pkg/api"
	"github.com/appit-platform/appit/pkg/models"
)

// ErrMirror marks a mirror request that cannot succeed as sent.
var ErrMirror = errors.New("invalid mirror request")

// Mirror fetches req.Branch from req.URL into slug's repository (creating it)
// and checks that req.SHA arrived, or deletes the branch when req.Deleted. The
// default branch is never deleted.
func (m *Manager) Mirror(ctx context.Context, slug string, req models.MirrorRequest) error {
	name := plumbing.NewBranchReferenceName(req.Branch)
	if req.Branch == "" || name.Validate() != nil || !safeRemote(req.URL) || (!req.Deleted && !fullSHA.MatchString(req.SHA)) {
		return ErrMirror
	}
	if _, err := m.EnsureRepo(slug); err != nil {
		return err
	}
	unlock := m.lock(slug)
	defer unlock()
	repo, err := m.Open(slug)
	if err != nil {
		return err
	}
	if req.Deleted {
		head, err := repo.Storer.Reference(plumbing.HEAD)
		if err == nil && head.Target() == name {
			return nil
		}
		if err := repo.Storer.RemoveReference(name); err != nil {
			return fmt.Errorf("delete %s: %w", name, err)
		}
		return nil
	}
	remote := git.NewRemote(repo.Storer, &config.RemoteConfig{Name: "github", URLs: []string{req.URL}})
	opts := &git.FetchOptions{RefSpecs: []config.RefSpec{config.RefSpec("+" + name.String() + ":" + name.String())}, Force: true}
	if req.Token != "" {
		opts.Auth = &githttp.BasicAuth{Username: "x-access-token", Password: req.Token}
	}
	if err := remote.FetchContext(ctx, opts); err != nil && !errors.Is(err, git.NoErrAlreadyUpToDate) {
		return fmt.Errorf("fetch %s: %w", req.Branch, err)
	}
	if _, err := repo.CommitObject(plumbing.NewHash(req.SHA)); err != nil {
		return fmt.Errorf("commit %s did not arrive with %s: %w", req.SHA[:7], req.Branch, err)
	}
	return nil
}

// safeRemote allows HTTPS remotes, and plain HTTP only to loopback (tests).
func safeRemote(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Host == "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	ip := net.ParseIP(u.Hostname())
	return u.Scheme == "http" && (u.Hostname() == "localhost" || ip != nil && ip.IsLoopback())
}

func (h *internalHandler) mirror(w http.ResponseWriter, r *http.Request) {
	var req models.MirrorRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		http.Error(w, `{"error":"invalid mirror request"}`, http.StatusBadRequest)
		return
	}
	slug := r.PathValue("slug")
	err := h.mgr.Mirror(r.Context(), slug, req)
	w.Header().Set("Content-Type", "application/json")
	switch {
	case errors.Is(err, ErrMirror) || errors.Is(err, ErrInvalidSlug):
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprintln(w, `{"error":"invalid mirror request"}`)
	case err != nil:
		log.Printf("[gitengine] mirror %s %s: %v", slug, req.Branch, err)
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
	default:
		log.Printf("[gitengine] mirrored %s %s %s (deleted=%v)", slug, req.Branch, req.SHA, req.Deleted)
		w.WriteHeader(http.StatusNoContent)
	}
}

// Mirror asks the git server to mirror a branch (see Manager.Mirror).
func (c *Client) Mirror(ctx context.Context, slug string, req models.MirrorRequest) error {
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	u := strings.TrimSuffix(c.BaseURL, "/") + "/internal/repos/" + url.PathEscape(slug) + "/mirror"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, u, strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := c.do(httpReq)
	if err != nil {
		return fmt.Errorf("reach git server: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&e)
		return fmt.Errorf("git server mirror: %s (%s)", e.Error, resp.Status)
	}
	return nil
}

// do sends an internal request with the token. Fetches can take a while, so
// the default client allows two minutes.
func (c *Client) do(req *http.Request) (*http.Response, error) {
	if c.Token != "" {
		req.Header.Set(api.InternalTokenHeader, c.Token)
	}
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 2 * time.Minute}
	}
	return client.Do(req)
}
