package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

// maxBackAt bounds how far ahead a maintenance may say it ends.
const maxBackAt = 30 * 24 * time.Hour

// setMaintenance is POST (on) and DELETE (off) /api/projects/{slug}/maintenance.
// While it is on, the live address answers with a holding page. Previews, the
// next host and jobs go on.
func (h *handler) setMaintenance(on bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := h.projectAs(w, r, models.RoleMaintainer)
		if p == nil {
			return
		}
		var o *models.Outage
		action := models.AuditMaintenanceOff
		if on {
			action = models.AuditMaintenanceOn
			if o = readOutage(w, r); o == nil {
				return
			}
		}
		if h.saveOutage(w, r, p, action, o, h.store.SetMaintenance) {
			p.Maintenance = o
			writeJSON(w, http.StatusOK, p)
		}
	}
}

// setAppDisabled is POST /api/projects/{slug}/disable and /enable. A disabled app
// answers at none of its addresses, runs no jobs or tasks and gets no deploys.
func (h *handler) setAppDisabled(disable bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := h.projectAs(w, r, models.RoleMaintainer)
		if p == nil {
			return
		}
		admin := CurrentUser(r.Context()).IsAdmin
		var o *models.Outage
		action := models.AuditProjectEnable
		if disable {
			action = models.AuditProjectDisable
			if o = readOutage(w, r); o == nil {
				return
			}
			o.BackAt, o.ByAdmin = nil, admin
		}
		// The store refuses to undo an admin's disable. p may be out of date.
		save := func(ctx context.Context, id string, o *models.Outage, ev *models.AuditEvent) error {
			return h.store.SetDisabled(ctx, id, o, admin, ev)
		}
		if h.saveOutage(w, r, p, action, o, save) {
			p.Disabled = o
			writeJSON(w, http.StatusOK, p)
		}
	}
}

// readOutage reads the request, or answers it and returns nil.
func readOutage(w http.ResponseWriter, r *http.Request) *models.Outage {
	var req models.OutageRequest
	if !decodeBody(w, r, &req) {
		return nil
	}
	reason, err := models.CleanOutageReason(req.Reason)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, apiError{err.Error()})
		return nil
	}
	now := time.Now().UTC()
	o := &models.Outage{Reason: reason, Since: now, By: CurrentUser(r.Context()).ID}
	if req.BackAt != nil {
		back := req.BackAt.UTC().Truncate(time.Second)
		if !back.After(now) || back.Sub(now) > maxBackAt {
			writeJSON(w, http.StatusBadRequest, apiError{"the time it should be back must be in the next 30 days"})
			return nil
		}
		o.BackAt = &back
	}
	return o
}

// saveOutage stores the change with its audit event and rewrites the app's
// routes. It answers the request and returns false if either fails.
func (h *handler) saveOutage(w http.ResponseWriter, r *http.Request, p *models.Project, action string, o *models.Outage,
	save func(context.Context, string, *models.Outage, *models.AuditEvent) error) bool {
	detail := map[string]string{"slug": p.Slug}
	if o != nil {
		detail["reason"] = o.Reason
		if o.BackAt != nil {
			detail["back_at"] = o.BackAt.Format(time.RFC3339)
		}
	}
	err := save(r.Context(), p.ID, o, auditEvent(r, action, "project", p.ID, detail))
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("project %q not found", p.Slug)})
		return false
	}
	if errors.Is(err, store.ErrDisabledByAdmin) {
		writeJSON(w, http.StatusForbidden, apiError{fmt.Sprintf("a platform admin disabled %s, so only a platform admin can change that", p.Slug)})
		return false
	}
	if err != nil {
		internalError(w, action, err)
		return false
	}
	return h.applyRoutes(w, r, p)
}

// disabled answers the request and returns true if p is disabled, for the
// actions that a disabled app refuses.
func disabled(w http.ResponseWriter, p *models.Project) bool {
	if p.Disabled == nil {
		return false
	}
	writeJSON(w, http.StatusConflict, apiError{disabledMessage(p)})
	return true
}

func disabledMessage(p *models.Project) string {
	msg := fmt.Sprintf("%s is disabled (%s)", p.Slug, p.Disabled.Reason)
	if p.Disabled.ByAdmin {
		return msg + "; a platform admin disabled it and can enable it again"
	}
	return msg + fmt.Sprintf("; enable it first with: app2it enable --project %s", p.Slug)
}

// applyRoutes makes p's addresses follow its stored settings, or answers the
// request and returns false.
func (h *handler) applyRoutes(w http.ResponseWriter, r *http.Request, p *models.Project) bool {
	if h.opts.protection == nil {
		return true
	}
	// The setting is saved: finish the route update even if the client
	// disconnects. A failure is retried by route reconciliation.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Minute)
	defer cancel()
	if err := h.opts.protection.ApplyProtection(ctx, p); err != nil {
		log.Printf("[api] apply settings to the routes of %s: %v", p.Slug, err)
		writeJSON(w, http.StatusBadGateway, apiError{"the setting is saved, but updating the routes failed; route reconciliation retries within a minute"})
		return false
	}
	return true
}
