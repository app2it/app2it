package api

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/app2it/app2it/internal/ids"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

func (h *handler) listPreviews(w http.ResponseWriter, r *http.Request) {
	p := h.appAs(w, r, models.RoleViewer)
	if p == nil {
		return
	}
	previews, err := h.store.ListPreviews(r.Context(), p.ID)
	if err != nil {
		internalError(w, "list previews", err)
		return
	}
	out := make([]models.PreviewInfo, 0, len(previews))
	for _, pv := range previews {
		out = append(out, models.PreviewInfo{Preview: pv, Host: h.opts.hostURL(pv.Label)})
	}
	writeJSON(w, http.StatusOK, out)
}

// previewLink signs a time-limited link to a branch preview or the next host.
// Links are audited: they grant access to unreleased code.
func (h *handler) previewLink(w http.ResponseWriter, r *http.Request) {
	p := h.appAs(w, r, models.RoleViewer)
	if p == nil {
		return
	}
	var req models.PreviewLinkRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if h.opts.links == nil {
		writeJSON(w, http.StatusNotImplemented, apiError{"private links need CloudFront routing, which this installation does not use"})
		return
	}
	policy, err := h.store.GetAppAuthPolicy(r.Context(), p.ID)
	if err != nil {
		internalError(w, "get app auth policy", err)
		return
	}
	if policy.Protected {
		// The edge no longer accepts share links on these hosts.
		writeJSON(w, http.StatusConflict, apiError{p.Slug + " uses app2it sign-in: its next and preview hosts admit the people granted access, so share links are not available"})
		return
	}
	ttl := time.Duration(req.TTLSeconds) * time.Second
	if req.TTLSeconds == 0 {
		ttl = 24 * time.Hour
	}
	if ttl < time.Minute || ttl > 7*24*time.Hour {
		writeJSON(w, http.StatusBadRequest, apiError{"link lifetime must be between 1 minute and 7 days"})
		return
	}
	label := models.NextLabel(p.Slug)
	if !req.Next {
		if req.Branch == "" {
			writeJSON(w, http.StatusBadRequest, apiError{"name a branch, or ask for the next release"})
			return
		}
		pv, err := h.store.GetPreview(r.Context(), p.ID, req.Branch)
		if errors.Is(err, store.ErrNotFound) {
			writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("%s has no preview; push the branch first", req.Branch)})
			return
		}
		if err != nil {
			internalError(w, "get preview", err)
			return
		}
		label = pv.Label
	}
	link, err := h.opts.links.SignedURL(r.Context(), label, req.Path, ttl)
	if err != nil {
		internalError(w, "sign preview link", err)
		return
	}
	expires := time.Now().Add(ttl).UTC().Truncate(time.Second)
	h.record(r, models.AuditPreviewLink, "project", p.ID,
		map[string]string{"slug": p.Slug, "host": label, "expires": expires.Format(time.RFC3339)})
	writeJSON(w, http.StatusOK, models.PreviewLink{URL: link, Expires: expires})
}

// removePreview asks the reaper to tear a branch's preview down.
func (h *handler) removePreview(w http.ResponseWriter, r *http.Request) {
	p := h.appAs(w, r, models.RoleBuilder)
	if p == nil {
		return
	}
	branch := r.URL.Query().Get("branch")
	err := h.store.RequestPreviewRemoval(r.Context(), p.ID, branch)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("%q has no preview", branch)})
		return
	}
	if err != nil {
		internalError(w, "remove preview", err)
		return
	}
	h.record(r, models.AuditPreviewRemove, "project", p.ID, map[string]string{"slug": p.Slug, "branch": branch})
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "removing"})
}

// promote moves live traffic to the release waiting at the next host: the
// exact revision that was tested there, without rebuilding.
func (h *handler) promote(w http.ResponseWriter, r *http.Request) {
	p := h.appAs(w, r, models.RoleBuilder)
	if p == nil || disabled(w, p) {
		return
	}
	deps, err := h.store.ListDeploymentsByProject(r.Context(), p.ID)
	if err != nil {
		internalError(w, "list deployments", err)
		return
	}
	next, live := latestReady(deps, func(d *models.Deployment) bool { return d.Target == models.TargetNext }),
		latestReady(deps, (*models.Deployment).Live)
	switch {
	case next == nil || next.RevisionID == "":
		writeJSON(w, http.StatusConflict, apiError{"nothing is waiting to be promoted; deploy with `app2it deploy --no-traffic` first"})
		return
	case live != nil && live.RevisionID == next.RevisionID:
		writeJSON(w, http.StatusConflict, apiError{fmt.Sprintf("%s is already live", next.ID)})
		return
	}
	dep := &models.Deployment{ID: ids.New("dep"), ProjectID: p.ID, CommitSHA: next.CommitSHA, Branch: next.Branch,
		Trigger: models.TriggerPromote, Status: models.StatusQueued, Target: models.TargetLive, SourceDeploymentID: next.ID,
		TriggeredBy: CurrentUser(r.Context()).ID}
	if err := h.store.CreateDeployment(r.Context(), dep); err != nil {
		internalError(w, "queue promote", err)
		return
	}
	log.Printf("[api] queued promote %s of %s (%s)", dep.ID, p.Slug, next.ID)
	if h.opts.onQueued != nil {
		h.opts.onQueued()
	}
	h.record(r, models.AuditDeployPromote, "project", p.ID,
		map[string]string{"slug": p.Slug, "deployment": dep.ID, "source": next.ID, "commit": next.CommitSHA})
	writeJSON(w, http.StatusAccepted, dep)
}

// latestReady is the most recently completed READY deployment matching keep.
func latestReady(deps []*models.Deployment, keep func(*models.Deployment) bool) *models.Deployment {
	var latest *models.Deployment
	for _, d := range deps {
		if d.Status == models.StatusReady && d.CompletedAt != nil && keep(d) && (latest == nil || d.CompletedAt.After(*latest.CompletedAt)) {
			latest = d
		}
	}
	return latest
}
