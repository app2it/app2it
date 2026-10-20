package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/appit-platform/appit/pkg/auth"
	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

// BrowserSessionInfo is safe to return to the same-origin signed-in client.
// CSRFToken is not a session credential and cannot authenticate on its own.
type BrowserSessionInfo struct {
	User                  *models.User `json:"user"`
	CSRFToken             string       `json:"csrf_token"`
	IdleExpiresAt         time.Time    `json:"idle_expires_at"`
	ExpiresAt             time.Time    `json:"expires_at"`
	IdleTimeoutSeconds    int64        `json:"idle_timeout_seconds"`
	MaxLifetimeSeconds    int64        `json:"max_lifetime_seconds"`
	Organizations         []OrgInfo    `json:"organizations"`
	CanAdministerPlatform bool         `json:"can_administer_platform"`
}

// Handler exposes only browser bootstrap/lifecycle routes, not an alternate API.
func (b *BrowserSessions) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /auth/browser/config", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, struct {
			Enabled   bool   `json:"sso_enabled"`
			LoginPath string `json:"login_path"`
		}{b.opts.Enabled, "/auth/login"})
	})
	mux.HandleFunc("GET /auth/browser/session", b.bootstrap)
	mux.HandleFunc("POST /auth/browser/activity", b.activity)
	mux.HandleFunc("POST /auth/logout", b.logout)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})
}

func browserError(w http.ResponseWriter, err error) {
	switch {
	// ErrUserDisabled wraps ErrInvalidToken, so the disabled account has to
	// be recognized before the generic expired-session response.
	case errors.Is(err, auth.ErrUserDisabled):
		writeJSON(w, http.StatusForbidden, apiError{"your account is disabled; ask a platform admin"})
	case errors.Is(err, auth.ErrInvalidToken):
		unauthorized(w, "browser session expired; sign in again")
	default:
		internalError(w, "browser authentication", err)
	}
}

func (b *BrowserSessions) authenticated(w http.ResponseWriter, r *http.Request, mutation bool) (*models.User, *models.Session, string) {
	if len(r.Header.Values("Authorization")) != 0 {
		writeJSON(w, http.StatusBadRequest, apiError{"browser lifecycle endpoints require a session cookie only"})
		return nil, nil, ""
	}
	u, s, secret, err := b.resolve(r)
	if err != nil {
		browserError(w, err)
		return nil, nil, ""
	}
	if mutation && !b.validCSRF(r, secret) {
		writeJSON(w, http.StatusForbidden, apiError{"browser request origin or CSRF token is invalid"})
		return nil, nil, ""
	}
	return u, s, secret
}

func (b *BrowserSessions) info(w http.ResponseWriter, r *http.Request, u *models.User, s *models.Session, secret string) {
	orgs := make([]OrgInfo, 0)
	memberships, err := b.store.ListUserOrgs(r.Context(), u.ID)
	if err != nil {
		internalError(w, "read browser organizations", err)
		return
	}
	for _, m := range memberships {
		o, err := b.store.GetOrgByID(r.Context(), m.OrgID)
		if err != nil {
			internalError(w, "read browser organization", err)
			return
		}
		orgs = append(orgs, OrgInfo{Organization: *o, Role: m.Role})
	}
	idle := s.LastActivityAt.Add(b.opts.IdleTimeout)
	if idle.After(s.ExpiresAt) {
		idle = s.ExpiresAt
	}
	writeJSON(w, http.StatusOK, BrowserSessionInfo{User: u, CSRFToken: csrfToken(secret), IdleExpiresAt: idle, ExpiresAt: s.ExpiresAt, IdleTimeoutSeconds: int64(b.opts.IdleTimeout.Seconds()), MaxLifetimeSeconds: int64(b.opts.MaxLifetime.Seconds()), Organizations: orgs, CanAdministerPlatform: u.IsAdmin})
}

func (b *BrowserSessions) bootstrap(w http.ResponseWriter, r *http.Request) {
	u, s, secret := b.authenticated(w, r, false)
	if u == nil {
		return
	}
	b.info(w, r, u, s, secret)
}

func (b *BrowserSessions) activity(w http.ResponseWriter, r *http.Request) {
	u, _, secret := b.authenticated(w, r, true)
	if u == nil {
		return
	}
	s, err := b.store.TouchActiveSession(r.Context(), hashSecret(secret), b.now(), b.opts.IdleTimeout)
	if errors.Is(err, store.ErrNotFound) {
		browserError(w, auth.ErrInvalidToken)
		return
	}
	if err != nil {
		internalError(w, "touch browser session", err)
		return
	}
	b.info(w, r, u, s, secret)
}

func (b *BrowserSessions) logout(w http.ResponseWriter, r *http.Request) {
	u, s, _ := b.authenticated(w, r, true)
	if u == nil {
		return
	}
	if err := b.store.DeleteSession(r.Context(), s.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		internalError(w, "revoke browser session", err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: browserSessionCookie, Path: "/", Value: "", MaxAge: -1, HttpOnly: true, Secure: b.secure, SameSite: http.SameSiteLaxMode})
	recordAction(b.store, &models.AuditEvent{ID: s.ID + "_logout", ActorID: u.ID, ActorEmail: u.Email, Source: clientIP(r), Action: "user.signout", TargetType: "session", TargetID: s.ID})
	w.WriteHeader(http.StatusNoContent)
}
