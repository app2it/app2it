package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/app2it/app2it/pkg/builder"
	"github.com/app2it/app2it/pkg/github"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

// GitHubApp is what the API needs from the GitHub App (pkg/github.App).
type GitHubApp interface {
	Installation(ctx context.Context, repo string) (int64, error)
	Token(ctx context.Context, installation int64) (string, error)
	File(ctx context.Context, installation int64, repo, path string) ([]byte, error)
	OpenPullRequests(ctx context.Context, installation int64, repo, branch string) ([]int, error)
	UpsertComment(ctx context.Context, installation int64, repo string, pr int, marker, body string) error
}

// Mirrorer copies a branch from GitHub into a project's repository (the git
// server's internal API).
type Mirrorer interface {
	Mirror(ctx context.Context, slug string, req models.MirrorRequest) error
}

// GitHubSettings configures the GitHub integration.
type GitHubSettings struct {
	App           GitHubApp
	Mirror        Mirrorer
	WebhookSecret []byte
	WebURL        string // https://github.com, or a GitHub Enterprise Server origin
}

// WithGitHub enables connecting projects to GitHub repositories.
func WithGitHub(s GitHubSettings) Option { return func(o *options) { o.github = &s } }

// GitHubConnectRequest is the body of PUT /api/projects/{slug}/github.
type GitHubConnectRequest struct {
	Repo string `json:"repo"`
}

func (h *handler) connectGitHub(w http.ResponseWriter, r *http.Request) {
	p := h.projectAs(w, r, models.RoleMaintainer)
	if p == nil {
		return
	}
	var req GitHubConnectRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if h.opts.github == nil {
		writeJSON(w, http.StatusNotImplemented, apiError{"this app2it installation has no GitHub App configured"})
		return
	}
	if !github.ValidRepo(req.Repo) {
		writeJSON(w, http.StatusBadRequest, apiError{fmt.Sprintf("invalid repository %q; use owner/name", req.Repo)})
		return
	}
	installation, err := h.opts.github.App.Installation(r.Context(), req.Repo)
	if errors.Is(err, github.ErrNotInstalled) {
		writeJSON(w, http.StatusConflict, apiError{fmt.Sprintf("the app2it GitHub App is not installed on %s; ask a GitHub organization owner to install it for that repository", req.Repo)})
		return
	}
	if err != nil {
		log.Printf("[api] GitHub installation for %s: %v", req.Repo, err)
		writeJSON(w, http.StatusBadGateway, apiError{"could not reach GitHub"})
		return
	}
	// The App sees every repository it is installed on, so seeing this one
	// says nothing about the person. The repository must name the project.
	file := path.Join(p.RootDir, builder.ManifestFile)
	content, err := h.opts.github.App.File(r.Context(), installation, req.Repo, file)
	if err != nil && !errors.Is(err, github.ErrNoFile) {
		log.Printf("[api] read %s from %s: %v", file, req.Repo, err)
		writeJSON(w, http.StatusBadGateway, apiError{"could not read " + file + " from GitHub"})
		return
	}
	var manifest models.App2itManifest
	if _, err := toml.Decode(string(content), &manifest); err != nil {
		writeJSON(w, http.StatusConflict, apiError{fmt.Sprintf("%s on %s's default branch is not valid TOML", file, req.Repo)})
		return
	}
	if !slices.Contains(manifest.GitHub.Projects, p.ID) {
		writeJSON(w, http.StatusConflict, apiError{fmt.Sprintf("%s has to name this project first. Add this to %s on its default branch, then connect again:\n\n[github]\nprojects = [%q]\n", req.Repo, file, p.ID)})
		return
	}
	p.GitHubRepo, p.GitHubInstallationID, p.GitHubConfirmed = req.Repo, installation, true
	if err := h.store.UpdateProject(r.Context(), p); err != nil {
		internalError(w, "connect GitHub", err)
		return
	}
	h.record(r, models.AuditGitHubConnect, "project", p.ID, map[string]string{"slug": p.Slug, "repo": req.Repo, "confirmed_by": file})
	writeJSON(w, http.StatusOK, p)
}

func (h *handler) disconnectGitHub(w http.ResponseWriter, r *http.Request) {
	p := h.projectAs(w, r, models.RoleMaintainer)
	if p == nil {
		return
	}
	previous := p.GitHubRepo
	p.GitHubRepo, p.GitHubInstallationID, p.GitHubConfirmed = "", 0, false
	if err := h.store.UpdateProject(r.Context(), p); err != nil {
		internalError(w, "disconnect GitHub", err)
		return
	}
	h.record(r, models.AuditGitHubDisconnect, "project", p.ID, map[string]string{"slug": p.Slug, "repo": previous})
	writeJSON(w, http.StatusOK, p)
}

// NewGitHubWebhookHandler serves POST /webhooks/github. Deliveries are
// authenticated by their HMAC signature, acknowledged at once, and applied in
// the background (GitHub waits only 10 seconds; fetching can take longer).
func NewGitHubWebhookHandler(st store.Store, opts ...Option) http.Handler {
	h := &webhookHandler{store: st, opts: buildOptions(opts), run: func(f func()) { go f() }}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /webhooks/github", h.serve)
	return mux
}

type webhookHandler struct {
	store store.Store
	opts  options
	run   func(func()) // tests run deliveries synchronously
}

func (h *webhookHandler) serve(w http.ResponseWriter, r *http.Request) {
	gh := h.opts.github
	if gh == nil {
		http.NotFound(w, r)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 25<<20))
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, apiError{"payload too large"})
		return
	}
	if !github.VerifySignature(gh.WebhookSecret, body, r.Header.Get("X-Hub-Signature-256")) {
		writeJSON(w, http.StatusUnauthorized, apiError{"invalid signature"})
		return
	}
	delivery := r.Header.Get("X-GitHub-Delivery")
	switch event := r.Header.Get("X-GitHub-Event"); event {
	case "push":
		push, err := github.ParsePush(body)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, apiError{err.Error()})
			return
		}
		h.run(func() { h.applyPush(push, delivery) })
	case "pull_request":
		pr, err := github.ParsePullRequest(body)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, apiError{err.Error()})
			return
		}
		h.run(func() { h.commentOnOpen(pr) })
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "accepted"})
}

// connected lists the projects that deploy from repo.
func (h *webhookHandler) connected(ctx context.Context, repo string) []*models.Project {
	projects, err := h.store.ListProjects(ctx)
	if err != nil {
		log.Printf("[github] list projects: %v", err)
		return nil
	}
	var out []*models.Project
	for _, p := range projects {
		if strings.EqualFold(p.GitHubRepo, repo) {
			out = append(out, p)
		}
	}
	return out
}

// applyPush mirrors the pushed branch into each connected project and then
// handles it exactly like a `git push app2it`.
func (h *webhookHandler) applyPush(push *github.Push, delivery string) {
	if push.Branch == "" {
		return // tags
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	gh := h.opts.github
	for _, p := range h.connected(ctx, push.Repo) {
		token, err := gh.App.Token(ctx, p.GitHubInstallationID)
		if err == nil {
			err = gh.Mirror.Mirror(ctx, p.Slug, models.MirrorRequest{URL: strings.TrimSuffix(gh.WebURL, "/") + "/" + p.GitHubRepo + ".git",
				Token: token, Branch: push.Branch, SHA: push.SHA, Deleted: push.Deleted})
		}
		if err != nil {
			log.Printf("[github] delivery %s: mirror %s %s into %s: %v", delivery, push.Repo, push.Branch, p.Slug, err)
			continue
		}
		_, result := handlePush(ctx, h.store, h.opts, p, models.PushEvent{ProjectSlug: p.Slug, CommitSHA: push.SHA,
			Branch: push.Branch, PushedBy: "github:" + push.Pusher, Deleted: push.Deleted})
		log.Printf("[github] delivery %s: %s %s: %s", delivery, p.Slug, push.Branch, result.Message)
	}
}

// commentOnOpen comments the preview host on a newly opened pull request
// whose branch already has a deployed preview. Later preview deploys update
// the same comment (Notifier).
func (h *webhookHandler) commentOnOpen(pr *github.PullRequest) {
	if pr.Action != "opened" && pr.Action != "reopened" || !strings.EqualFold(pr.HeadRepo, pr.Repo) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, p := range h.connected(ctx, pr.Repo) {
		preview, err := h.store.GetPreview(ctx, p.ID, pr.Branch)
		if err != nil || preview.DeploymentID == "" {
			continue
		}
		body := github.PreviewComment(p.Slug, preview, h.opts.hostURL(preview.Label))
		if err := h.opts.github.App.UpsertComment(ctx, p.GitHubInstallationID, pr.Repo, pr.Number, github.PreviewCommentMarker, body); err != nil {
			log.Printf("[github] comment on %s#%d: %v", pr.Repo, pr.Number, err)
		}
	}
}
