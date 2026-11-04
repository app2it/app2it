package api

import (
	"context"
	"net/http"

	"github.com/appit-platform/appit/pkg/health"
)

// HealthMonitor is the platform health monitor (health.Monitor implements it).
type HealthMonitor interface {
	Snapshot() []health.Observation
	Ready() bool
	Refresh(ctx context.Context)
}

// WithHealth adds live observations to the admin status (D90).
func WithHealth(m HealthMonitor) Option { return func(o *options) { o.health = m } }

func (h *handler) refreshStatus(w http.ResponseWriter, r *http.Request) {
	if requireAdmin(w, r) == nil {
		return
	}
	if h.opts.health != nil {
		h.opts.health.Refresh(r.Context())
	}
	h.writeStatus(w)
}

// NewReadyzHandler answers outside monitors without authentication: 200 when
// every component is healthy and fresh, else 503. It names no components and
// never runs checks.
func NewReadyzHandler(m HealthMonitor) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if m != nil && m.Ready() {
			writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
			return
		}
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "degraded"})
	})
}
