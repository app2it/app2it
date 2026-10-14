package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"

	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

// apiError is the JSON body of every public API error response.
type apiError struct {
	Error string `json:"error"`
}

// ProjectSettings is the body of PATCH /api/projects/{slug}. Nil fields are
// left unchanged.
type ProjectSettings struct {
	ManualDeploy *bool `json:"manual_deploy,omitempty"`
}

// NewHandler returns the developer-facing API used by the appit CLI. Every
// route requires a bearer token.
func NewHandler(st store.Store, commits CommitResolver) http.Handler {
	h := &handler{store: st, commits: commits}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/me", h.me)
	mux.HandleFunc("POST /api/tokens", h.createToken)
	mux.HandleFunc("GET /api/tokens", h.listTokens)
	mux.HandleFunc("DELETE /api/tokens/{id}", h.deleteToken)
	mux.HandleFunc("POST /api/admin/users", h.createUser)
	mux.HandleFunc("PATCH /api/projects/{slug}", h.updateProject)
	mux.HandleFunc("POST /api/projects/{slug}/deployments", h.createDeployment)
	return RequireUser(st, mux)
}

type handler struct {
	store   store.Store
	commits CommitResolver
}

// project loads the project named in the URL, writing an error response and
// returning nil when it cannot. Projects the caller may not access are
// reported as not found, so other users' slugs are not revealed.
func (h *handler) project(w http.ResponseWriter, r *http.Request) *models.Project {
	slug := r.PathValue("slug")
	p, err := h.store.GetProjectBySlug(r.Context(), slug)
	if err == nil && !canAccess(CurrentUser(r.Context()), p) {
		err = store.ErrNotFound
	}
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("project %q not found", slug)})
		return nil
	}
	if err != nil {
		log.Printf("[api] look up project %q: %v", slug, err)
		writeJSON(w, http.StatusInternalServerError, apiError{"internal error"})
		return nil
	}
	return p
}

// decodeBody decodes an optional JSON body into v; an empty body is allowed.
func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(v)
	if err != nil && !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, apiError{"invalid JSON body"})
		return false
	}
	return true
}

func (h *handler) updateProject(w http.ResponseWriter, r *http.Request) {
	p := h.project(w, r)
	if p == nil {
		return
	}
	var req ProjectSettings
	if !decodeBody(w, r, &req) {
		return
	}
	if req.ManualDeploy != nil {
		p.ManualDeploy = *req.ManualDeploy
	}
	if err := h.store.UpdateProject(r.Context(), p); err != nil {
		log.Printf("[api] update project %q: %v", p.Slug, err)
		writeJSON(w, http.StatusInternalServerError, apiError{"failed to update project"})
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// createDeployment deploys a commit explicitly, regardless of the project's
// auto-deploy setting. It serves `appit deploy`, redeploys after config
// changes, and rollbacks to an earlier commit.
func (h *handler) createDeployment(w http.ResponseWriter, r *http.Request) {
	p := h.project(w, r)
	if p == nil {
		return
	}
	var req models.DeployRequest
	if !decodeBody(w, r, &req) {
		return
	}
	ref := req.Ref
	if ref == "" {
		ref = defaultBranch(p)
	}

	commit, err := h.commits.ResolveCommit(r.Context(), p.Slug, ref)
	if errors.Is(err, ErrCommitNotFound) {
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("%q not found in %s; push it first", ref, p.Slug)})
		return
	}
	if err != nil {
		log.Printf("[api] resolve %s@%s: %v", p.Slug, ref, err)
		writeJSON(w, http.StatusBadGateway, apiError{"could not reach the git server"})
		return
	}

	dep, err := queueDeployment(r.Context(), h.store, p, commit.SHA, commit.Branch, models.TriggerManual)
	if err != nil {
		log.Printf("[api] %s: %v", p.Slug, err)
		writeJSON(w, http.StatusInternalServerError, apiError{"failed to queue deployment"})
		return
	}
	writeJSON(w, http.StatusAccepted, dep)
}
