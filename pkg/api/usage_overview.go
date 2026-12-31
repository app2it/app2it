package api

import (
	"net/http"

	"github.com/app2it/app2it/pkg/deployer"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/usage"
)

func (h *handler) adminUsage(w http.ResponseWriter, r *http.Request) {
	if requireAdmin(w, r) == nil {
		return
	}
	rng, err := usage.ParseRange(r.URL.Query().Get("range"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, apiError{err.Error()})
		return
	}
	projects, err := h.store.ListProjects(r.Context())
	if err != nil {
		internalError(w, "list projects", err)
		return
	}
	orgs, err := h.store.ListOrgs(r.Context())
	if err != nil {
		internalError(w, "list organizations", err)
		return
	}
	names := map[string]string{}
	for _, o := range orgs {
		names[o.ID] = o.Name
	}
	h.writeOverview(w, r, "admin", projects, names, rng, true)
}

func (h *handler) orgUsage(w http.ResponseWriter, r *http.Request) {
	org, _ := h.orgAs(w, r, true)
	if org == nil {
		return
	}
	rng, err := usage.ParseRange(r.URL.Query().Get("range"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, apiError{err.Error()})
		return
	}
	all, err := h.store.ListProjects(r.Context())
	if err != nil {
		internalError(w, "list projects", err)
		return
	}
	var projects []*models.Project
	for _, p := range all {
		if p.OrgID == org.ID {
			projects = append(projects, p)
		}
	}
	h.writeOverview(w, r, "org:"+org.ID, projects, map[string]string{org.ID: org.Name}, rng, false)
}

func (h *handler) writeOverview(w http.ResponseWriter, r *http.Request, scope string, projects []*models.Project, orgNames map[string]string, rng usage.Range, byOrg bool) {
	protectedIDs, err := h.store.ListAppProtectedProjects(r.Context())
	if err != nil {
		internalError(w, "list protected projects", err)
		return
	}
	protected := map[string]bool{}
	for _, id := range protectedIDs {
		protected[id] = true
	}
	req := usage.OverviewRequest{Scope: scope, Range: rng, ByOrg: byOrg}
	for _, p := range projects {
		if p.IsPage() {
			continue // it has no function to measure
		}
		req.Projects = append(req.Projects, usage.OverviewProject{ID: p.ID, Slug: p.Slug, Name: p.Name, OrgID: p.OrgID,
			OrgName: orgNames[p.OrgID], Function: deployer.FunctionName(p.ID), Protected: protected[p.ID]})
	}
	ov, err := h.opts.usage.Overview(r.Context(), req)
	if err != nil {
		internalError(w, "usage overview", err)
		return
	}
	writeJSON(w, http.StatusOK, ov)
}
