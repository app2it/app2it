package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

// AppAuthInfo is a project's appit sign-in setting (D86) as the API shows it.
type AppAuthInfo struct {
	Protected bool           `json:"protected"`
	Available bool           `json:"available"` // this installation can enforce it
	Grants    []AppGrantInfo `json:"grants"`
}

// AppGrantInfo is a grant with a readable name: the team's slug or the
// user's email, or the subject ID if it no longer exists.
type AppGrantInfo struct {
	models.AppGrant
	Name string `json:"name"`
}

// grantName is the team's slug or the user's email, or the subject ID if
// it no longer exists.
func (h *handler) grantName(ctx context.Context, g *models.AppGrant) (string, error) {
	var name string
	var err error
	if g.SubjectType == models.AppGrantTeam {
		var t *models.Team
		if t, err = h.store.GetTeamByID(ctx, g.SubjectID); err == nil {
			name = t.Slug
		}
	} else {
		var u *models.User
		if u, err = h.store.GetUserByID(ctx, g.SubjectID); err == nil {
			name = u.Email
		}
	}
	if errors.Is(err, store.ErrNotFound) {
		return g.SubjectID, nil
	}
	if err != nil {
		return "", fmt.Errorf("resolve grant subject %s: %w", g.SubjectID, err)
	}
	return name, nil
}

// appAuthInfo resolves a policy's grant names for the API. Per-grant lookups
// are fine: a project has few grants and only owners read them.
func (h *handler) appAuthInfo(ctx context.Context, policy *models.AppAuthPolicy) (AppAuthInfo, error) {
	info := AppAuthInfo{Protected: policy.Protected, Available: h.opts.protection != nil, Grants: make([]AppGrantInfo, 0, len(policy.Grants))}
	for _, g := range policy.Grants {
		name, err := h.grantName(ctx, g)
		if err != nil {
			return AppAuthInfo{}, err
		}
		info.Grants = append(info.Grants, AppGrantInfo{AppGrant: *g, Name: name})
	}
	return info, nil
}

// appGrantRequest names one grant: a team slug of the project's
// organization or a user's email address or ID, and a role.
type appGrantRequest struct {
	Team string `json:"team,omitempty"`
	User string `json:"user,omitempty"`
	Role string `json:"role,omitempty"` // models.DefaultAppRole when empty
}

// Only project owners, organization owners and platform admins
// (RoleOwner) manage appit sign-in.

func (h *handler) getAppAuth(w http.ResponseWriter, r *http.Request) {
	p := h.projectAs(w, r, models.RoleOwner)
	if p == nil {
		return
	}
	policy, err := h.store.GetAppAuthPolicy(r.Context(), p.ID)
	if err != nil {
		internalError(w, "get app auth policy", err)
		return
	}
	info, err := h.appAuthInfo(r.Context(), policy)
	if err != nil {
		internalError(w, "resolve app grants", err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (h *handler) setAppAuth(w http.ResponseWriter, r *http.Request) {
	p := h.projectAs(w, r, models.RoleOwner)
	if p == nil {
		return
	}
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if req.Enabled == nil {
		writeJSON(w, http.StatusBadRequest, apiError{`send {"enabled": true} or {"enabled": false}`})
		return
	}
	if *req.Enabled && h.opts.protection == nil {
		writeJSON(w, http.StatusConflict, apiError{"appit sign-in needs CloudFront routing and the control-plane host at api.<domain>, which this installation does not have"})
		return
	}
	if !*req.Enabled && h.opts.signInRequired && !p.PublicAllowed {
		writeJSON(w, http.StatusConflict, apiError{"this installation requires sign-in on every app; ask a platform admin to allow this one to be public"})
		return
	}
	action := models.AuditAppUnprotect
	if *req.Enabled {
		action = models.AuditAppProtect
	}
	err := h.store.SetAppProtection(r.Context(), p.ID, *req.Enabled, auditEvent(r, action, "project", p.ID, map[string]string{"slug": p.Slug}))
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("project %q not found", p.Slug)})
		return
	}
	if err != nil {
		internalError(w, "set app protection", err)
		return
	}
	if h.opts.protection != nil {
		// The setting is saved: finish the route update even if the client
		// disconnects. A failure is retried by route reconciliation.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Minute)
		err := h.opts.protection.ApplyProtection(ctx, p)
		cancel()
		if err != nil {
			log.Printf("[api] apply protection to %s: %v", p.Slug, err)
			writeJSON(w, http.StatusBadGateway, apiError{"the setting is saved, but updating the routes failed; route reconciliation retries within a minute"})
			return
		}
	}
	h.getAppAuth(w, r)
}

func (h *handler) setAppGrant(add bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := h.projectAs(w, r, models.RoleOwner)
		if p == nil {
			return
		}
		g, ok := h.appGrant(w, r, p)
		if !ok {
			return
		}
		action := models.AuditAppGrantRemove
		if add {
			action = models.AuditAppGrantSet
		}
		ev := auditEvent(r, action, "project", p.ID, map[string]string{"slug": p.Slug,
			"subject_type": g.SubjectType, "subject_id": g.SubjectID, "role": g.Role})
		err := h.store.SetAppGrant(r.Context(), g, add, ev)
		switch {
		case errors.Is(err, store.ErrAlreadyExists):
			writeJSON(w, http.StatusConflict, apiError{"that grant already exists"})
		case errors.Is(err, store.ErrNotFound) && add:
			writeJSON(w, http.StatusNotFound, apiError{"no such team or user"})
		case errors.Is(err, store.ErrNotFound):
			writeJSON(w, http.StatusNotFound, apiError{"there is no such grant"})
		case err != nil:
			internalError(w, "set app grant", err)
		default:
			h.getAppAuth(w, r)
		}
	}
}

// appGrant reads and resolves a grant request, answering it on error.
func (h *handler) appGrant(w http.ResponseWriter, r *http.Request, p *models.Project) (*models.AppGrant, bool) {
	var req appGrantRequest
	if !decodeBody(w, r, &req) {
		return nil, false
	}
	if (req.Team == "") == (req.User == "") {
		writeJSON(w, http.StatusBadRequest, apiError{"name a team or a user"})
		return nil, false
	}
	if req.Role == "" {
		req.Role = models.DefaultAppRole
	}
	if !models.ValidAppRole(req.Role) {
		writeJSON(w, http.StatusBadRequest, apiError{"a role is a lowercase letter, then up to 39 lowercase letters, digits, _ or -"})
		return nil, false
	}
	g := &models.AppGrant{ProjectID: p.ID, Role: req.Role}
	if req.Team != "" {
		t, err := h.store.GetTeam(r.Context(), p.OrgID, req.Team)
		if errors.Is(err, store.ErrNotFound) {
			writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("team %q not found in the project's organization", req.Team)})
			return nil, false
		}
		if err != nil {
			internalError(w, "look up team", err)
			return nil, false
		}
		g.SubjectType, g.SubjectID = models.AppGrantTeam, t.ID
		return g, true
	}
	u, err := h.lookupUser(r.Context(), req.User)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("user %q not found", req.User)})
		return nil, false
	}
	if err != nil {
		internalError(w, "look up user", err)
		return nil, false
	}
	g.SubjectType, g.SubjectID = models.AppGrantUser, u.ID
	return g, true
}
