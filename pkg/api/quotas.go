package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"

	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

// Quotas (DECISIONS.md D67-D72, D78, D80, D81). Platform admins edit the
// installation defaults and each organization's ceilings; organization
// owners set lower limits and per-member project limits within them.

// quotaDenied is the body of a 409 for an admission over a limit.
type quotaDenied struct {
	Error string             `json:"error"`
	Quota *models.QuotaError `json:"quota"`
}

// writeQuotaError writes a 409 and reports true when err is a quota denial.
func writeQuotaError(w http.ResponseWriter, err error) bool {
	var qe *models.QuotaError
	if !errors.As(err, &qe) {
		return false
	}
	writeJSON(w, http.StatusConflict, quotaDenied{Error: qe.Error() + "; ask an organization owner or platform admin to raise the limit", Quota: qe})
	return true
}

// OrgQuotaInfo is an organization's quota view.
type OrgQuotaInfo struct {
	Org       OrgInfo               `json:"org"`
	Ceilings  models.QuotaValues    `json:"ceilings"`  // governing ceiling per kind
	Limits    models.QuotaOverrides `json:"limits"`    // owner settings; null inherits the ceiling
	Effective models.QuotaValues    `json:"effective"` // what is enforced
	// CeilingOverrides are the admin's organization-specific ceilings (null
	// inherits the installation default); shown to platform admins only.
	CeilingOverrides *models.QuotaOverrides `json:"ceiling_overrides,omitempty"`
	Usage            QuotaUsageInfo         `json:"usage"`
	Members          []MemberQuotaInfo      `json:"members"`
	CanSetCeilings   bool                   `json:"can_set_ceilings"`
}

// QuotaUsageInfo is current usage in an organization.
type QuotaUsageInfo struct {
	Projects     int `json:"projects"`
	ActiveBuilds int `json:"active_builds"`
}

// MemberQuotaInfo is one member's owned projects and limit.
type MemberQuotaInfo struct {
	Email       string `json:"email"`
	Owned       int    `json:"owned"`
	Limit       int    `json:"limit"`
	MemberLimit *int   `json:"member_limit"` // their own limit, when set
}

func (h *handler) orgQuotaInfo(ctx context.Context, org *models.Organization, role string, admin bool) (*OrgQuotaInfo, error) {
	defaults, err := h.store.GetQuotaDefaults(ctx)
	if err != nil {
		return nil, err
	}
	q, err := h.store.GetOrgQuota(ctx, org.ID)
	if err != nil {
		return nil, err
	}
	usage, err := h.store.GetQuotaUsage(ctx, org.ID)
	if err != nil {
		return nil, err
	}
	overrides, err := h.store.ListMemberQuotas(ctx, org.ID)
	if err != nil {
		return nil, err
	}
	members, err := h.store.ListOrgMembers(ctx, org.ID)
	if err != nil {
		return nil, err
	}
	info := &OrgQuotaInfo{
		Org:            OrgInfo{Organization: *org, Role: role},
		Limits:         q.Limits,
		Effective:      q.EffectiveValues(defaults),
		Usage:          QuotaUsageInfo{Projects: usage.Projects, ActiveBuilds: usage.ActiveBuilds},
		Members:        []MemberQuotaInfo{},
		CanSetCeilings: admin,
	}
	for _, k := range models.QuotaKinds {
		setValue(&info.Ceilings, k, q.Ceiling(defaults, k))
	}
	if admin {
		c := q.Ceilings
		info.CeilingOverrides = &c
	}
	byUser := map[string]*models.MemberQuota{}
	for _, m := range overrides {
		byUser[m.UserID] = m
	}
	for _, m := range members {
		u, err := h.store.GetUserByID(ctx, m.UserID)
		if err != nil || u.IsService {
			continue // service accounts own no projects
		}
		mi := MemberQuotaInfo{Email: u.Email, Owned: usage.OwnedByUser[m.UserID], Limit: q.UserEffective(defaults, byUser[m.UserID])}
		if o := byUser[m.UserID]; o != nil {
			n := o.Projects
			mi.MemberLimit = &n
		}
		info.Members = append(info.Members, mi)
	}
	sort.Slice(info.Members, func(i, j int) bool { return info.Members[i].Email < info.Members[j].Email })
	return info, nil
}

func setValue(v *models.QuotaValues, k models.QuotaKind, n int) {
	switch k {
	case models.QuotaOrgProjects:
		v.OrgProjects = n
	case models.QuotaUserProjects:
		v.UserProjects = n
	case models.QuotaOrgBuilds:
		v.OrgBuilds = n
	default:
		v.ProjectBuilds = n
	}
}

// getOrgQuota shows an organization's limits and usage to its owners and to
// platform admins.
func (h *handler) getOrgQuota(w http.ResponseWriter, r *http.Request) {
	org, role := h.orgAs(w, r, true)
	if org == nil {
		return
	}
	info, err := h.orgQuotaInfo(r.Context(), org, role, CurrentUser(r.Context()).IsAdmin)
	if err != nil {
		internalError(w, "read quota", err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// setOrgQuotaRequest replaces the organization's limits and, for platform
// admins, its ceilings. A null value inherits.
type setOrgQuotaRequest struct {
	Limits   models.QuotaOverrides  `json:"limits"`
	Ceilings *models.QuotaOverrides `json:"ceilings"`
}

func (h *handler) setOrgQuota(w http.ResponseWriter, r *http.Request) {
	org, role := h.orgAs(w, r, true)
	if org == nil {
		return
	}
	admin := CurrentUser(r.Context()).IsAdmin
	var req setOrgQuotaRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.Ceilings != nil && !admin {
		writeJSON(w, http.StatusForbidden, apiError{"only a platform admin can change ceilings; set limits within them"})
		return
	}
	if err := req.Limits.Check(); err != nil {
		writeJSON(w, http.StatusBadRequest, apiError{err.Error()})
		return
	}
	defaults, err := h.store.GetQuotaDefaults(r.Context())
	if err != nil {
		internalError(w, "read quota defaults", err)
		return
	}
	q, err := h.store.GetOrgQuota(r.Context(), org.ID)
	if err != nil {
		internalError(w, "read quota", err)
		return
	}
	if req.Ceilings != nil {
		if err := req.Ceilings.Check(); err != nil {
			writeJSON(w, http.StatusBadRequest, apiError{err.Error()})
			return
		}
		q.Ceilings = *req.Ceilings
	}
	// A limit above its ceiling would silently not apply; say so instead (D69).
	for _, k := range models.QuotaKinds {
		if v := req.Limits.Get(k); v != nil && !within(*v, q.Ceiling(defaults, k)) {
			writeJSON(w, http.StatusBadRequest, apiError{fmt.Sprintf("%s limit %s is above its ceiling %s", k, quotaText(*v), quotaText(q.Ceiling(defaults, k)))})
			return
		}
	}
	q.Limits = req.Limits
	ev := auditEvent(r, models.AuditQuotaOrg, "org", org.ID, quotaDetail(org.Slug, q))
	if err := h.store.SetOrgQuota(r.Context(), q, ev); err != nil {
		internalError(w, "set quota", err)
		return
	}
	info, err := h.orgQuotaInfo(r.Context(), org, role, admin)
	if err != nil {
		internalError(w, "read quota", err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// within reports whether limit v does not exceed ceiling c.
func within(v, c int) bool {
	return c == models.Unlimited || (v != models.Unlimited && v <= c)
}

func quotaText(v int) string {
	if v == models.Unlimited {
		return "unlimited"
	}
	return strconv.Itoa(v)
}

func quotaDetail(orgSlug string, q *models.OrgQuota) map[string]string {
	d := map[string]string{"org": orgSlug}
	for _, k := range models.QuotaKinds {
		if v := q.Ceilings.Get(k); v != nil {
			d["ceiling_"+string(k)] = quotaText(*v)
		}
		if v := q.Limits.Get(k); v != nil {
			d["limit_"+string(k)] = quotaText(*v)
		}
	}
	return d
}

type memberQuotaRequest struct {
	Projects *int `json:"projects"`
}

// setMemberQuota sets (PUT) or clears (DELETE) one member's owned-project
// limit in the organization (D80).
func (h *handler) setMemberQuota(clear bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		org, role := h.orgAs(w, r, true)
		if org == nil {
			return
		}
		u := h.targetUser(w, r)
		if u == nil {
			return
		}
		memberRole, err := h.orgRole(r.Context(), u, org.ID)
		if err != nil {
			internalError(w, "look up membership", err)
			return
		}
		if memberRole == "" {
			writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("%s is not a member of %s", u.Email, org.Slug)})
			return
		}
		var projects *int
		if !clear {
			var req memberQuotaRequest
			if !decodeBody(w, r, &req) {
				return
			}
			if req.Projects == nil {
				writeJSON(w, http.StatusBadRequest, apiError{"projects is required"})
				return
			}
			if err := models.QuotaUserProjects.CheckValue(*req.Projects); err != nil {
				writeJSON(w, http.StatusBadRequest, apiError{err.Error()})
				return
			}
			defaults, err := h.store.GetQuotaDefaults(r.Context())
			if err != nil {
				internalError(w, "read quota defaults", err)
				return
			}
			q, err := h.store.GetOrgQuota(r.Context(), org.ID)
			if err != nil {
				internalError(w, "read quota", err)
				return
			}
			if c := q.Ceiling(defaults, models.QuotaUserProjects); !within(*req.Projects, c) {
				writeJSON(w, http.StatusBadRequest, apiError{fmt.Sprintf("%d is above the per-user ceiling %d; a platform admin can raise the ceiling", *req.Projects, c)})
				return
			}
			projects = req.Projects
		}
		detail := map[string]string{"org": org.Slug, "email": u.Email, "projects": "inherit"}
		if projects != nil {
			detail["projects"] = strconv.Itoa(*projects)
		}
		ev := auditEvent(r, models.AuditQuotaMember, "user", u.ID, detail)
		if err := h.store.SetMemberQuota(r.Context(), org.ID, u.ID, projects, ev); errors.Is(err, store.ErrNotFound) {
			writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("user %q is deleted", u.Email)})
			return
		} else if err != nil {
			internalError(w, "set member quota", err)
			return
		}
		info, err := h.orgQuotaInfo(r.Context(), org, role, CurrentUser(r.Context()).IsAdmin)
		if err != nil {
			internalError(w, "read quota", err)
			return
		}
		writeJSON(w, http.StatusOK, info)
	}
}

// AdminQuotas is the platform admin's view of every organization.
type AdminQuotas struct {
	Defaults models.QuotaValues `json:"defaults"`
	Orgs     []*OrgQuotaInfo    `json:"orgs"`
}

func (h *handler) adminQuotas(w http.ResponseWriter, r *http.Request) {
	if requireAdmin(w, r) == nil {
		return
	}
	h.writeAdminQuotas(w, r)
}

func (h *handler) writeAdminQuotas(w http.ResponseWriter, r *http.Request) {
	defaults, err := h.store.GetQuotaDefaults(r.Context())
	if err != nil {
		internalError(w, "read quota defaults", err)
		return
	}
	orgs, err := h.store.ListOrgs(r.Context())
	if err != nil {
		internalError(w, "list organizations", err)
		return
	}
	out := AdminQuotas{Defaults: defaults, Orgs: []*OrgQuotaInfo{}}
	for _, o := range orgs {
		info, err := h.orgQuotaInfo(r.Context(), o, "", true)
		if err != nil {
			internalError(w, "read quota", err)
			return
		}
		out.Orgs = append(out.Orgs, info)
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) setQuotaDefaults(w http.ResponseWriter, r *http.Request) {
	if requireAdmin(w, r) == nil {
		return
	}
	var v models.QuotaValues
	if !decodeBody(w, r, &v) {
		return
	}
	if err := v.Check(); err != nil {
		writeJSON(w, http.StatusBadRequest, apiError{err.Error()})
		return
	}
	detail := map[string]string{}
	for _, k := range models.QuotaKinds {
		detail[string(k)] = quotaText(v.Get(k))
	}
	if err := h.store.SetQuotaDefaults(r.Context(), v, auditEvent(r, models.AuditQuotaDefaults, "quota", "defaults", detail)); err != nil {
		internalError(w, "set quota defaults", err)
		return
	}
	h.writeAdminQuotas(w, r)
}

// waitReasons marks QUEUED deployments held back by a build limit (D68), so
// people see why a build has not started.
func (h *handler) waitReasons(ctx context.Context, deps []*models.Deployment) {
	type orgState struct {
		usage *models.QuotaUsage
		limit models.QuotaValues
	}
	defaults, err := h.store.GetQuotaDefaults(ctx)
	if err != nil {
		return
	}
	orgs := map[string]*orgState{}
	projects := map[string]*models.Project{}
	for _, d := range deps {
		if d.Status != models.StatusQueued {
			continue
		}
		p, ok := projects[d.ProjectID]
		if !ok {
			if p, err = h.store.GetProjectByID(ctx, d.ProjectID); err != nil {
				continue
			}
			projects[d.ProjectID] = p
		}
		st, ok := orgs[p.OrgID]
		if !ok {
			q, err := h.store.GetOrgQuota(ctx, p.OrgID)
			if err != nil {
				continue
			}
			u, err := h.store.GetQuotaUsage(ctx, p.OrgID)
			if err != nil {
				continue
			}
			st = &orgState{usage: u, limit: q.EffectiveValues(defaults)}
			orgs[p.OrgID] = st
		}
		switch {
		case !models.AtMost(st.usage.ActiveBuilds, st.limit.OrgBuilds):
			d.WaitReason = fmt.Sprintf("%s: the organization is running %d of %d builds", models.QuotaWaitBuildCapacity, st.usage.ActiveBuilds, st.limit.OrgBuilds)
		case !models.AtMost(st.usage.BuildsByProject[p.ID], st.limit.ProjectBuilds):
			d.WaitReason = fmt.Sprintf("%s: the project is running %d of %d builds", models.QuotaWaitBuildCapacity, st.usage.BuildsByProject[p.ID], st.limit.ProjectBuilds)
		}
	}
}

// Allowance is what a member sees of the organization's limits: their own
// owned projects and the organization's totals.
type Allowance struct {
	Owned         int `json:"owned"`
	OwnedLimit    int `json:"owned_limit"`
	Projects      int `json:"projects"`
	ProjectsLimit int `json:"projects_limit"`
	Builds        int `json:"builds"`
	BuildsLimit   int `json:"builds_limit"`
}

// getAllowance shows any member their own allowance in the organization.
func (h *handler) getAllowance(w http.ResponseWriter, r *http.Request) {
	org, _ := h.orgAs(w, r, false)
	if org == nil {
		return
	}
	ctx := r.Context()
	u := CurrentUser(ctx)
	defaults, err := h.store.GetQuotaDefaults(ctx)
	if err != nil {
		internalError(w, "read quota defaults", err)
		return
	}
	q, err := h.store.GetOrgQuota(ctx, org.ID)
	if err != nil {
		internalError(w, "read quota", err)
		return
	}
	usage, err := h.store.GetQuotaUsage(ctx, org.ID)
	if err != nil {
		internalError(w, "read usage", err)
		return
	}
	members, err := h.store.ListMemberQuotas(ctx, org.ID)
	if err != nil {
		internalError(w, "read member quotas", err)
		return
	}
	var mine *models.MemberQuota
	for _, m := range members {
		if m.UserID == u.ID {
			mine = m
		}
	}
	writeJSON(w, http.StatusOK, Allowance{
		Owned: usage.OwnedByUser[u.ID], OwnedLimit: q.UserEffective(defaults, mine),
		Projects: usage.Projects, ProjectsLimit: q.Effective(defaults, models.QuotaOrgProjects),
		Builds: usage.ActiveBuilds, BuildsLimit: q.Effective(defaults, models.QuotaOrgBuilds),
	})
}

// activity summarizes a project's newest deployment and live URL.
func (h *handler) activity(ctx context.Context, projectID string) models.ProjectActivity {
	deps, err := h.store.ListDeploymentsByProject(ctx, projectID) // newest first
	if err != nil || len(deps) == 0 {
		return models.ProjectActivity{}
	}
	d := deps[0]
	out := models.ProjectActivity{Latest: &models.DeploymentSummary{ID: d.ID, Status: d.Status, CommitSHA: d.CommitSHA,
		Branch: d.Branch, Target: d.Target, CreatedAt: d.CreatedAt}}
	for _, d := range deps {
		if d.Status == models.StatusReady && d.Live() && d.DeployedURL != "" {
			out.LiveURL = d.DeployedURL
			break
		}
	}
	return out
}
