package api

import (
	"context"
	"crypto/subtle"
	"errors"
	"log"
	"net/http"
	"slices"
	"strings"

	"github.com/app2it/app2it/pkg/auth"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

// InternalTokenHeader carries the shared secret for internal service calls.
const InternalTokenHeader = "X-App2it-Internal-Token"

// RequireToken rejects requests that do not present token in
// InternalTokenHeader. An empty token disables the check.
func RequireToken(token string, next http.Handler) http.Handler {
	if token == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := r.Header.Get(InternalTokenHeader)
		if subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
			writeJSON(w, http.StatusUnauthorized, models.PushResult{Status: models.PushError, Message: "invalid internal token"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

type userKey struct{}

// RequireUser authenticates requests with an "Authorization: Bearer <token>"
// header and stores the user in the request context.
func RequireUser(st store.Store, next http.Handler) http.Handler {
	return requireUser(st, nil, next)
}

func requireUser(st store.Store, browser *BrowserSessions, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if browser.hasCookie(r) {
			w.Header().Set("Cache-Control", "no-store")
			if len(r.Header.Values("Authorization")) > 0 {
				writeJSON(w, http.StatusBadRequest, apiError{"present only one authentication credential"})
				return
			}
			u, _, secret, err := browser.resolve(r)
			if err != nil {
				browserError(w, err)
				return
			}
			if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions && !browser.validCSRF(r, secret) {
				writeJSON(w, http.StatusForbidden, apiError{"browser request origin or CSRF token is invalid"})
				return
			}
			ctx := context.WithValue(r.Context(), userKey{}, u)
			ctx = context.WithValue(ctx, browserContextKey{}, browserIdentity{sessions: browser, hash: hashSecret(secret)})
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || token == "" {
			unauthorized(w, "missing bearer token; run `app2it login`")
			return
		}
		user, tok, err := auth.Authenticate(r.Context(), st, strings.TrimSpace(token))
		if errors.Is(err, auth.ErrUserDisabled) {
			writeJSON(w, http.StatusForbidden, apiError{"your account is disabled; ask a platform admin"})
			return
		}
		if errors.Is(err, auth.ErrInvalidToken) {
			unauthorized(w, "invalid or revoked token")
			return
		}
		if err != nil {
			log.Printf("[api] authenticate: %v", err)
			writeJSON(w, http.StatusInternalServerError, apiError{"internal error"})
			return
		}
		if tok.Scoped() && !scopedRouteAllowed(r) {
			writeJSON(w, http.StatusForbidden, apiError{"this token is scoped to projects; use an unscoped token for this request"})
			return
		}
		ctx := context.WithValue(r.Context(), userKey{}, user)
		next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, tokenKey{}, tok)))
	})
}

type tokenKey struct{}

// CurrentToken returns the token that authenticated the request.
func CurrentToken(ctx context.Context) *models.APIToken {
	t, _ := ctx.Value(tokenKey{}).(*models.APIToken)
	return t
}

// scopedRouteAllowed: a scoped token may read who it is,
// list projects, and work inside a project, but not manage tokens, users,
// organizations, or project access, nor create projects.
func scopedRouteAllowed(r *http.Request) bool {
	p := r.URL.Path
	switch {
	case p == "/api/me" && r.Method == http.MethodGet:
		return true
	case p == "/api/projects" && r.Method == http.MethodGet:
		return true
	case strings.HasPrefix(p, "/api/pages/"):
		return true // the handler refuses to create a page
	case strings.HasPrefix(p, "/api/projects/"):
		_, rest, _ := strings.Cut(strings.TrimPrefix(p, "/api/projects/"), "/")
		section, _, _ := strings.Cut(rest, "/")
		return section != "access" && (section != "app-auth" || r.Method == http.MethodGet)
	}
	return false
}

// capRole limits role by tok's scope: outside its projects there is none,
// and its role cap is the most it allows.
func capRole(role models.ProjectRole, tok *models.APIToken, p *models.Project) models.ProjectRole {
	if tok == nil || !tok.Scoped() {
		return role
	}
	if len(tok.ScopeProjects) > 0 && !slices.Contains(tok.ScopeProjects, p.ID) {
		return models.RoleNone
	}
	if limit, ok := models.ParseGrantRole(tok.ScopeRole); ok && role > limit {
		return limit
	}
	return role
}

// callerRole is the request's role on p: its user's, limited by its token.
func callerRole(r *http.Request, st store.Store, p *models.Project) (models.ProjectRole, error) {
	role, err := projectRole(r.Context(), st, CurrentUser(r.Context()), p)
	return capRole(role, CurrentToken(r.Context()), p), err
}

// CurrentUser returns the user authenticated by RequireUser.
func CurrentUser(ctx context.Context) *models.User {
	u, _ := ctx.Value(userKey{}).(*models.User)
	return u
}

func unauthorized(w http.ResponseWriter, msg string) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="app2it"`)
	writeJSON(w, http.StatusUnauthorized, apiError{msg})
}

// projectRole is u's role on p: owner for platform
// admins, the project's owner and owners of its organization; otherwise the
// highest role any of u's teams is granted; RoleNone if nothing applies.
func projectRole(ctx context.Context, st store.Store, u *models.User, p *models.Project) (models.ProjectRole, error) {
	if u == nil {
		return models.RoleNone, nil
	}
	if u.IsAdmin || (p.OwnerID != "" && p.OwnerID == u.ID) {
		return models.RoleOwner, nil
	}
	orgs, err := st.ListUserOrgs(ctx, u.ID)
	if err != nil {
		return models.RoleNone, err
	}
	for _, m := range orgs {
		if m.OrgID == p.OrgID && m.Role == models.OrgRoleOwner {
			return models.RoleOwner, nil
		}
	}
	return teamRole(ctx, st, u, p)
}

// appRole is u's role on p for opening the app itself. Unlike projectRole,
// being a platform admin or an organization owner isn't enough: an app nobody
// has shared opens only for its owner. They can still give themselves access,
// which is audited. The organization's owners own a project that has no owner.
func appRole(ctx context.Context, st store.Store, u *models.User, p *models.Project) (models.ProjectRole, error) {
	if p.OwnerID == "" {
		orgs, err := st.ListUserOrgs(ctx, u.ID)
		if err != nil {
			return models.RoleNone, err
		}
		for _, m := range orgs {
			if m.OrgID == p.OrgID && m.Role == models.OrgRoleOwner {
				return models.RoleOwner, nil
			}
		}
	} else if p.OwnerID == u.ID {
		return models.RoleOwner, nil
	}
	return teamRole(ctx, st, u, p)
}

// teamRole is the highest role any of u's teams is granted on p.
func teamRole(ctx context.Context, st store.Store, u *models.User, p *models.Project) (models.ProjectRole, error) {
	grants, err := st.ListProjectGrants(ctx, p.ID)
	if err != nil || len(grants) == 0 {
		return models.RoleNone, err
	}
	teams, err := st.ListUserTeams(ctx, u.ID)
	if err != nil {
		return models.RoleNone, err
	}
	mine := map[string]bool{}
	for _, t := range teams {
		mine[t.ID] = true
	}
	best := models.RoleNone
	for _, g := range grants {
		if r, ok := models.ParseGrantRole(g.Role); ok && mine[g.TeamID] && r > best {
			best = r
		}
	}
	return best, nil
}
