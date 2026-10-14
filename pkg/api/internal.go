// Package api implements the control plane's HTTP handlers.
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"

	"github.com/appit-platform/appit/pkg/auth"
	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

var shaPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// NewInternalHandler returns the API called by other appit services, such as
// the git server's push notifications. When token is non-empty every request
// must present it in InternalTokenHeader.
func NewInternalHandler(st store.Store, token string, opts ...Option) http.Handler {
	h := &internalHandler{store: st, opts: buildOptions(opts)}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /internal/deploy", h.deploy)
	mux.HandleFunc("POST /internal/authorize", h.authorize)
	return RequireToken(token, mux)
}

type internalHandler struct {
	store store.Store
	opts  options
}

// deploy queues a deployment when a push updates the project's default branch
// and auto-deploy is on. Other pushes are acknowledged and ignored; preview
// environments are out of scope for V1.
func (h *internalHandler) deploy(w http.ResponseWriter, r *http.Request) {
	var ev models.PushEvent
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&ev); err != nil {
		writeJSON(w, http.StatusBadRequest, models.PushResult{Status: models.PushError, Message: "invalid push event"})
		return
	}
	if ev.ProjectSlug == "" || ev.Branch == "" || !shaPattern.MatchString(ev.CommitSHA) {
		writeJSON(w, http.StatusBadRequest, models.PushResult{Status: models.PushError, Message: "push event requires project_slug, branch, and a 40-character commit_sha"})
		return
	}

	ctx := r.Context()
	project, err := h.store.GetProjectBySlug(ctx, ev.ProjectSlug)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, models.PushResult{Status: models.PushError, Message: fmt.Sprintf("project %q is not registered", ev.ProjectSlug)})
		return
	}
	if err != nil {
		log.Printf("[api] look up project %q: %v", ev.ProjectSlug, err)
		writeJSON(w, http.StatusInternalServerError, models.PushResult{Status: models.PushError, Message: "internal error"})
		return
	}

	branch := defaultBranch(project)
	if ev.Branch != branch {
		writeJSON(w, http.StatusOK, models.PushResult{
			Status:  models.PushIgnored,
			Message: fmt.Sprintf("pushed %s; only %s is deployed", ev.Branch, branch),
		})
		return
	}
	if project.ManualDeploy {
		writeJSON(w, http.StatusOK, models.PushResult{
			Status:  models.PushIgnored,
			Message: fmt.Sprintf("auto-deploy is off; run `appit deploy %s` to deploy", shortSHA(ev.CommitSHA)),
		})
		return
	}

	dep, err := queueDeployment(ctx, h.store, h.opts, project, ev.CommitSHA, ev.Branch, models.TriggerPush)
	if err != nil {
		log.Printf("[api] %s: %v", project.Slug, err)
		writeJSON(w, http.StatusInternalServerError, models.PushResult{Status: models.PushError, Message: "failed to queue deployment"})
		return
	}
	writeJSON(w, http.StatusAccepted, models.PushResult{
		Status:       models.PushQueued,
		DeploymentID: dep.ID,
		Message:      fmt.Sprintf("deployment %s queued for %s@%s", dep.ID, dep.Branch, shortSHA(dep.CommitSHA)),
	})
}

// authorize tells the git server whether a token may read or push a
// repository. In V1 both require owning the project (or being an admin).
// Unknown projects and projects the user cannot access both return 404, so a
// push to an unregistered slug is rejected and never creates a repository.
func (h *internalHandler) authorize(w http.ResponseWriter, r *http.Request) {
	var req models.AuthorizeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, apiError{"invalid authorize request"})
		return
	}
	if req.Action != models.GitRead && req.Action != models.GitWrite {
		writeJSON(w, http.StatusBadRequest, apiError{fmt.Sprintf("unknown action %q", req.Action)})
		return
	}

	ctx := r.Context()
	user, _, err := auth.Authenticate(ctx, h.store, req.Token)
	if errors.Is(err, auth.ErrInvalidToken) {
		writeJSON(w, http.StatusUnauthorized, apiError{"invalid or revoked token"})
		return
	}
	if err != nil {
		log.Printf("[api] authorize: %v", err)
		writeJSON(w, http.StatusInternalServerError, apiError{"internal error"})
		return
	}

	project, err := h.store.GetProjectBySlug(ctx, req.Slug)
	if err == nil && !canAccess(user, project) {
		err = store.ErrNotFound
	}
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("project %q not found", req.Slug)})
		return
	}
	if err != nil {
		log.Printf("[api] authorize %s: %v", req.Slug, err)
		writeJSON(w, http.StatusInternalServerError, apiError{"internal error"})
		return
	}
	writeJSON(w, http.StatusOK, models.AuthorizeResponse{UserID: user.ID, Email: user.Email})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("[api] write response: %v", err)
	}
}
