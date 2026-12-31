package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/app2it/app2it/pkg/jobs"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

// JobRunner starts a job immediately (the scheduler).
type JobRunner interface {
	RunNow(ctx context.Context, projectID, name string) (*models.JobRun, error)
}

// WithJobs enables starting jobs from the API.
func WithJobs(r JobRunner) Option { return func(o *options) { o.jobs = r } }

func (h *handler) listJobs(w http.ResponseWriter, r *http.Request) {
	p := h.appAs(w, r, models.RoleViewer)
	if p == nil {
		return
	}
	list, err := h.store.ListJobs(r.Context(), p.ID)
	if err != nil {
		internalError(w, "list jobs", err)
		return
	}
	runs, err := h.store.ListJobRuns(r.Context(), p.ID, r.URL.Query().Get("job"), 25)
	if err != nil {
		internalError(w, "list job runs", err)
		return
	}
	if list == nil {
		list = []models.Job{}
	}
	if runs == nil {
		runs = []*models.JobRun{}
	}
	latest := []*models.JobRun{}
	for _, j := range list { // at most builder.MaxJobs
		last, err := h.store.ListJobRuns(r.Context(), p.ID, j.Name, 1)
		if err != nil {
			internalError(w, "list job runs", err)
			return
		}
		latest = append(latest, last...)
	}
	writeJSON(w, http.StatusOK, models.JobsInfo{Jobs: list, Runs: runs, Latest: latest})
}

func (h *handler) runJob(w http.ResponseWriter, r *http.Request) {
	p := h.appAs(w, r, models.RoleBuilder)
	if p == nil || disabled(w, p) {
		return
	}
	if h.opts.jobs == nil {
		writeJSON(w, http.StatusNotImplemented, apiError{"this app2it installation does not run jobs"})
		return
	}
	name := r.PathValue("name")
	run, err := h.opts.jobs.RunNow(r.Context(), p.ID, name)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("the live release of %s has no job %q", p.Slug, name)})
		return
	case errors.Is(err, jobs.ErrBusy):
		writeJSON(w, http.StatusConflict, apiError{err.Error()})
		return
	case err != nil:
		internalError(w, "run job", err)
		return
	}
	h.record(r, models.AuditJobRun, "project", p.ID, map[string]string{"slug": p.Slug, "job": name, "run": run.ID})
	writeJSON(w, http.StatusAccepted, run)
}
