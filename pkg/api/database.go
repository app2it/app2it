package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"

	"github.com/appit-platform/appit/pkg/dbprov"
	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

func dbInfo(db *models.DatabaseResource, withURL bool) models.DatabaseInfo {
	info := models.DatabaseInfo{Engine: db.Engine, Host: db.Host, Port: db.Port, DBName: db.DBName, DBUser: db.DBUser, CreatedAt: db.CreatedAt}
	if withURL {
		info.ConnectionURL = db.ConnectionURL
	}
	return info
}

// databasesConfigured writes an error when no provisioner is configured.
func (h *handler) databasesConfigured(w http.ResponseWriter) bool {
	if h.opts.databases == nil {
		writeJSON(w, http.StatusNotImplemented, apiError{"databases are not configured on this appit server (set TENANT_DB_ADMIN_URL or AURORA_MASTER_SECRET_ARN)"})
		return false
	}
	return true
}

// createDatabase provisions the project's database, or returns the existing
// one. DATABASE_URL is injected on the next deploy (D19).
func (h *handler) createDatabase(w http.ResponseWriter, r *http.Request) {
	p := h.projectAs(w, r, models.RoleMaintainer)
	if p == nil || !h.databasesConfigured(w) {
		return
	}
	db, created, err := dbprov.Ensure(r.Context(), h.store, h.opts.databases, p)
	switch {
	case errors.Is(err, dbprov.ErrEnvConflict):
		writeJSON(w, http.StatusConflict, apiError{err.Error()})
		return
	case err != nil:
		log.Printf("[api] create database for %s: %v", p.Slug, err)
		writeJSON(w, http.StatusInternalServerError, apiError{"failed to create the database"})
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
		log.Printf("[api] %s created database %s for %s", CurrentUser(r.Context()).Email, db.DBName, p.Slug)
		h.record(r, models.AuditDatabaseCreate, "project", p.ID, map[string]string{"slug": p.Slug, "database": db.DBName})
	}
	writeJSON(w, status, dbInfo(db, false))
}

// getDatabase describes the project's database. ?include=connection_url adds
// the full URL, password included, for the owner's own tools.
func (h *handler) getDatabase(w http.ResponseWriter, r *http.Request) {
	// The URL carries the database password: maintainers and owners only.
	withURL := r.URL.Query().Get("include") == "connection_url"
	min := models.RoleViewer
	if withURL {
		min = models.RoleMaintainer
	}
	p := h.projectAs(w, r, min)
	if p == nil {
		return
	}
	db, err := h.store.GetDatabaseResourceByProject(r.Context(), p.ID)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("%s has no database; create one with `appit db create`", p.Slug)})
		return
	}
	if err != nil {
		log.Printf("[api] get database for %s: %v", p.Slug, err)
		writeJSON(w, http.StatusInternalServerError, apiError{"internal error"})
		return
	}
	if withURL {
		h.record(r, models.AuditDatabaseCredentials, "project", p.ID, map[string]string{"slug": p.Slug, "database": db.DBName})
	}
	info := dbInfo(db, withURL)
	if r.URL.Query().Get("stats") == "true" {
		if sp, ok := h.opts.databases.(interface {
			Stats(context.Context, string) (*models.DatabaseStats, error)
		}); ok {
			if info.Stats, err = sp.Stats(r.Context(), p.ID); err != nil {
				log.Printf("[api] database statistics for %s: %v", p.Slug, err)
				info.Stats = nil // the database details are still useful
			}
		}
	}
	writeJSON(w, http.StatusOK, info)
}

// deleteDatabase drops the project's database and all its data. The caller
// must confirm with ?confirm=<slug>.
func (h *handler) deleteDatabase(w http.ResponseWriter, r *http.Request) {
	p := h.projectAs(w, r, models.RoleMaintainer)
	if p == nil || !h.databasesConfigured(w) {
		return
	}
	if r.URL.Query().Get("confirm") != p.Slug {
		writeJSON(w, http.StatusBadRequest, apiError{fmt.Sprintf("this permanently deletes all data; confirm with confirm=%s", p.Slug)})
		return
	}
	err := dbprov.Remove(r.Context(), h.store, h.opts.databases, p)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("%s has no database", p.Slug)})
		return
	}
	if err != nil {
		log.Printf("[api] delete database for %s: %v", p.Slug, err)
		writeJSON(w, http.StatusInternalServerError, apiError{"failed to delete the database"})
		return
	}
	log.Printf("[api] %s deleted the database of %s", CurrentUser(r.Context()).Email, p.Slug)
	h.record(r, models.AuditDatabaseDelete, "project", p.ID, map[string]string{"slug": p.Slug})
	w.WriteHeader(http.StatusNoContent)
}
