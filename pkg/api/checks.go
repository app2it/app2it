package api

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/app2it/app2it/internal/ids"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

// overrideChecks queues a deployment that checks stopped again, past them. It
// covers that one deployment, needs a reason and is always audited.
func (h *handler) overrideChecks(w http.ResponseWriter, r *http.Request) {
	if requireAdmin(w, r) == nil {
		return
	}
	var req models.OverrideChecksRequest
	if !decodeBody(w, r, &req) {
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		writeJSON(w, http.StatusBadRequest, apiError{"overriding checks needs a reason"})
		return
	}
	slug := r.PathValue("slug")
	p, err := h.store.GetProjectBySlug(r.Context(), slug)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("project %q not found", slug)})
		return
	}
	if err != nil {
		internalError(w, "look up project", err)
		return
	}
	if p.IsPage() {
		writeJSON(w, http.StatusConflict, apiError{fmt.Sprintf("%s is a page, and a refused file isn't kept, so there is nothing to override; publish a corrected file", p.Slug)})
		return
	}
	if disabled(w, p) {
		return
	}
	source, err := h.store.GetDeploymentByID(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) || (err == nil && source.ProjectID != p.ID) {
		writeJSON(w, http.StatusNotFound, apiError{"deployment not found in this project"})
		return
	}
	if err != nil {
		internalError(w, "look up deployment", err)
		return
	}
	if source.Status != models.StatusChecksFailed {
		writeJSON(w, http.StatusConflict, apiError{"only a deployment stopped by checks can be overridden"})
		return
	}
	if source.Target == models.TargetPreview {
		_, err := h.store.GetPreview(r.Context(), p.ID, source.Branch)
		if errors.Is(err, store.ErrNotFound) {
			writeJSON(w, http.StatusConflict, apiError{fmt.Sprintf("the preview of %s was removed; push the branch again", source.Branch)})
			return
		}
		if err != nil {
			internalError(w, "look up preview", err)
			return
		}
	}
	dep := &models.Deployment{ID: ids.New("dep"), ProjectID: p.ID, CommitSHA: source.CommitSHA, Branch: source.Branch,
		Trigger: models.TriggerManual, Status: models.StatusQueued, Target: source.Target, ChecksOverride: reason,
		TriggeredBy: CurrentUser(r.Context()).ID}
	if err := h.store.CreateDeployment(r.Context(), dep); err != nil {
		internalError(w, "queue override", err)
		return
	}
	recordAction(h.store, auditEvent(r, models.AuditDeployChecksOverridden, "project", p.ID,
		map[string]string{"slug": p.Slug, "deployment": dep.ID, "source": source.ID, "commit": source.CommitSHA, "reason": reason}))
	log.Printf("[api] checks overridden on %s for %s", source.ID, p.Slug)
	if h.opts.onQueued != nil {
		h.opts.onQueued()
	}
	writeJSON(w, http.StatusAccepted, dep)
}

// setProjectPublic grants or revokes the exemption from the sign-in check.
// Granting one the owner asked for also turns the app's sign-in off.
func (h *handler) setProjectPublic(w http.ResponseWriter, r *http.Request) {
	if requireAdmin(w, r) == nil {
		return
	}
	var req models.ProjectPublicRequest
	if !decodeBody(w, r, &req) {
		return
	}
	reason := strings.TrimSpace(req.Reason)
	slug := r.PathValue("slug")
	p, err := h.store.GetProjectBySlug(r.Context(), slug)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("project %q not found", slug)})
		return
	}
	if err != nil {
		internalError(w, "look up project", err)
		return
	}
	requested := p.PublicRequest
	if req.Allowed && reason == "" {
		reason = requested
	}
	if req.Allowed && reason == "" {
		writeJSON(w, http.StatusBadRequest, apiError{"allowing a public app needs a reason"})
		return
	}
	action := models.AuditProjectPublicRevoke
	detail := map[string]string{"slug": p.Slug, "reason": reason}
	switch {
	case req.Allowed:
		action = models.AuditProjectPublicAllow
	case requested != "" && !p.PublicAllowed:
		action = models.AuditProjectPublicDecline
	}
	if !req.Allowed {
		reason = ""
	}
	ev := auditEvent(r, action, "project", p.ID, detail)
	if err := h.store.SetProjectPublic(r.Context(), p.ID, req.Allowed, reason, ev); err != nil {
		internalError(w, "set project public", err)
		return
	}
	if req.Allowed && requested != "" && !h.applyAppAuth(w, r, p, false) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
