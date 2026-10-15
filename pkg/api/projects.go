package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"

	"github.com/appit-platform/appit/internal/ids"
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
// route requires a bearer token. gitPublicURL is the git server origin that
// developers push to, e.g. https://git.appit.dev.
func NewHandler(st store.Store, commits CommitResolver, gitPublicURL string, opts ...Option) http.Handler {
	h := &handler{store: st, commits: commits, gitURL: strings.TrimSuffix(gitPublicURL, "/"), opts: buildOptions(opts)}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/projects", h.createProject)
	mux.HandleFunc("GET /api/projects", h.listProjects)
	mux.HandleFunc("GET /api/projects/{slug}", h.getProject)
	mux.HandleFunc("GET /api/me", h.me)
	mux.HandleFunc("POST /api/tokens", h.createToken)
	mux.HandleFunc("GET /api/tokens", h.listTokens)
	mux.HandleFunc("DELETE /api/tokens/{id}", h.deleteToken)
	mux.HandleFunc("POST /api/admin/users", h.createUser)
	mux.HandleFunc("PATCH /api/projects/{slug}", h.updateProject)
	mux.HandleFunc("POST /api/projects/{slug}/deployments", h.createDeployment)
	mux.HandleFunc("GET /api/projects/{slug}/deployments", h.listDeployments)
	mux.HandleFunc("GET /api/projects/{slug}/deployments/{id}", h.getDeployment)
	mux.HandleFunc("GET /api/projects/{slug}/deployments/{id}/logs", h.streamLogs)
	mux.HandleFunc("GET /api/projects/{slug}/deployments/{id}/logs/history", h.logHistory)
	mux.HandleFunc("GET /api/projects/{slug}/env", h.listEnv)
	mux.HandleFunc("POST /api/projects/{slug}/env", h.setEnv)
	mux.HandleFunc("DELETE /api/projects/{slug}/env/{key}", h.deleteEnv)
	mux.HandleFunc("POST /api/projects/{slug}/database", h.createDatabase)
	mux.HandleFunc("GET /api/projects/{slug}/database", h.getDatabase)
	mux.HandleFunc("DELETE /api/projects/{slug}/database", h.deleteDatabase)
	return RequireUser(st, mux)
}

type handler struct {
	store   store.Store
	commits CommitResolver
	gitURL  string
	opts    options
}

func (h *handler) info(p *models.Project) models.ProjectInfo {
	return models.ProjectInfo{Project: *p, GitURL: h.gitURL + "/git/" + p.Slug + ".git"}
}

// createProject registers a project owned by the caller.
func (h *handler) createProject(w http.ResponseWriter, r *http.Request) {
	var req models.CreateProjectRequest
	if !decodeBody(w, r, &req) {
		return
	}
	name := strings.TrimSpace(req.Name)
	slug := strings.TrimSpace(req.Slug)
	if slug == "" {
		slug = models.DeriveSlug(name)
	}
	switch {
	case name == "":
		writeJSON(w, http.StatusBadRequest, apiError{"project name is required"})
		return
	case !models.ValidSlug(slug):
		writeJSON(w, http.StatusBadRequest, apiError{fmt.Sprintf("invalid slug %q: use 1-63 lowercase letters, digits, or dashes, not starting or ending with a dash", slug)})
		return
	case models.IsReservedSlug(slug):
		writeJSON(w, http.StatusBadRequest, apiError{fmt.Sprintf("slug %q is reserved; choose another with --slug", slug)})
		return
	}

	p := &models.Project{
		ID:            ids.New("prj"),
		OwnerID:       CurrentUser(r.Context()).ID,
		Slug:          slug,
		Name:          name,
		DefaultBranch: "main",
	}
	err := h.store.CreateProject(r.Context(), p)
	if errors.Is(err, store.ErrAlreadyExists) {
		writeJSON(w, http.StatusConflict, apiError{fmt.Sprintf("slug %q is already taken; choose another with --slug", slug)})
		return
	}
	if err != nil {
		log.Printf("[api] create project %q: %v", slug, err)
		writeJSON(w, http.StatusInternalServerError, apiError{"failed to create project"})
		return
	}
	created, err := h.store.GetProjectByID(r.Context(), p.ID)
	if err != nil {
		log.Printf("[api] read created project %q: %v", slug, err)
		writeJSON(w, http.StatusInternalServerError, apiError{"internal error"})
		return
	}
	log.Printf("[api] %s created project %s", CurrentUser(r.Context()).Email, slug)
	writeJSON(w, http.StatusCreated, h.info(created))
}

// listProjects returns the caller's own projects.
func (h *handler) listProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := h.store.ListProjectsByOwner(r.Context(), CurrentUser(r.Context()).ID)
	if err != nil {
		log.Printf("[api] list projects: %v", err)
		writeJSON(w, http.StatusInternalServerError, apiError{"internal error"})
		return
	}
	out := make([]models.ProjectInfo, 0, len(projects))
	for _, p := range projects {
		out = append(out, h.info(p))
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) getProject(w http.ResponseWriter, r *http.Request) {
	if p := h.project(w, r); p != nil {
		writeJSON(w, http.StatusOK, h.info(p))
	}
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

// maxBodyBytes bounds public API request bodies; it leaves room for a full
// set of environment variables (maxEnvTotalBytes) plus JSON overhead.
const maxBodyBytes = 256 << 10

// decodeBody decodes an optional JSON body into v; an empty body is allowed.
func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(v)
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

	dep, err := queueDeployment(r.Context(), h.store, h.opts, p, commit.SHA, commit.Branch, models.TriggerManual)
	if err != nil {
		log.Printf("[api] %s: %v", p.Slug, err)
		writeJSON(w, http.StatusInternalServerError, apiError{"failed to queue deployment"})
		return
	}
	writeJSON(w, http.StatusAccepted, dep)
}

// maxListedDeployments bounds GET /api/projects/{slug}/deployments.
const maxListedDeployments = 50

// listDeployments returns the project's most recent deployments, newest
// first, without build logs.
func (h *handler) listDeployments(w http.ResponseWriter, r *http.Request) {
	p := h.project(w, r)
	if p == nil {
		return
	}
	deps, err := h.store.ListDeploymentsByProject(r.Context(), p.ID)
	if err != nil {
		log.Printf("[api] list deployments for %s: %v", p.Slug, err)
		writeJSON(w, http.StatusInternalServerError, apiError{"internal error"})
		return
	}
	if len(deps) > maxListedDeployments {
		deps = deps[:maxListedDeployments]
	}
	out := make([]*models.Deployment, 0, len(deps))
	for _, d := range deps {
		d.BuildLog = ""
		out = append(out, d)
	}
	writeJSON(w, http.StatusOK, out)
}

// getDeployment returns one deployment of the project, including its build log.
func (h *handler) getDeployment(w http.ResponseWriter, r *http.Request) {
	p := h.project(w, r)
	if p == nil {
		return
	}
	d, err := h.store.GetDeploymentByID(r.Context(), r.PathValue("id"))
	if err == nil && d.ProjectID != p.ID {
		err = store.ErrNotFound
	}
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("deployment %q not found in %s", r.PathValue("id"), p.Slug)})
		return
	}
	if err != nil {
		log.Printf("[api] get deployment: %v", err)
		writeJSON(w, http.StatusInternalServerError, apiError{"internal error"})
		return
	}
	writeJSON(w, http.StatusOK, d)
}
