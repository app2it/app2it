package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/appit-platform/appit/pkg/deployer"
	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/usage"
)

// WithUsage serves project usage reports (D91). Without it, reports still
// show people and deploys, and traffic is "not configured".
func WithUsage(s *usage.Service) Option { return func(o *options) { o.usage = s } }

func (h *handler) projectUsage(w http.ResponseWriter, r *http.Request) {
	p := h.projectAs(w, r, models.RoleViewer)
	if p == nil {
		return
	}
	rng, err := usage.ParseRange(r.URL.Query().Get("range"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, apiError{err.Error()})
		return
	}
	role, err := callerRole(r, h.store, p)
	if err != nil {
		internalError(w, "resolve project role", err)
		return
	}
	policy, err := h.store.GetAppAuthPolicy(r.Context(), p.ID)
	if err != nil {
		internalError(w, "get app auth policy", err)
		return
	}
	report, err := h.opts.usage.Report(r.Context(), usage.Request{ProjectID: p.ID, Function: deployer.FunctionName(p.ID),
		Range: rng, Protected: policy.Protected, WithCost: role >= models.RoleOwner})
	if err != nil {
		internalError(w, "usage report", err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

type usagePricesResponse struct {
	Prices usage.Prices `json:"prices"`
	Custom bool         `json:"custom"`
}

func (h *handler) writeUsagePrices(w http.ResponseWriter, r *http.Request) {
	p, custom, err := usage.LoadPrices(r.Context(), h.store)
	if err != nil {
		internalError(w, "load usage prices", err)
		return
	}
	writeJSON(w, http.StatusOK, usagePricesResponse{Prices: p, Custom: custom})
}

func (h *handler) getUsagePrices(w http.ResponseWriter, r *http.Request) {
	if requireAdmin(w, r) == nil {
		return
	}
	h.writeUsagePrices(w, r)
}

func (h *handler) setUsagePrices(w http.ResponseWriter, r *http.Request) {
	if requireAdmin(w, r) == nil {
		return
	}
	p, _, err := usage.LoadPrices(r.Context(), h.store)
	if err != nil {
		internalError(w, "load usage prices", err)
		return
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		msg := "invalid JSON body"
		if errors.Is(err, io.EOF) {
			msg = "a JSON body is required"
		}
		writeJSON(w, http.StatusBadRequest, apiError{msg})
		return
	}
	if err := p.Check(); err != nil {
		writeJSON(w, http.StatusBadRequest, apiError{err.Error()})
		return
	}
	raw, _ := json.Marshal(p)
	ev := auditEvent(r, models.AuditUsagePrices, "settings", usage.PricesSetting, map[string]string{"prices": string(raw)})
	if err := h.store.SetSetting(r.Context(), usage.PricesSetting, string(raw), ev); err != nil {
		internalError(w, "set usage prices", err)
		return
	}
	h.writeUsagePrices(w, r)
}

func (h *handler) resetUsagePrices(w http.ResponseWriter, r *http.Request) {
	if requireAdmin(w, r) == nil {
		return
	}
	ev := auditEvent(r, models.AuditUsagePricesReset, "settings", usage.PricesSetting, nil)
	if err := h.store.SetSetting(r.Context(), usage.PricesSetting, "", ev); err != nil {
		internalError(w, "reset usage prices", err)
		return
	}
	h.writeUsagePrices(w, r)
}
