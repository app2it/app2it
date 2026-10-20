package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/appit-platform/appit/pkg/logger"
	"github.com/appit-platform/appit/pkg/models"
)

func (h *handler) streamLogs(w http.ResponseWriter, r *http.Request) {
	project := h.projectAs(w, r, models.RoleViewer)
	if project == nil {
		return
	}
	deployment, err := h.store.GetDeploymentByID(r.Context(), r.PathValue("id"))
	if err != nil || deployment.ProjectID != project.ID {
		writeJSON(w, http.StatusNotFound, apiError{"deployment not found"})
		return
	}
	if h.opts.logs == nil {
		writeJSON(w, http.StatusServiceUnavailable, apiError{"live logs unavailable"})
		return
	}
	replay, events, cancel, gap, err := h.opts.logs.SubscribeCursor(project.ID+"/"+deployment.ID, r.Header.Get("Last-Event-ID"))
	if errors.Is(err, logger.ErrCursor) {
		writeJSON(w, http.StatusBadRequest, apiError{"invalid Last-Event-ID"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, apiError{"live logs unavailable"})
		return
	}
	defer cancel()
	controller := http.NewResponseController(w)
	// Clear the server's ordinary response deadline for this long-lived stream.
	controller.SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	send := func(event logger.Event) error {
		if !browserAuthorized(r, project) {
			return errors.New("browser session or project access ended")
		}
		data, err := json.Marshal(event)
		if err != nil {
			return err
		}
		controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if _, err = fmt.Fprintf(w, "id: %s\nevent: log\ndata: %s\n\n", h.opts.logs.Cursor(event.ID), data); err != nil {
			return err
		}
		if err = controller.Flush(); err != nil {
			return err
		}
		return controller.SetWriteDeadline(time.Time{})
	}
	if gap {
		if _, err := fmt.Fprint(w, "event: gap\ndata: {\"message\":\"Earlier live output is unavailable; showing retained logs\"}\n\n"); err != nil {
			return
		}
		if controller.Flush() != nil {
			return
		}
	}
	for _, event := range replay {
		if send(event) != nil {
			return
		}
	}
	if _, err := fmt.Fprint(w, ": connected\n\n"); err != nil {
		return
	}
	if controller.Flush() != nil {
		return
	}
	interval := 15 * time.Second
	if identity, ok := r.Context().Value(browserContextKey{}).(browserIdentity); ok {
		interval = identity.sessions.streamInterval
	}
	heartbeat := time.NewTicker(interval)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case event, ok := <-events:
			if !ok {
				return
			}
			if send(event) != nil {
				return
			}
		case <-heartbeat.C:
			if !browserAuthorized(r, project) {
				return
			}
			controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if _, err := fmt.Fprint(w, ": heartbeat\n\n"); err != nil {
				return
			}
			if controller.Flush() != nil {
				return
			}
			controller.SetWriteDeadline(time.Time{})
		}
	}
}
