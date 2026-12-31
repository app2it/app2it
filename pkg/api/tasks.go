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

// TaskRunner runs tasks by hand (jobs.Tasks).
type TaskRunner interface {
	Declared(ctx context.Context, projectID string) (*models.Deployment, error)
	Start(ctx context.Context, projectID, name, branch, userID string) (*models.TaskRun, error)
	Cancel(projectID, runID string) error
	Current(runs ...*models.TaskRun)
}

// WithTasks enables starting tasks from the API.
func WithTasks(t TaskRunner) Option { return func(o *options) { o.tasks = t } }

func (h *handler) tasksOff(w http.ResponseWriter) bool {
	if h.opts.tasks != nil {
		return false
	}
	writeJSON(w, http.StatusNotImplemented, apiError{"this app2it installation does not run tasks"})
	return true
}

// listTasks returns the live release's tasks and the recent runs by hand.
func (h *handler) listTasks(w http.ResponseWriter, r *http.Request) {
	p := h.appAs(w, r, models.RoleViewer)
	if p == nil || h.tasksOff(w) {
		return
	}
	ctx := r.Context()
	info := models.TasksInfo{Tasks: []models.Task{}, Runs: []*models.TaskRun{}, Latest: []*models.TaskRun{}}
	dep, err := h.opts.tasks.Declared(ctx, p.ID)
	switch {
	case errors.Is(err, jobs.ErrNothingLive):
	case err != nil:
		internalError(w, "list tasks", err)
		return
	default:
		info.Tasks = append(info.Tasks, dep.DeclaredTasks...)
	}
	runs, err := h.store.ListManualTaskRuns(ctx, p.ID, r.URL.Query().Get("task"), 25)
	if err != nil {
		internalError(w, "list task runs", err)
		return
	}
	info.Runs = append(info.Runs, runs...)
	for _, t := range info.Tasks { // at most builder.MaxTasks
		last, err := h.store.ListManualTaskRuns(ctx, p.ID, t.Name, 25)
		if err != nil {
			internalError(w, "list task runs", err)
			return
		}
		for _, run := range last {
			if run.Branch == "" {
				info.Latest = append(info.Latest, run)
				break
			}
		}
	}
	h.fillRuns(ctx, append(append([]*models.TaskRun{}, info.Runs...), info.Latest...)...)
	writeJSON(w, http.StatusOK, info)
}

// fillRuns adds who started each run and, while it goes on, the answer so far.
func (h *handler) fillRuns(ctx context.Context, runs ...*models.TaskRun) {
	emails := map[string]string{}
	for _, run := range runs {
		if run.StartedBy == "" {
			continue
		}
		email, known := emails[run.StartedBy]
		if !known {
			if u, err := h.store.GetUserByID(ctx, run.StartedBy); err == nil {
				email = u.Email
			}
			emails[run.StartedBy] = email
		}
		run.StartedByEmail = email
	}
	h.opts.tasks.Current(runs...)
}

func (h *handler) getTaskRun(w http.ResponseWriter, r *http.Request) {
	p := h.appAs(w, r, models.RoleViewer)
	if p == nil || h.tasksOff(w) {
		return
	}
	run, err := h.store.GetTaskRun(r.Context(), p.ID, r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("%s has no task run %q", p.Slug, r.PathValue("id"))})
		return
	}
	if err != nil {
		internalError(w, "get task run", err)
		return
	}
	h.fillRuns(r.Context(), run)
	writeJSON(w, http.StatusOK, run)
}

func (h *handler) runTask(w http.ResponseWriter, r *http.Request) {
	p := h.appAs(w, r, models.RoleBuilder)
	if p == nil || h.tasksOff(w) || disabled(w, p) {
		return
	}
	var req models.RunTaskRequest
	if !decodeBody(w, r, &req) {
		return
	}
	name, where := r.PathValue("name"), "the live release of "+p.Slug
	if req.Branch != "" {
		where = fmt.Sprintf("the preview of %s", req.Branch)
	}
	run, err := h.opts.tasks.Start(r.Context(), p.ID, name, req.Branch, CurrentUser(r.Context()).ID)
	switch {
	case errors.Is(err, jobs.ErrNoTask):
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("%s has no task %q; declare it in app2it.toml and deploy", where, name)})
		return
	case errors.Is(err, jobs.ErrNothingLive):
		writeJSON(w, http.StatusConflict, apiError{p.Slug + " has nothing live yet; deploy it first"})
		return
	case errors.Is(err, store.ErrNotFound):
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("%s has no ready preview of %q", p.Slug, req.Branch)})
		return
	case errors.Is(err, jobs.ErrTaskBusy):
		writeJSON(w, http.StatusConflict, apiError{fmt.Sprintf("%s is still running; see: app2it tasks runs %s", name, name)})
		return
	case errors.Is(err, jobs.ErrSharedDatabase):
		writeJSON(w, http.StatusConflict, apiError{err.Error()})
		return
	case err != nil:
		internalError(w, "run task", err)
		return
	}
	detail := map[string]string{"slug": p.Slug, "task": name, "run": run.ID, "deployment": run.DeploymentID}
	if req.Branch != "" {
		detail["branch"] = req.Branch
	}
	h.record(r, models.AuditTaskRun, "project", p.ID, detail)
	h.fillRuns(r.Context(), run)
	writeJSON(w, http.StatusAccepted, run)
}

func (h *handler) cancelTaskRun(w http.ResponseWriter, r *http.Request) {
	p := h.appAs(w, r, models.RoleBuilder)
	if p == nil || h.tasksOff(w) {
		return
	}
	id := r.PathValue("id")
	run, err := h.store.GetTaskRun(r.Context(), p.ID, id)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("%s has no task run %q", p.Slug, id)})
		return
	}
	if err != nil {
		internalError(w, "get task run", err)
		return
	}
	if run.Trigger != models.TaskTriggerManual {
		writeJSON(w, http.StatusConflict, apiError{"a deploy runs this task; it can't be cancelled by itself"})
		return
	}
	if err := h.opts.tasks.Cancel(p.ID, id); err != nil {
		writeJSON(w, http.StatusConflict, apiError{err.Error()})
		return
	}
	h.record(r, models.AuditTaskCancel, "project", p.ID, map[string]string{"slug": p.Slug, "task": run.Task, "run": id})
	w.WriteHeader(http.StatusNoContent)
}
