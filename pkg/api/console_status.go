package api

import (
	"net/http"
	"sort"
	"time"

	"github.com/app2it/app2it/pkg/health"
	"github.com/app2it/app2it/pkg/models"
)

// InstallationCapabilities reports which optional subsystems this process
// can actually perform. False means the corresponding operation is refused.
type InstallationCapabilities struct {
	Databases    bool `json:"databases"`
	GitHub       bool `json:"github"`
	PreviewLinks bool `json:"preview_links"`
	// Pages is whether single pages can be published. PublicNeedsReason is
	// whether a public one needs a reason and an admin's approval.
	Pages             bool `json:"pages"`
	PublicNeedsReason bool `json:"public_needs_reason"`
	Jobs              bool `json:"jobs"`
	RuntimeHistory    bool `json:"runtime_history"`
}

func (o options) capabilities() InstallationCapabilities {
	return InstallationCapabilities{
		Databases:         o.databases != nil,
		GitHub:            o.github != nil,
		PreviewLinks:      o.links != nil,
		Pages:             o.pages != nil,
		PublicNeedsReason: o.signInRequired,
		Jobs:              o.jobs != nil,
		RuntimeHistory:    o.history != nil,
	}
}

func (h *handler) capabilities(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.opts.capabilities())
}

type platformStatus struct {
	CheckedAt time.Time `json:"checked_at"`
	InstallationCapabilities
	Components []health.Observation `json:"components"`
	Ready      bool                 `json:"ready"`
}

func (h *handler) adminStatus(w http.ResponseWriter, r *http.Request) {
	if requireAdmin(w, r) == nil {
		return
	}
	h.writeStatus(w)
}

func (h *handler) writeStatus(w http.ResponseWriter) {
	status := platformStatus{CheckedAt: time.Now().UTC(), InstallationCapabilities: h.opts.capabilities(), Components: []health.Observation{}}
	if h.opts.health != nil {
		status.Components = h.opts.health.Snapshot()
		status.Ready = len(status.Components) > 0
		for _, c := range status.Components {
			if c.State != health.Healthy {
				status.Ready = false
			}
		}
	}
	writeJSON(w, http.StatusOK, status)
}

// activityDeployment is one deployment in the cross-project queue or failure
// list. Build logs are omitted; they stay on the deployment endpoint.
type activityDeployment struct {
	models.Deployment
	ProjectSlug string `json:"project_slug"`
}

type adminActivity struct {
	Queue    []activityDeployment `json:"queue"`
	Failures []activityDeployment `json:"failures"`
}

const maxActivityRows = 50

func (h *handler) adminActivity(w http.ResponseWriter, r *http.Request) {
	if requireAdmin(w, r) == nil {
		return
	}
	projects, err := h.store.ListProjects(r.Context())
	if err != nil {
		internalError(w, "list projects", err)
		return
	}
	queue := []activityDeployment{}
	failures := []activityDeployment{}
	for _, p := range projects {
		deps, err := h.store.ListDeploymentsByProject(r.Context(), p.ID)
		if err != nil {
			internalError(w, "list deployments", err)
			return
		}
		h.waitReasons(r.Context(), deps)
		for _, d := range deps {
			d.BuildLog = ""
			item := activityDeployment{Deployment: *d, ProjectSlug: p.Slug}
			switch d.Status {
			case models.StatusQueued, models.StatusBuilding, models.StatusDeploying:
				queue = append(queue, item)
			case models.StatusFailed, models.StatusChecksFailed:
				failures = append(failures, item)
			}
		}
	}
	sort.Slice(queue, func(i, j int) bool { return activityNewer(queue[i], queue[j]) })
	sort.Slice(failures, func(i, j int) bool { return activityNewer(failures[i], failures[j]) })
	if len(queue) > maxActivityRows {
		queue = queue[:maxActivityRows]
	}
	if len(failures) > maxActivityRows {
		failures = failures[:maxActivityRows]
	}
	writeJSON(w, http.StatusOK, adminActivity{Queue: queue, Failures: failures})
}

func activityNewer(a, b activityDeployment) bool {
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.After(b.CreatedAt)
	}
	return a.ID > b.ID
}
