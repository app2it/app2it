package api

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/appit-platform/appit/internal/ids"
	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

// overrideChecks queues a deployment that checks stopped again, past them. It
// covers that one deployment, needs a reason and is always audited (D95).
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
	dep := &models.Deployment{ID: ids.New("dep"), ProjectID: p.ID, CommitSHA: source.CommitSHA, Branch: source.Branch,
		Trigger: models.TriggerManual, Status: models.StatusQueued, Target: source.Target, ChecksOverride: reason}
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
func (h *handler) setProjectPublic(w http.ResponseWriter, r *http.Request) {
	if requireAdmin(w, r) == nil {
		return
	}
	var req models.ProjectPublicRequest
	if !decodeBody(w, r, &req) {
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if req.Allowed && reason == "" {
		writeJSON(w, http.StatusBadRequest, apiError{"allowing a public app needs a reason"})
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
	action := models.AuditProjectPublicRevoke
	if req.Allowed {
		action = models.AuditProjectPublicAllow
	} else {
		reason = ""
	}
	ev := auditEvent(r, action, "project", p.ID, map[string]string{"slug": p.Slug, "reason": strings.TrimSpace(req.Reason)})
	if err := h.store.SetProjectPublic(r.Context(), p.ID, req.Allowed, reason, ev); err != nil {
		internalError(w, "set project public", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
