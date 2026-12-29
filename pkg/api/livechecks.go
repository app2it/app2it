package api

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/app2it/app2it/pkg/models"
)

// WithLiveChecks says that this installation checks live apps' packages daily.
func WithLiveChecks() Option { return func(o *options) { o.liveChecks = true } }

// liveChecks returns the daily check of each project that has a live app, by
// project ID. It is empty when the installation doesn't check packages.
func (h *handler) liveChecks(ctx context.Context) (map[string]models.LiveCheckView, error) {
	if !h.opts.liveChecks {
		return nil, nil
	}
	releases, err := h.store.ListLiveReleases(ctx)
	if err != nil {
		return nil, err
	}
	list, err := h.store.ListLiveChecks(ctx)
	if err != nil {
		return nil, err
	}
	byProject := make(map[string]*models.LiveCheck, len(list))
	for _, c := range list {
		byProject[c.ProjectID] = c
	}
	now := time.Now()
	out := make(map[string]models.LiveCheckView, len(releases))
	for _, r := range releases {
		out[r.ProjectID] = models.ViewLiveCheck(byProject[r.ProjectID], r.DeploymentID, now)
	}
	return out, nil
}

// projectChecks is GET /api/projects/{slug}/checks: the daily check of the
// live app's packages.
func (h *handler) projectChecks(w http.ResponseWriter, r *http.Request) {
	p := h.projectAs(w, r, models.RoleViewer)
	if p == nil {
		return
	}
	if !h.opts.liveChecks {
		writeJSON(w, http.StatusOK, models.LiveCheckView{Status: models.LiveCheckOff})
		return
	}
	views, err := h.liveChecks(r.Context())
	if err != nil {
		internalError(w, "list live checks", err)
		return
	}
	v, ok := views[p.ID]
	if !ok {
		v.Status = models.LiveCheckNotLive
	}
	writeJSON(w, http.StatusOK, v)
}

// maxAttentionFindings bounds one app's entries in the inventory's list.
const maxAttentionFindings = 3

func liveCheckAttention(v models.LiveCheckView) []string {
	const day = "January 2"
	var out []string
	for i, f := range v.Findings {
		if i == maxAttentionFindings {
			out = append(out, fmt.Sprintf("%d more packages with serious problems", len(v.Findings)-i))
			break
		}
		problem := "has a critical vulnerability"
		if f.Severity == "malicious" {
			problem = "is a known malicious package"
		}
		out = append(out, fmt.Sprintf("%s %s %s (%s), found %s", f.Package, f.Version, problem, f.Rule, f.FoundAt.UTC().Format(day)))
	}
	if v.OverdueSince != nil {
		out = append(out, "packages not checked since "+v.OverdueSince.UTC().Format(day))
	}
	return out
}
