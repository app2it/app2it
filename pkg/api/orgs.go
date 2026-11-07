package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/appit-platform/appit/internal/ids"
	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

// Organizations, teams and project access (DECISIONS.md D36,
// docs/design/organizations.md). Platform admins create organizations;
// organization owners manage members and teams; project owners grant teams
// access. Every change is written with its audit event.

// OrgInfo is an organization with the caller's role in it.
type OrgInfo struct {
	models.Organization
	Role string `json:"role,omitempty"` // owner, member, or empty for admins outside it
}

// TeamInfo is a team with its members' emails.
type TeamInfo struct {
	models.Team
	Members       []string `json:"members"` // emails
	SCIMGroupName string   `json:"scim_group_name,omitempty"`
}

// AccessEntry is one team's grant on a project.
type AccessEntry struct {
	Team string `json:"team"` // slug
	Role string `json:"role"`
}

type orgRequest struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
}

type roleRequest struct {
	Role string `json:"role"`
}

type teamRequest struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
}

type linkRequest struct {
	Group string `json:"group"` // SCIM group display name or ID
}

func (h *handler) orgRole(ctx context.Context, u *models.User, orgID string) (string, error) {
	orgs, err := h.store.ListUserOrgs(ctx, u.ID)
	if err != nil {
		return "", err
	}
	for _, m := range orgs {
		if m.OrgID == orgID {
			return m.Role, nil
		}
	}
	return "", nil
}

// orgAs loads the organization in the URL. Members (and admins) may read
// it; manage requires an org owner or platform admin. Non-members get 404.
func (h *handler) orgAs(w http.ResponseWriter, r *http.Request, manage bool) (*models.Organization, string) {
	u := CurrentUser(r.Context())
	slug := r.PathValue("org")
	org, err := h.store.GetOrgBySlug(r.Context(), slug)
	role := ""
	if err == nil {
		role, err = h.orgRole(r.Context(), u, org.ID)
	}
	if err == nil && role == "" && !u.IsAdmin {
		err = store.ErrNotFound
	}
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("organization %q not found", slug)})
		return nil, ""
	}
	if err != nil {
		internalError(w, "look up organization", err)
		return nil, ""
	}
	if manage && role != models.OrgRoleOwner && !u.IsAdmin {
		writeJSON(w, http.StatusForbidden, apiError{fmt.Sprintf("managing %s needs the organization's owner role", slug)})
		return nil, ""
	}
	return org, role
}

func (h *handler) listOrgs(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r.Context())
	orgs, err := h.store.ListOrgs(r.Context())
	if err != nil {
		internalError(w, "list organizations", err)
		return
	}
	out := []OrgInfo{}
	for _, o := range orgs {
		role, err := h.orgRole(r.Context(), u, o.ID)
		if err != nil {
			internalError(w, "organization role", err)
			return
		}
		if role != "" || u.IsAdmin {
			out = append(out, OrgInfo{Organization: *o, Role: role})
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) createOrg(w http.ResponseWriter, r *http.Request) {
	if requireAdmin(w, r) == nil {
		return
	}
	var req orgRequest
	if !decodeBody(w, r, &req) {
		return
	}
	slug, name := strings.TrimSpace(req.Slug), strings.TrimSpace(req.Name)
	if name == "" {
		name = slug
	}
	if !models.ValidSlug(slug) {
		writeJSON(w, http.StatusBadRequest, apiError{fmt.Sprintf("invalid organization slug %q", slug)})
		return
	}
	o := &models.Organization{ID: ids.New("org"), Slug: slug, Name: name, CreatedAt: time.Now()}
	err := h.store.CreateOrg(r.Context(), o, auditEvent(r, models.AuditOrgCreate, "org", o.ID, map[string]string{"slug": slug}))
	if errors.Is(err, store.ErrAlreadyExists) {
		writeJSON(w, http.StatusConflict, apiError{fmt.Sprintf("organization %q already exists", slug)})
		return
	}
	if err != nil {
		internalError(w, "create organization", err)
		return
	}
	writeJSON(w, http.StatusCreated, OrgInfo{Organization: *o})
}

// OrgDetail is an organization with its members and teams.
type OrgDetail struct {
	OrgInfo
	Members []*models.OrgMembership `json:"members"`
	Teams   []TeamInfo              `json:"teams"`
}

func (h *handler) showOrg(w http.ResponseWriter, r *http.Request) {
	org, role := h.orgAs(w, r, false)
	if org == nil {
		return
	}
	members, err := h.store.ListOrgMembers(r.Context(), org.ID)
	if err != nil {
		internalError(w, "list members", err)
		return
	}
	teams, err := h.teamInfos(r.Context(), org.ID)
	if err != nil {
		internalError(w, "list teams", err)
		return
	}
	if members == nil {
		members = []*models.OrgMembership{}
	}
	writeJSON(w, http.StatusOK, OrgDetail{OrgInfo: OrgInfo{Organization: *org, Role: role}, Members: members, Teams: teams})
}

func (h *handler) teamInfo(ctx context.Context, t *models.Team) TeamInfo {
	info := TeamInfo{Team: *t, Members: []string{}}
	if t.SCIMGroupID != "" {
		if group, err := h.store.GetSCIMGroup(ctx, t.SCIMGroupID); err == nil {
			info.SCIMGroupName = group.DisplayName
		}
	}
	for _, id := range t.MemberIDs {
		if u, err := h.store.GetUserByID(ctx, id); err == nil {
			info.Members = append(info.Members, u.Email)
		}
	}
	return info
}

func (h *handler) teamInfos(ctx context.Context, orgID string) ([]TeamInfo, error) {
	teams, err := h.store.ListTeams(ctx, orgID)
	if err != nil {
		return nil, err
	}
	out := []TeamInfo{}
	for _, t := range teams {
		out = append(out, h.teamInfo(ctx, t))
	}
	return out, nil
}

func (h *handler) setOrgMember(w http.ResponseWriter, r *http.Request) {
	org, _ := h.orgAs(w, r, true)
	if org == nil {
		return
	}
	var req roleRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.Role == "" {
		req.Role = models.OrgRoleMember
	}
	if req.Role != models.OrgRoleOwner && req.Role != models.OrgRoleMember {
		writeJSON(w, http.StatusBadRequest, apiError{"role must be owner or member"})
		return
	}
	u := h.targetUser(w, r)
	if u == nil {
		return
	}
	ev := auditEvent(r, models.AuditOrgMemberSet, "org", org.ID, map[string]string{"org": org.Slug, "email": u.Email, "role": req.Role})
	if err := h.store.SetOrgMember(r.Context(), org.ID, u.ID, req.Role, ev); errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("user %q is deleted", u.Email)})
		return
	} else if err != nil {
		internalError(w, "set member", err)
		return
	}
	writeJSON(w, http.StatusOK, models.OrgMembership{OrgID: org.ID, UserID: u.ID, Email: u.Email, Role: req.Role})
}

func (h *handler) removeOrgMember(w http.ResponseWriter, r *http.Request) {
	org, _ := h.orgAs(w, r, true)
	if org == nil {
		return
	}
	u := h.targetUser(w, r)
	if u == nil {
		return
	}
	ev := auditEvent(r, models.AuditOrgMemberRemove, "org", org.ID, map[string]string{"org": org.Slug, "email": u.Email})
	if err := h.store.RemoveOrgMember(r.Context(), org.ID, u.ID, ev); errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("%s is not a member of %s", u.Email, org.Slug)})
		return
	} else if err != nil {
		internalError(w, "remove member", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) listTeams(w http.ResponseWriter, r *http.Request) {
	org, _ := h.orgAs(w, r, false)
	if org == nil {
		return
	}
	teams, err := h.teamInfos(r.Context(), org.ID)
	if err != nil {
		internalError(w, "list teams", err)
		return
	}
	writeJSON(w, http.StatusOK, teams)
}

// listOrgSCIMGroups exposes directory names to callers who can already link
// teams to installation-wide SCIM groups. Membership and provider IDs stay private.
func (h *handler) listOrgSCIMGroups(w http.ResponseWriter, r *http.Request) {
	if org, _ := h.orgAs(w, r, true); org == nil {
		return
	}
	groups, err := h.store.ListSCIMGroups(r.Context())
	if err != nil {
		internalError(w, "list identity provider groups", err)
		return
	}
	type groupInfo struct {
		ID          string `json:"id"`
		DisplayName string `json:"display_name"`
	}
	out := make([]groupInfo, 0, len(groups))
	for _, group := range groups {
		out = append(out, groupInfo{ID: group.ID, DisplayName: group.DisplayName})
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) createTeam(w http.ResponseWriter, r *http.Request) {
	org, _ := h.orgAs(w, r, true)
	if org == nil {
		return
	}
	var req teamRequest
	if !decodeBody(w, r, &req) {
		return
	}
	slug, name := strings.TrimSpace(req.Slug), strings.TrimSpace(req.Name)
	if name == "" {
		name = slug
	}
	if !models.ValidSlug(slug) {
		writeJSON(w, http.StatusBadRequest, apiError{fmt.Sprintf("invalid team slug %q", slug)})
		return
	}
	t := &models.Team{ID: ids.New("team"), OrgID: org.ID, Slug: slug, Name: name, CreatedAt: time.Now()}
	err := h.store.CreateTeam(r.Context(), t, auditEvent(r, models.AuditTeamCreate, "team", t.ID, map[string]string{"org": org.Slug, "team": slug}))
	if errors.Is(err, store.ErrAlreadyExists) {
		writeJSON(w, http.StatusConflict, apiError{fmt.Sprintf("team %q already exists in %s", slug, org.Slug)})
		return
	}
	if err != nil {
		internalError(w, "create team", err)
		return
	}
	writeJSON(w, http.StatusCreated, h.teamInfo(r.Context(), t))
}

// teamAs loads the team in the URL within an organization the caller may
// read (or manage).
func (h *handler) teamAs(w http.ResponseWriter, r *http.Request, manage bool) (*models.Organization, *models.Team) {
	org, _ := h.orgAs(w, r, manage)
	if org == nil {
		return nil, nil
	}
	t, err := h.store.GetTeam(r.Context(), org.ID, r.PathValue("team"))
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("team %q not found in %s", r.PathValue("team"), org.Slug)})
		return nil, nil
	}
	if err != nil {
		internalError(w, "look up team", err)
		return nil, nil
	}
	return org, t
}

func (h *handler) deleteTeam(w http.ResponseWriter, r *http.Request) {
	org, t := h.teamAs(w, r, true)
	if t == nil {
		return
	}
	ev := auditEvent(r, models.AuditTeamDelete, "team", t.ID, map[string]string{"org": org.Slug, "team": t.Slug})
	if err := h.store.DeleteTeam(r.Context(), t.ID, ev); err != nil {
		internalError(w, "delete team", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) setTeamMember(member bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		org, t := h.teamAs(w, r, true)
		if t == nil {
			return
		}
		if t.SCIMGroupID != "" {
			writeJSON(w, http.StatusConflict, apiError{fmt.Sprintf("team %s takes its members from your identity provider (a linked SCIM group)", t.Slug)})
			return
		}
		u := h.targetUser(w, r)
		if u == nil {
			return
		}
		action := models.AuditTeamMemberRm
		if member {
			action = models.AuditTeamMemberAdd
		}
		ev := auditEvent(r, action, "team", t.ID, map[string]string{"org": org.Slug, "team": t.Slug, "email": u.Email})
		err := h.store.SetTeamMember(r.Context(), t.ID, u.ID, member, ev)
		if errors.Is(err, store.ErrNotFound) {
			msg := fmt.Sprintf("%s is not a member of the organization %s", u.Email, org.Slug)
			if !member {
				msg = fmt.Sprintf("%s is not in team %s", u.Email, t.Slug)
			}
			writeJSON(w, http.StatusNotFound, apiError{msg})
			return
		}
		if err != nil {
			internalError(w, "set team member", err)
			return
		}
		h.writeTeam(w, r, t.ID)
	}
}

func (h *handler) writeTeam(w http.ResponseWriter, r *http.Request, id string) {
	t, err := h.store.GetTeamByID(r.Context(), id)
	if err != nil {
		internalError(w, "reload team", err)
		return
	}
	writeJSON(w, http.StatusOK, h.teamInfo(r.Context(), t))
}

// linkTeam makes the team's membership follow a SCIM group (by display
// name or ID); DELETE unlinks it.
func (h *handler) linkTeam(link bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		org, t := h.teamAs(w, r, true)
		if t == nil {
			return
		}
		groupID := ""
		if link {
			var req linkRequest
			if !decodeBody(w, r, &req) {
				return
			}
			g, err := h.findSCIMGroup(r.Context(), strings.TrimSpace(req.Group))
			if err != nil {
				writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("no SCIM group %q (groups appear once your identity provider pushes them)", req.Group)})
				return
			}
			groupID = g.ID
		}
		ev := auditEvent(r, models.AuditTeamLink, "team", t.ID, map[string]string{"org": org.Slug, "team": t.Slug, "scim_group": groupID})
		err := h.store.LinkTeam(r.Context(), t.ID, groupID, ev)
		if errors.Is(err, store.ErrAlreadyExists) {
			writeJSON(w, http.StatusConflict, apiError{"that SCIM group is already linked to another team"})
			return
		}
		if err != nil {
			internalError(w, "link team", err)
			return
		}
		h.writeTeam(w, r, t.ID)
	}
}

func (h *handler) findSCIMGroup(ctx context.Context, ref string) (*models.SCIMGroup, error) {
	if g, err := h.store.GetSCIMGroup(ctx, ref); err == nil {
		return g, nil
	}
	groups, err := h.store.ListSCIMGroups(ctx)
	if err != nil {
		return nil, err
	}
	for _, g := range groups {
		if strings.EqualFold(g.DisplayName, ref) {
			return g, nil
		}
	}
	return nil, store.ErrNotFound
}

func (h *handler) listAccess(w http.ResponseWriter, r *http.Request) {
	p := h.projectAs(w, r, models.RoleViewer)
	if p == nil {
		return
	}
	grants, err := h.store.ListProjectGrants(r.Context(), p.ID)
	if err != nil {
		internalError(w, "list grants", err)
		return
	}
	out := []AccessEntry{}
	for _, g := range grants {
		if t, err := h.store.GetTeamByID(r.Context(), g.TeamID); err == nil {
			out = append(out, AccessEntry{Team: t.Slug, Role: g.Role})
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// setAccess grants (PUT) or revokes (DELETE) a team's role on the project;
// project owners only. The team must belong to the project's organization.
func (h *handler) setAccess(grant bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := h.projectAs(w, r, models.RoleOwner)
		if p == nil {
			return
		}
		role := ""
		if grant {
			var req roleRequest
			if !decodeBody(w, r, &req) {
				return
			}
			parsed, ok := models.ParseGrantRole(req.Role)
			if !ok {
				writeJSON(w, http.StatusBadRequest, apiError{"role must be viewer, builder or maintainer"})
				return
			}
			role = parsed.String() // stores "builder" for the old name
		}
		t, err := h.store.GetTeam(r.Context(), p.OrgID, r.PathValue("team"))
		if errors.Is(err, store.ErrNotFound) {
			writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("team %q not found in the project's organization", r.PathValue("team"))})
			return
		}
		if err != nil {
			internalError(w, "look up team", err)
			return
		}
		action := models.AuditAccessRevoke
		if grant {
			action = models.AuditAccessGrant
		}
		ev := auditEvent(r, action, "project", p.ID, map[string]string{"slug": p.Slug, "team": t.Slug, "role": role})
		err = h.store.SetProjectGrant(r.Context(), p.ID, t.ID, role, ev)
		if errors.Is(err, store.ErrNotFound) {
			writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("team %s has no access to %s", t.Slug, p.Slug)})
			return
		}
		if err != nil {
			internalError(w, "set access", err)
			return
		}
		h.listAccess(w, r)
	}
}

// ServiceAccount is a non-human user of one organization (DECISIONS.md D37).
type ServiceAccount struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Email     string    `json:"email"`
	CreatedAt time.Time `json:"created_at"`
}

// serviceEmail is a service account's identifier in the users table; the
// reserved .invalid domain can never match a real person's email.
func serviceEmail(org, name string) string { return name + "." + org + "@service.invalid" }

func serviceAccount(u *models.User) ServiceAccount {
	return ServiceAccount{ID: u.ID, Name: u.Name, Email: u.Email, CreatedAt: u.CreatedAt}
}

func (h *handler) createServiceAccount(w http.ResponseWriter, r *http.Request) {
	org, _ := h.orgAs(w, r, true)
	if org == nil {
		return
	}
	var req models.ServiceAccountRequest
	if !decodeBody(w, r, &req) {
		return
	}
	name := strings.TrimSpace(req.Name)
	if !models.ValidSlug(name) {
		writeJSON(w, http.StatusBadRequest, apiError{fmt.Sprintf("invalid service account name %q: use lowercase letters, digits and dashes", name)})
		return
	}
	u := &models.User{ID: ids.New("usr"), Email: serviceEmail(org.Slug, name), Name: name, IsService: true, CreatedAt: time.Now()}
	if err := h.store.CreateUser(r.Context(), u); errors.Is(err, store.ErrAlreadyExists) {
		writeJSON(w, http.StatusConflict, apiError{fmt.Sprintf("service account %q already exists in %s", name, org.Slug)})
		return
	} else if err != nil {
		internalError(w, "create service account", err)
		return
	}
	ev := auditEvent(r, models.AuditServiceCreate, "user", u.ID, map[string]string{"org": org.Slug, "name": name})
	if err := h.store.SetOrgMember(r.Context(), org.ID, u.ID, models.OrgRoleMember, ev); err != nil {
		internalError(w, "add service account to organization", err)
		return
	}
	writeJSON(w, http.StatusCreated, serviceAccount(u))
}

func (h *handler) listServiceAccounts(w http.ResponseWriter, r *http.Request) {
	org, _ := h.orgAs(w, r, false)
	if org == nil {
		return
	}
	members, err := h.store.ListOrgMembers(r.Context(), org.ID)
	if err != nil {
		internalError(w, "list members", err)
		return
	}
	out := []ServiceAccount{}
	for _, m := range members {
		if u, err := h.store.GetUserByID(r.Context(), m.UserID); err == nil && u.IsService {
			out = append(out, serviceAccount(u))
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// targetService loads the organization's service account named in the URL;
// org owners only.
func (h *handler) targetService(w http.ResponseWriter, r *http.Request) (*models.Organization, *models.User) {
	org, _ := h.orgAs(w, r, true)
	if org == nil {
		return nil, nil
	}
	name := r.PathValue("name")
	u, err := h.store.GetUserByEmail(r.Context(), serviceEmail(org.Slug, name))
	if err == nil && (!u.IsService || u.DeletedAt != nil) {
		err = store.ErrNotFound
	}
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("service account %q not found in %s", name, org.Slug)})
		return nil, nil
	}
	if err != nil {
		internalError(w, "look up service account", err)
		return nil, nil
	}
	return org, u
}

// issueServiceToken gives a service account a token, normally scoped to some
// of the organization's projects and a role.
func (h *handler) issueServiceToken(w http.ResponseWriter, r *http.Request) {
	org, u := h.targetService(w, r)
	if u == nil {
		return
	}
	var req models.CreateTokenRequest
	if !decodeBody(w, r, &req) {
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "ci"
	}
	h.issueToken(w, r, u, name, req, org.ID)
}

func (h *handler) deleteServiceAccount(w http.ResponseWriter, r *http.Request) {
	org, u := h.targetService(w, r)
	if u == nil {
		return
	}
	ev := auditEvent(r, models.AuditUserDelete, "user", u.ID, map[string]string{"org": org.Slug, "name": u.Name, "reason": "service account deleted"})
	if err := h.store.SoftDeleteUser(r.Context(), u.ID, "service account deleted", ev); err != nil {
		internalError(w, "delete service account", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
