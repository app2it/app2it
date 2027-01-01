package api

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

// DeleteProjectRequest is the optional body of DELETE /api/projects/{slug}.
type DeleteProjectRequest struct {
	Reason string `json:"reason,omitempty"`
}

// deleteProject turns a project into a tombstone: pushes and
// deploys stop at once, and the teardown loop removes its resources and then
// frees its slug.
// The caller must own the project (or be a platform or organization admin)
// and confirm with ?confirm=<slug>. A project with a database is refused:
// destroying data is always its own step (`app2it db destroy`).
func (h *handler) deleteProject(w http.ResponseWriter, r *http.Request) {
	p := h.projectAs(w, r, models.RoleOwner)
	if p == nil {
		return
	}
	if r.URL.Query().Get("confirm") != p.Slug {
		writeJSON(w, http.StatusBadRequest, apiError{fmt.Sprintf("this deletes %s, its deployments, previews, jobs, environment variables and code; confirm with confirm=%s", p.Slug, p.Slug)})
		return
	}
	var req DeleteProjectRequest
	if !decodeBody(w, r, &req) {
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if len(reason) > 500 {
		writeJSON(w, http.StatusBadRequest, apiError{"the reason is limited to 500 characters"})
		return
	}
	ev := auditEvent(r, models.AuditProjectDelete, "project", p.ID, map[string]string{"reason": reason})
	tomb, err := h.store.SoftDeleteProject(r.Context(), p.ID, CurrentUser(r.Context()).ID, reason, actsAsAdmin(r), ev)
	switch {
	case errors.Is(err, store.ErrDisabledByAdmin):
		writeJSON(w, http.StatusForbidden, apiError{fmt.Sprintf("a platform admin disabled %s, so only a platform admin can delete it", p.Slug)})
		return
	case errors.Is(err, store.ErrHasDatabase):
		writeJSON(w, http.StatusConflict, apiError{fmt.Sprintf("%s still has a database; delete it first with `app2it db destroy --project %s --confirm %s` (`app2it projects export %s` takes a copy)", p.Slug, p.Slug, p.Slug, p.Slug)})
		return
	case errors.Is(err, store.ErrNotFound):
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("project %q not found", p.Slug)})
		return
	case err != nil:
		internalError(w, "delete project", err)
		return
	}
	log.Printf("[api] %s deleted project %s (%s)", CurrentUser(r.Context()).ID, p.Slug, p.ID)
	writeJSON(w, http.StatusAccepted, tomb)
}
