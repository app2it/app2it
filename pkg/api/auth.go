package api

import (
	"context"
	"crypto/subtle"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/appit-platform/appit/pkg/auth"
	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

// InternalTokenHeader carries the shared secret for internal service calls.
const InternalTokenHeader = "X-Appit-Internal-Token"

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
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || token == "" {
			unauthorized(w, "missing bearer token; run `appit login`")
			return
		}
		user, _, err := auth.Authenticate(r.Context(), st, strings.TrimSpace(token))
		if errors.Is(err, auth.ErrInvalidToken) {
			unauthorized(w, "invalid or revoked token")
			return
		}
		if err != nil {
			log.Printf("[api] authenticate: %v", err)
			writeJSON(w, http.StatusInternalServerError, apiError{"internal error"})
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey{}, user)))
	})
}

// CurrentUser returns the user authenticated by RequireUser.
func CurrentUser(ctx context.Context) *models.User {
	u, _ := ctx.Value(userKey{}).(*models.User)
	return u
}

func unauthorized(w http.ResponseWriter, msg string) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="appit"`)
	writeJSON(w, http.StatusUnauthorized, apiError{msg})
}

// canAccess reports whether u may manage project p: its owner or any admin.
func canAccess(u *models.User, p *models.Project) bool {
	return u != nil && (u.IsAdmin || (p.OwnerID != "" && p.OwnerID == u.ID))
}
