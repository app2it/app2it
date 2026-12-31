package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/jobs"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

type fakeRunner struct{ busy bool }

func (f *fakeRunner) RunNow(_ context.Context, projectID, name string) (*models.JobRun, error) {
	if name != "sync" {
		return nil, store.ErrNotFound
	}
	if f.busy {
		return nil, jobs.ErrBusy
	}
	return &models.JobRun{ID: "run_1", ProjectID: projectID, Job: name, Trigger: "manual"}, nil
}

func TestJobsEndpoints(t *testing.T) {
	ctx := context.Background()
	runner := &fakeRunner{}
	f := newFixture(t, &fakeResolver{})
	f.h = NewHandler(f.st, &fakeResolver{}, "http://git.test", WithJobs(runner))
	h := withToken(f.h, f.owner)

	rec := do(h, http.MethodGet, "/api/projects/demo/jobs", "")
	var info models.JobsInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &info); rec.Code != http.StatusOK || err != nil || info.Jobs == nil || len(info.Jobs) != 0 {
		t.Fatalf("empty jobs: %d %s", rec.Code, rec.Body)
	}
	if err := f.st.SetJobs(ctx, "prj_1", []models.Job{{Name: "sync", Schedule: "@hourly", Path: "/sync", TimeoutSeconds: 60, NextRun: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.CreateJobRun(ctx, &models.JobRun{ID: "run_0", ProjectID: "prj_1", Job: "sync", Trigger: "schedule", StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	rec = do(h, http.MethodGet, "/api/projects/demo/jobs?job=sync", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil || len(info.Jobs) != 1 || len(info.Runs) != 1 {
		t.Fatalf("jobs: %s", rec.Body)
	}
	// A busy job doesn't hide another's last run.
	if err := f.st.SetJobs(ctx, "prj_1", []models.Job{{Name: "nightly", Schedule: "@daily", Path: "/n", TimeoutSeconds: 60, NextRun: time.Now()}, info.Jobs[0]}); err != nil {
		t.Fatal(err)
	}
	for i := range 30 {
		run := &models.JobRun{ID: fmt.Sprintf("run_busy_%d", i), ProjectID: "prj_1", Job: "sync", Trigger: "schedule", StartedAt: time.Now().Add(time.Duration(i) * time.Second)}
		if i == 0 {
			run.ID, run.Job, run.StartedAt = "run_nightly", "nightly", time.Now().Add(-time.Hour)
		}
		if err := f.st.CreateJobRun(ctx, run); err != nil {
			t.Fatal(err)
		}
	}
	rec = do(h, http.MethodGet, "/api/projects/demo/jobs", "")
	info = models.JobsInfo{}
	if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil || len(info.Runs) != 25 || len(info.Latest) != 2 || info.Latest[0].ID != "run_nightly" || info.Latest[1].ID != "run_busy_29" {
		t.Fatalf("latest runs: %v %s", err, rec.Body)
	}
	if rec := do(h, http.MethodPost, "/api/projects/demo/jobs/sync/run", ""); rec.Code != http.StatusAccepted {
		t.Fatalf("run: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, http.MethodPost, "/api/projects/demo/jobs/nope/run", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown job: %d", rec.Code)
	}
	runner.busy = true
	if rec := do(h, http.MethodPost, "/api/projects/demo/jobs/sync/run", ""); rec.Code != http.StatusConflict {
		t.Fatalf("busy job: %d", rec.Code)
	}
	if rec := do(withToken(f.h, f.other), http.MethodPost, "/api/projects/demo/jobs/sync/run", ""); rec.Code < 400 {
		t.Fatalf("non-member run: %d", rec.Code)
	}
	events, _ := f.st.ListAuditEvents(ctx, 0, 100)
	if last := events[len(events)-1]; last.Action != models.AuditJobRun || last.Detail["job"] != "sync" {
		t.Fatalf("audit = %+v", last)
	}
}

func TestDeploymentsShowTheirTasks(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, &fakeResolver{})
	h := withToken(f.h, f.owner)
	for _, id := range []string{"dep_a", "dep_b"} {
		if err := f.st.CreateDeployment(ctx, &models.Deployment{ID: id, ProjectID: "prj_1", Status: models.StatusFailed, CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.st.CreateTaskRun(ctx, &models.TaskRun{ID: "trun_1", ProjectID: "prj_1", DeploymentID: "dep_a", Task: "migrate", Trigger: "deploy", StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	var one models.Deployment
	rec := do(h, http.MethodGet, "/api/projects/demo/deployments/dep_a", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &one); err != nil || len(one.Tasks) != 1 || one.Tasks[0].Task != "migrate" {
		t.Fatalf("deployment: %v %s", err, rec.Body)
	}
	var list []*models.Deployment
	rec = do(h, http.MethodGet, "/api/projects/demo/deployments", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	for _, d := range list {
		if (len(d.Tasks) == 1) != (d.ID == "dep_a") {
			t.Errorf("%s has %d tasks", d.ID, len(d.Tasks))
		}
	}
}
