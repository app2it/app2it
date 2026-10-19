package api

import (
	"github.com/appit-platform/appit/pkg/models"

	"context"
	"net/http"
	"time"

	"github.com/appit-platform/appit/pkg/logger"
)

func (h *handler) logHistory(w http.ResponseWriter, r *http.Request) {
	project := h.projectAs(w, r, models.RoleViewer)
	if project == nil {
		return
	}
	deployment, err := h.store.GetDeploymentByID(r.Context(), r.PathValue("id"))
	if err != nil || deployment.ProjectID != project.ID {
		writeJSON(w, 404, apiError{"deployment not found"})
		return
	}
	if h.opts.history == nil {
		writeJSON(w, 503, apiError{"runtime history unavailable"})
		return
	}
	if deployment.FunctionARN == "" {
		writeJSON(w, 200, logger.HistoryPage{Events: []logger.Event{}})
		return
	}
	token := r.URL.Query().Get("next_token")
	if len(token) > 4096 {
		writeJSON(w, 400, apiError{"invalid history cursor"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	page, err := h.opts.history.Read(ctx, deployment.FunctionARN, token, deployment.CreatedAt)
	if err != nil {
		writeJSON(w, 502, apiError{"failed to read runtime history"})
		return
	}
	writeJSON(w, 200, page)
}
