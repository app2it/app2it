package api

import (
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/app2it/app2it/internal/ids"
	"github.com/app2it/app2it/pkg/models"
)

// Identity & provisioning: SCIM tokens are created,
// rotated and revoked here; single sign-on is shown read-only and changed
// with host-config.

// IdentityInfo is the installation's single sign-on configuration, shown to
// platform admins. It never includes the client secret.
type IdentityInfo struct {
	Issuer   string
	ClientID string
}

// WithIdentity shows the single sign-on configuration on the admin page.
func WithIdentity(i IdentityInfo) Option { return func(o *options) { o.identity = i } }

// scimTokenWarning is how early the console warns about an expiring token.
const scimTokenWarning = 14 * 24 * time.Hour

// AdminIdentity is GET /api/admin/identity.
type AdminIdentity struct {
	SSO  SSOInfo  `json:"sso"`
	SCIM SCIMInfo `json:"scim"`
}

type SSOInfo struct {
	Enabled            bool   `json:"enabled"`
	Issuer             string `json:"issuer,omitempty"`
	ClientID           string `json:"client_id,omitempty"`
	CallbackURL        string `json:"callback_url,omitempty"`
	IdleTimeoutSeconds int    `json:"idle_timeout_seconds,omitempty"`
	MaxLifetimeSeconds int    `json:"max_lifetime_seconds,omitempty"`
}

type SCIMInfo struct {
	BaseURL string `json:"base_url"`
	// State is "off" (no active token), "active", "expiring" (an active token
	// expires within 14 days and none outlasts it) or "overlap" (only tokens
	// in their post-rotation grace remain).
	State     string              `json:"state"`
	ExpiresAt *time.Time          `json:"expires_at"` // latest active expiry; nil when one never expires
	Tokens    []*models.SCIMToken `json:"tokens"`
	Lifetimes []int               `json:"lifetimes"`
}

func (h *handler) scimBaseURL() string { return strings.TrimSuffix(h.gitURL, "/") + "/scim/v2" }

func (h *handler) adminIdentity(w http.ResponseWriter, r *http.Request) {
	if requireAdmin(w, r) == nil {
		return
	}
	tokens, err := h.store.ListSCIMTokens(r.Context())
	if err != nil {
		internalError(w, "list SCIM tokens", err)
		return
	}
	who := &people{store: h.store}
	for _, t := range tokens {
		email, err := who.name(r.Context(), t.CreatedBy)
		if err != nil {
			internalError(w, "name who created SCIM tokens", err)
			return
		}
		if email != "" {
			t.CreatedBy = email
		}
	}
	out := AdminIdentity{SCIM: scimInfo(h.scimBaseURL(), tokens, time.Now())}
	if b := h.opts.browser; b != nil && b.opts.Enabled {
		out.SSO = SSOInfo{Enabled: true, Issuer: h.opts.identity.Issuer, ClientID: h.opts.identity.ClientID,
			CallbackURL:        b.opts.PublicURL + "/auth/callback",
			IdleTimeoutSeconds: int(b.opts.IdleTimeout.Seconds()), MaxLifetimeSeconds: int(b.opts.MaxLifetime.Seconds())}
	}
	writeJSON(w, http.StatusOK, out)
}

// scimInfo summarizes token state at now.
func scimInfo(baseURL string, tokens []*models.SCIMToken, now time.Time) SCIMInfo {
	info := SCIMInfo{BaseURL: baseURL, State: "off", Tokens: tokens, Lifetimes: models.SCIMTokenLifetimes}
	if info.Tokens == nil {
		info.Tokens = []*models.SCIMToken{}
	}
	var latest *time.Time
	never, overlapOnly := false, true
	for _, k := range tokens {
		if !k.Active(now) {
			continue
		}
		// A token whose expiry was cut short by a rotation is in its grace.
		inGrace := k.ExpiresAt != nil && k.ExpiresAt.Sub(now) <= models.SCIMTokenOverlap && slices.ContainsFunc(tokens, func(o *models.SCIMToken) bool { return o.CreatedAt.After(k.CreatedAt) && o.RevokedAt == nil })
		if !inGrace {
			overlapOnly = false
		}
		if k.ExpiresAt == nil {
			never = true
		} else if latest == nil || k.ExpiresAt.After(*latest) {
			latest = k.ExpiresAt
		}
		info.State = "active"
	}
	switch {
	case info.State == "off":
	case never:
		info.ExpiresAt = nil
	case overlapOnly:
		info.State, info.ExpiresAt = "overlap", latest
	default:
		info.ExpiresAt = latest
		if latest.Sub(now) <= scimTokenWarning {
			info.State = "expiring"
		}
	}
	return info
}

type scimTokenRequest struct {
	// ExpiresInDays is one of models.SCIMTokenLifetimes; 0 never expires.
	// Omitted means 90 days.
	ExpiresInDays *int `json:"expires_in_days"`
}

// rotateSCIMToken creates a SCIM token, returned once. Earlier tokens keep
// working for models.SCIMTokenOverlap so the identity provider can be updated.
func (h *handler) rotateSCIMToken(w http.ResponseWriter, r *http.Request) {
	u := requireAdmin(w, r)
	if u == nil {
		return
	}
	days := 90
	if r.ContentLength != 0 {
		var req scimTokenRequest
		if !decodeBody(w, r, &req) {
			return
		}
		if req.ExpiresInDays != nil {
			days = *req.ExpiresInDays
		}
	}
	if !slices.Contains(models.SCIMTokenLifetimes, days) {
		writeJSON(w, http.StatusBadRequest, apiError{fmt.Sprintf("expires_in_days must be one of %v (0 never expires)", models.SCIMTokenLifetimes)})
		return
	}
	now := time.Now().UTC()
	token := SCIMTokenPrefix + randomToken()
	k := &models.SCIMToken{ID: ids.New("scimtok"), Hash: hashSecret(token), Prefix: token[:len(SCIMTokenPrefix)+6],
		CreatedAt: now, CreatedBy: u.ID}
	expiry := "never"
	if days > 0 {
		e := now.Add(time.Duration(days) * 24 * time.Hour)
		k.ExpiresAt = &e
		expiry = e.Format(time.RFC3339)
	}
	ev := auditEvent(r, models.AuditSCIMTokenRotate, "setting", "scim", map[string]string{"token": k.Prefix, "expires": expiry})
	if err := h.store.CreateSCIMToken(r.Context(), k, now.Add(models.SCIMTokenOverlap), ev); err != nil {
		internalError(w, "create SCIM token", err)
		return
	}
	log.Printf("[api] %s created SCIM token %s (expires %s)", u.ID, k.Prefix, expiry)
	writeJSON(w, http.StatusCreated, models.SCIMTokenResponse{Token: token, BaseURL: h.scimBaseURL(), ExpiresAt: k.ExpiresAt})
}

// revokeSCIMToken stops every SCIM token at once, turning provisioning off.
func (h *handler) revokeSCIMToken(w http.ResponseWriter, r *http.Request) {
	if requireAdmin(w, r) == nil {
		return
	}
	if err := h.store.RevokeSCIMTokens(r.Context(), auditEvent(r, models.AuditSCIMTokenRevoke, "setting", "scim", nil)); err != nil {
		internalError(w, "revoke SCIM tokens", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
