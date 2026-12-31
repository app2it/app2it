package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/jobs"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

type fakeTasks struct {
	st       store.Store
	err      error
	branch   string
	canceled string
}

func (f *fakeTasks) Declared(context.Context, string) (*models.Deployment, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &models.Deployment{ID: "dep_1", DeclaredTasks: []models.Task{{Name: "backfill", Trigger: "manual", Path: "/b", TimeoutSeconds: 600}}}, nil
}

func (f *fakeTasks) Start(ctx context.Context, projectID, name, branch, userID string) (*models.TaskRun, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.branch = branch
	run := &models.TaskRun{ID: "trun_1", ProjectID: projectID, DeploymentID: "dep_1", Task: name, Trigger: "manual", StartedBy: userID, Branch: branch, StartedAt: time.Now()}
	return run, f.st.CreateTaskRun(ctx, run)
}

func (f *fakeTasks) Cancel(_, id string) error {
	if f.canceled != "" {
		return jobs.ErrNotRunning
	}
	f.canceled = id
	return nil
}

func (f *fakeTasks) Current(runs ...*models.TaskRun) {
	for _, r := range runs {
		if r.FinishedAt == nil {
			r.Output = "fixed 100\n"
		}
	}
}

func TestTasksEndpoints(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, &fakeResolver{})
	if rec := do(withToken(f.h, f.owner), http.MethodGet, "/api/projects/demo/tasks", ""); rec.Code != http.StatusNotImplemented {
		t.Fatalf("without a runner: %d", rec.Code)
	}
	runner := &fakeTasks{st: f.st}
	all := NewHandler(f.st, &fakeResolver{}, "http://git.test", WithTasks(runner))
	h := withToken(all, f.owner)

	rec := do(h, http.MethodPost, "/api/projects/demo/tasks/backfill/run", `{"branch":"fix"}`)
	var run models.TaskRun
	if err := json.Unmarshal(rec.Body.Bytes(), &run); rec.Code != http.StatusAccepted || err != nil || run.StartedByEmail == "" || runner.branch != "fix" {
		t.Fatalf("run: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, http.MethodGet, "/api/projects/demo/tasks", "")
	var info models.TasksInfo
	// A run on a preview isn't the live app's latest.
	if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil || len(info.Tasks) != 1 || len(info.Runs) != 1 || info.Latest == nil || len(info.Latest) != 0 {
		t.Fatalf("tasks: %s", rec.Body)
	}
	if rec := do(h, http.MethodGet, "/api/projects/demo/task-runs/trun_1", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "fixed 100") {
		t.Fatalf("run so far: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, http.MethodGet, "/api/projects/demo/task-runs/nope", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown run: %d", rec.Code)
	}
	for _, path := range []string{"tasks/backfill/run", "task-runs/trun_1/cancel"} {
		if rec := do(withToken(all, f.other), http.MethodPost, "/api/projects/demo/"+path, ""); rec.Code != http.StatusNotFound && rec.Code != http.StatusForbidden {
			t.Fatalf("a non-member's %s: %d", path, rec.Code)
		}
	}
	if runner.canceled != "" {
		t.Fatal("a non-member cancelled the run")
	}
	if rec := do(h, http.MethodPost, "/api/projects/demo/task-runs/trun_1/cancel", ""); rec.Code != http.StatusNoContent || runner.canceled != "trun_1" {
		t.Fatalf("cancel: %d", rec.Code)
	}
	if rec := do(h, http.MethodPost, "/api/projects/demo/task-runs/trun_1/cancel", ""); rec.Code != http.StatusConflict {
		t.Fatalf("cancel again: %d", rec.Code)
	}
	if err := f.st.CreateTaskRun(ctx, &models.TaskRun{ID: "trun_d", ProjectID: "prj_1", DeploymentID: "dep_1", Task: "migrate", Trigger: "deploy", StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if rec := do(h, http.MethodPost, "/api/projects/demo/task-runs/trun_d/cancel", ""); rec.Code != http.StatusConflict {
		t.Fatalf("cancel a deploy task: %d", rec.Code)
	}
	for err, code := range map[error]int{jobs.ErrNoTask: 404, store.ErrNotFound: 404, jobs.ErrNothingLive: 409, jobs.ErrTaskBusy: 409, jobs.ErrSharedDatabase: 409} {
		runner.err = err
		if rec := do(h, http.MethodPost, "/api/projects/demo/tasks/backfill/run", ""); rec.Code != code {
			t.Errorf("%v: %d %s", err, rec.Code, rec.Body)
		}
	}
	runner.err = jobs.ErrNothingLive
	if rec := do(h, http.MethodGet, "/api/projects/demo/tasks", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"tasks":[]`) {
		t.Fatalf("nothing live: %d %s", rec.Code, rec.Body)
	}
	events, _ := f.st.ListAuditEvents(ctx, 0, 100)
	got := map[string]int{}
	for _, e := range events {
		got[e.Action]++
	}
	if got[models.AuditTaskRun] != 1 || got[models.AuditTaskCancel] != 1 {
		t.Fatalf("audit = %v", got)
	}
}
