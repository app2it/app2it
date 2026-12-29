package api

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

const (
	defaultTokenLifetime = 90 * 24 * time.Hour
	// maxTokenLifetime bounds a requested lifetime when the installation sets
	// no shorter maximum.
	maxTokenLifetime = 366 * 24 * time.Hour
)

// TokenPolicy is how long new API tokens last. Tokens that already exist keep
// what they have.
type TokenPolicy struct {
	// Max is the installation's maximum lifetime; 0 means none is set, which
	// also allows tokens that never expire.
	Max time.Duration
	// SSO reports that people sign in through an identity provider.
	SSO bool
}

// WithTokenPolicy sets how long new API tokens last.
func WithTokenPolicy(p TokenPolicy) Option { return func(o *options) { o.tokens = p } }

// expiry returns when a new token stops working, or nil for never, from the
// requested lifetime: a duration, "never" or "" for the default.
//
// personal marks a person's unscoped token. Without single sign-on that token
// is how they sign in, and nobody can issue the last administrator a new one,
// so it expires only when asked and the maximum doesn't rule out "never".
func (p TokenPolicy) expiry(requested string, personal bool) (*time.Time, error) {
	signIn := personal && !p.SSO
	longest := maxTokenLifetime
	if p.Max > 0 {
		longest = min(longest, p.Max)
	}
	lifetime := min(defaultTokenLifetime, longest)
	switch {
	case requested == "never" && p.Max > 0 && !signIn:
		return nil, fmt.Errorf("this installation limits tokens to %s, so they can't last forever", hours(longest))
	case requested == "never", requested == "" && signIn:
		return nil, nil
	case requested != "":
		d, err := time.ParseDuration(requested)
		if err != nil || d <= 0 || d > longest {
			return nil, fmt.Errorf("expires_in must be a duration such as 24h, up to %s", hours(longest))
		}
		lifetime = d
	}
	at := time.Now().Add(lifetime).UTC().Truncate(time.Microsecond)
	return &at, nil
}

func hours(d time.Duration) string { return fmt.Sprintf("%dh", int64(d/time.Hour)) }

// listAllTokens lists every working token with its owner, for administrators.
func (h *handler) listAllTokens(w http.ResponseWriter, r *http.Request) {
	if requireAdmin(w, r) == nil {
		return
	}
	tokens, err := h.store.ListAPITokens(r.Context())
	if err != nil {
		internalError(w, "list tokens", err)
		return
	}
	now := time.Now()
	owners := map[string]*models.User{}
	list := []models.AdminToken{}
	for _, t := range tokens {
		if t.ExpiresAt != nil && !now.Before(*t.ExpiresAt) {
			continue
		}
		u := owners[t.UserID]
		if u == nil {
			if u, err = h.store.GetUserByID(r.Context(), t.UserID); errors.Is(err, store.ErrNotFound) {
				continue // deleted since the list was read
			} else if err != nil {
				internalError(w, "look up token owner", err)
				return
			}
			owners[t.UserID] = u
		}
		list = append(list, models.AdminToken{APIToken: *t, UserEmail: u.Email, IsService: u.IsService, Attention: tokenAttention(t, now)})
	}
	writeJSON(w, http.StatusOK, list)
}

func tokenAttention(t *models.APIToken, now time.Time) []string {
	var out []string
	if t.ExpiresAt == nil {
		out = append(out, "never expires")
	}
	switch {
	case t.LastUsedAt == nil && now.Sub(t.CreatedAt) > models.UnusedTokenAfter:
		out = append(out, "never used")
	case t.LastUsedAt != nil && now.Sub(*t.LastUsedAt) > models.UnusedTokenAfter:
		out = append(out, "not used for 90 days")
	}
	return out
}

// revokeAnyToken revokes one token of any user.
func (h *handler) revokeAnyToken(w http.ResponseWriter, r *http.Request) {
	if requireAdmin(w, r) == nil {
		return
	}
	tokens, err := h.store.ListAPITokens(r.Context())
	if err != nil {
		internalError(w, "list tokens", err)
		return
	}
	for _, t := range tokens {
		if t.ID != r.PathValue("id") {
			continue
		}
		if err := h.store.DeleteAPIToken(r.Context(), t.UserID, t.ID); errors.Is(err, store.ErrNotFound) {
			break
		} else if err != nil {
			internalError(w, "revoke token", err)
			return
		}
		detail := map[string]string{"name": t.Name, "prefix": t.Prefix}
		if u, err := h.store.GetUserByID(r.Context(), t.UserID); err == nil {
			detail["user"] = u.Email
		}
		h.record(r, models.AuditTokenRevoke, "token", t.ID, detail)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusNotFound, apiError{"token not found"})
}
