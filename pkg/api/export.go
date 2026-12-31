package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"

	"github.com/app2it/app2it/pkg/dbprov"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

// DatabaseDumper exports a project's database; *dbprov.Dumper implements it.
type DatabaseDumper interface {
	Dump(ctx context.Context, db *models.DatabaseResource, start func() io.Writer, flush func() error) error
}

// WithDatabaseDumper enables database exports.
func WithDatabaseDumper(d DatabaseDumper) Option { return func(o *options) { o.dumper = d } }

// exportProject returns the project's settings and history. Like deleting it,
// this is for the owner and admins.
func (h *handler) exportProject(w http.ResponseWriter, r *http.Request) {
	p := h.appAs(w, r, models.RoleOwner)
	if p == nil {
		return
	}
	out, err := h.projectExport(r.Context(), p)
	if err != nil {
		internalError(w, "export project", err)
		return
	}
	h.record(r, models.AuditProjectExport, "project", p.ID, map[string]string{"slug": p.Slug})
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) projectExport(ctx context.Context, p *models.Project) (*models.ProjectExport, error) {
	out := &models.ProjectExport{FormatVersion: 1, ExportedAt: time.Now().UTC(), Slug: p.Slug, Name: p.Name, CreatedAt: p.CreatedAt,
		DefaultBranch: p.DefaultBranch, RootDir: p.RootDir, GitHubRepo: p.GitHubRepo, ManualDeploy: p.ManualDeploy, VerifyFirst: p.VerifyFirst,
		PublicReason: p.PublicReason, Environment: []models.ExportVariable{}, Jobs: []models.ExportJob{}, Previews: []string{},
		TeamAccess: []models.ExportTeamAccess{}, AppSignIn: models.ExportAppSignIn{Grants: []models.ExportAppGrant{}}, Deployments: []models.ExportDeployment{}}
	org, err := h.store.GetOrgByID(ctx, p.OrgID)
	if err != nil {
		return nil, fmt.Errorf("organization: %w", err)
	}
	out.Organization = org.Slug
	if p.OwnerID != "" {
		owner, err := h.store.GetUserByID(ctx, p.OwnerID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("owner: %w", err)
		}
		if owner != nil {
			out.Owner = owner.Email
		}
	}
	switch _, err := h.store.GetDatabaseResourceByProject(ctx, p.ID); {
	case err == nil:
		out.HasDatabase = true
	case !errors.Is(err, store.ErrNotFound):
		return nil, fmt.Errorf("database: %w", err)
	}
	vars, err := h.store.GetEnvVarsByProject(ctx, p.ID)
	if err != nil {
		return nil, fmt.Errorf("environment: %w", err)
	}
	for _, v := range vars {
		out.Environment = append(out.Environment, models.ExportVariable{Key: v.Key, Secret: v.IsSecret, For: v.Target})
	}
	jobs, err := h.store.ListJobs(ctx, p.ID)
	if err != nil {
		return nil, fmt.Errorf("jobs: %w", err)
	}
	for _, j := range jobs {
		out.Jobs = append(out.Jobs, models.ExportJob{Name: j.Name, Schedule: j.Schedule, Path: j.Path, TimeoutSeconds: j.TimeoutSeconds})
	}
	previews, err := h.store.ListPreviews(ctx, p.ID)
	if err != nil {
		return nil, fmt.Errorf("previews: %w", err)
	}
	for _, pv := range previews {
		out.Previews = append(out.Previews, pv.Branch)
	}
	access, err := h.store.ListProjectGrants(ctx, p.ID)
	if err != nil {
		return nil, fmt.Errorf("access: %w", err)
	}
	for _, g := range access {
		t, err := h.store.GetTeamByID(ctx, g.TeamID)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("team: %w", err)
		}
		out.TeamAccess = append(out.TeamAccess, models.ExportTeamAccess{Team: t.Slug, Role: g.Role})
	}
	policy, err := h.store.GetAppAuthPolicy(ctx, p.ID)
	if err != nil {
		return nil, fmt.Errorf("app sign-in: %w", err)
	}
	out.AppSignIn.Required = policy.Protected
	for _, g := range policy.Grants {
		name, err := h.grantName(ctx, g)
		if err != nil {
			return nil, err
		}
		out.AppSignIn.Grants = append(out.AppSignIn.Grants, models.ExportAppGrant{Type: g.SubjectType, Name: name, Role: g.Role})
	}
	deps, err := h.store.ListDeploymentsByProject(ctx, p.ID)
	if err != nil {
		return nil, fmt.Errorf("deployments: %w", err)
	}
	for _, d := range deps {
		target := d.Target
		if target == "" {
			target = models.TargetLive
		}
		out.Deployments = append(out.Deployments, models.ExportDeployment{ID: d.ID, Commit: d.CommitSHA, Branch: d.Branch, Trigger: d.Trigger,
			Target: target, Status: d.Status, Runtime: d.Runtime, CreatedAt: d.CreatedAt, CompletedAt: d.CompletedAt})
	}
	return out, nil
}

// exportDatabase streams the project's database as gzipped SQL. A failure
// after the stream has begun cuts it off, leaving a gzip file that isn't
// valid, so a partial export can't pass for a whole one.
func (h *handler) exportDatabase(w http.ResponseWriter, r *http.Request) {
	p := h.appAs(w, r, models.RoleOwner)
	if p == nil {
		return
	}
	db, err := h.store.GetDatabaseResourceByProject(r.Context(), p.ID)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("%s has no database", p.Slug)})
		return
	}
	if err != nil {
		internalError(w, "get database to export", err)
		return
	}
	if h.opts.dumper == nil {
		writeJSON(w, http.StatusNotImplemented, apiError{"database exports are not available on this app2it server"})
		return
	}
	h.record(r, models.AuditDatabaseExport, "project", p.ID, map[string]string{"slug": p.Slug, "database": db.DBName})

	controller := http.NewResponseController(w)
	_ = controller.SetWriteDeadline(time.Now().Add(2 * time.Minute)) // for an error before the stream starts
	started := false
	out := deadlineWriter{w, controller}
	err = h.opts.dumper.Dump(r.Context(), db, func() io.Writer {
		started = true
		w.Header().Set("Content-Type", "application/gzip")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-database.sql.gz"`, p.Slug))
		w.Header().Set("Cache-Control", "no-store")
		return out
	}, func() error { out.extend(); return controller.Flush() })
	switch {
	case err == nil:
		log.Printf("[api] %s exported the database of %s", CurrentUser(r.Context()).ID, p.Slug)
	case started:
		log.Printf("[api] export database of %s: %v", p.Slug, err)
		panic(http.ErrAbortHandler) // close the connection without a proper end
	case errors.Is(err, dbprov.ErrDumpBusy):
		writeJSON(w, http.StatusConflict, apiError{"another database export is running; try again when it has finished"})
	case errors.Is(err, dbprov.ErrNoDumpProgram):
		writeJSON(w, http.StatusNotImplemented, apiError{"this app2it server has no pg_dump; ask your administrator to install PostgreSQL's client tools"})
	default:
		internalError(w, "export database", err)
	}
}

// deadlineWriter gives each write its own deadline instead of one for the
// whole response, so a long export works and a stalled reader is dropped.
type deadlineWriter struct {
	w          http.ResponseWriter
	controller *http.ResponseController
}

func (d deadlineWriter) extend() { _ = d.controller.SetWriteDeadline(time.Now().Add(time.Minute)) }

func (d deadlineWriter) Write(p []byte) (int, error) {
	d.extend()
	return d.w.Write(p)
}

// listDeletedProjects shows what was deleted, whether cleanup is done, and
// when the last backup copies expire.
func (h *handler) listDeletedProjects(w http.ResponseWriter, r *http.Request) {
	if requireAdmin(w, r) == nil {
		return
	}
	projects, err := h.store.ListAllDeletedProjects(r.Context())
	if err != nil {
		internalError(w, "list deleted projects", err)
		return
	}
	users, err := h.usersByID(r.Context())
	if err != nil {
		internalError(w, "list users", err)
		return
	}
	out := make([]models.DeletedProject, 0, len(projects))
	for _, p := range projects {
		d := models.DeletedProject{ID: p.ID, Slug: p.DeletedSlug, Name: p.Name, CreatedAt: p.CreatedAt, DeletedAt: *p.DeletedAt,
			DeletedBy: p.DeletedBy, Reason: p.DeleteReason, CleanedAt: p.CleanedAt}
		if u := users[p.DeletedBy]; u != nil {
			d.DeletedBy = u.Email
		}
		if p.CleanedAt != nil {
			// S3 rounds up to the next day.
			expire := p.CleanedAt.AddDate(0, 0, models.BackupRetentionDays+1)
			d.BackupsExpireAt = &expire
		}
		out = append(out, d)
	}
	writeJSON(w, http.StatusOK, out)
}
