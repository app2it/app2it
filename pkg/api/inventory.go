package api

import (
	"context"
	"log"
	"net/http"
	"sort"
	"time"

	"github.com/app2it/app2it/pkg/models"
)

// inventoryPeopleDays is how far back the inventory counts people. Visits are
// kept 35 days, so 30 is always fully covered.
const inventoryPeopleDays = 30

// adminApps is GET /api/admin/apps: one row per project, joining what the
// platform already knows about each app (owner, sign-in, people, deploys and
// checks). It makes no claim about what data an app touches.
func (h *handler) adminApps(w http.ResponseWriter, r *http.Request) {
	if requireAdmin(w, r) == nil {
		return
	}
	ctx := r.Context()
	projects, err := h.store.ListProjects(ctx)
	if err != nil {
		internalError(w, "list projects", err)
		return
	}
	users, err := h.usersByID(ctx)
	if err != nil {
		internalError(w, "list users", err)
		return
	}
	orgs, err := h.store.ListOrgs(ctx)
	if err != nil {
		internalError(w, "list organizations", err)
		return
	}
	orgByID := make(map[string]*models.Organization, len(orgs))
	for _, o := range orgs {
		orgByID[o.ID] = o
	}
	protectedIDs, err := h.store.ListAppProtectedProjects(ctx)
	if err != nil {
		internalError(w, "list protected projects", err)
		return
	}
	protected := make(map[string]bool, len(protectedIDs))
	for _, id := range protectedIDs {
		protected[id] = true
	}

	live, err := h.liveChecks(ctx)
	if err != nil {
		internalError(w, "list live checks", err)
		return
	}

	to := time.Now().UTC()
	from := to.AddDate(0, 0, -inventoryPeopleDays)
	out := models.AppInventory{PeopleDays: inventoryPeopleDays, Apps: make([]models.AppInventoryItem, 0, len(projects))}
	for _, p := range projects {
		item := models.AppInventoryItem{Slug: p.Slug, Name: p.Name, OrgID: p.OrgID, Protected: protected[p.ID],
			PublicAllowed: p.PublicAllowed, PublicRequest: p.PublicRequest, GitHubRepo: p.GitHubRepo, GitHubConfirmed: p.GitHubConfirmed,
			Maintenance: p.Maintenance, Disabled: p.Disabled, CreatedAt: p.CreatedAt}
		if o := orgByID[p.OrgID]; o != nil {
			item.OrgSlug, item.OrgName = o.Slug, o.Name
		}
		ap := adminProject(p, users)
		item.OwnerEmail, item.OwnerStatus, item.NeedsOwner = ap.OwnerEmail, ap.OwnerStatus, ap.NeedsOwner
		h.inventoryDeployments(ctx, p.ID, &item)
		if n, err := h.store.AppVisitDistinct(ctx, []string{p.ID}, from, to); err != nil {
			log.Printf("[api] inventory: count people for %s: %v", p.Slug, err)
		} else {
			item.People = &n
		}
		if v, ok := live[p.ID]; ok {
			item.Packages = &v
		}
		item.Attention = inventoryAttention(item)
		out.Apps = append(out.Apps, item)
	}
	sort.SliceStable(out.Apps, func(i, j int) bool {
		a, b := out.Apps[i], out.Apps[j]
		if (len(a.Attention) > 0) != (len(b.Attention) > 0) {
			return len(a.Attention) > 0
		}
		return a.Slug < b.Slug
	})
	writeJSON(w, http.StatusOK, out)
}

// inventoryDeployments fills the newest deployment, the live address and the
// newest check results, from deployments listed newest first.
func (h *handler) inventoryDeployments(ctx context.Context, projectID string, item *models.AppInventoryItem) {
	deps, err := h.store.ListDeploymentsByProject(ctx, projectID)
	if err != nil {
		log.Printf("[api] inventory: list deployments for %s: %v", projectID, err)
		return
	}
	for i, d := range deps {
		if i == 0 {
			item.Latest = &models.DeploymentSummary{ID: d.ID, Status: d.Status, CommitSHA: d.CommitSHA, Branch: d.Branch,
				Target: d.Target, CreatedAt: d.CreatedAt}
		}
		if item.LiveURL == "" && d.Status == models.StatusReady && d.Live() && d.DeployedURL != "" {
			item.LiveURL = d.DeployedURL
			item.LiveSince = d.CompletedAt
		}
		if item.ChecksDeployment == "" && len(d.Checks) > 0 {
			item.ChecksDeployment = d.ID
			item.Checks = d.Checks
		}
	}
}

// inventoryAttention lists what an admin should look at, in plain words.
func inventoryAttention(item models.AppInventoryItem) []string {
	out := []string{} // never null in JSON: the console counts it
	if item.NeedsOwner {
		out = append(out, "needs an owner")
	}
	if item.PublicRequest != "" {
		out = append(out, "asks to be public: "+item.PublicRequest)
	}
	if m := item.Maintenance; m != nil && m.BackAt != nil && m.BackAt.Before(time.Now()) {
		out = append(out, "in maintenance past the time given")
	}
	if item.LiveURL != "" && !item.Protected && !item.PublicAllowed && item.Disabled == nil {
		out = append(out, "live without sign-in")
	}
	if item.GitHubRepo != "" && !item.GitHubConfirmed {
		out = append(out, "GitHub repository "+item.GitHubRepo+" hasn't named this project")
	}
	if item.Packages != nil {
		out = append(out, liveCheckAttention(*item.Packages)...)
	}
	for _, c := range item.Checks {
		// The daily check says more, and is newer, about the same release.
		if v := item.Packages; c.Check == models.CheckDependencies && v != nil && v.DeploymentID == item.ChecksDeployment &&
			(v.Status == models.CheckPassed || v.Status == models.CheckFailed) {
			continue
		}
		switch c.Result {
		case models.CheckFailed, models.CheckBlocked:
			out = append(out, "failed check: "+c.Check)
		case models.CheckNotRun:
			out = append(out, "check not run: "+c.Check)
		}
	}
	if item.Latest != nil && (item.Latest.Status == models.StatusFailed || item.Latest.Status == models.StatusChecksFailed) {
		out = append(out, "latest deployment "+string(item.Latest.Status))
	}
	return out
}
