package api

import (
	"crypto/subtle"
	"net/http"

	"github.com/appit-platform/appit/pkg/models"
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
