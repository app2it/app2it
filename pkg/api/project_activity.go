package api

import (
	"net/http"
	"time"

	"github.com/app2it/app2it/pkg/models"
)

// maxProjectActivity bounds GET /api/projects/{slug}/activity.
const maxProjectActivity = 10

// activityDetail lists the audit detail keys a project viewer may see. The
// rest (client addresses, user IDs, hashes, preview hosts) stays in the
// administrators' audit log.
var activityDetail = []string{"commit", "deployment", "branch", "ref", "job", "repo", "keys", "team", "role", "package"}

// ProjectActivity is one entry of a project's recent activity.
type ProjectActivity struct {
	Action     string            `json:"action"`
	ActorEmail string            `json:"actor_email"`
	Time       time.Time         `json:"time"`
	Detail     map[string]string `json:"detail,omitempty"`
}

// projectActivity returns the project's latest audit events, newest first,
// for anyone who can view the project.
func (h *handler) projectActivity(w http.ResponseWriter, r *http.Request) {
	p := h.projectAs(w, r, models.RoleViewer)
	if p == nil {
		return
	}
	events, err := h.store.ListTargetAuditEvents(r.Context(), "project", p.ID, maxProjectActivity)
	if err != nil {
		internalError(w, "list project activity", err)
		return
	}
	out := make([]ProjectActivity, 0, len(events))
	for _, e := range events {
		item := ProjectActivity{Action: e.Action, ActorEmail: e.ActorEmail, Time: e.Time}
		for _, key := range activityDetail {
			if v := e.Detail[key]; v != "" {
				if item.Detail == nil {
					item.Detail = map[string]string{}
				}
				item.Detail[key] = v
			}
		}
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, out)
}
