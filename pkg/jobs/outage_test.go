package jobs

import (
	"context"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/models"
)

func TestJobsRunInMaintenanceAndAreSkippedWhenDisabled(t *testing.T) {
	ctx := context.Background()
	app := &fakeApp{}
	s, st, advance := setup(t, app)
	if err := st.SetJobs(ctx, "prj_1", []models.Job{{Name: "sync", Schedule: "*/5 * * * *", Path: "/jobs/sync", TimeoutSeconds: 5, NextRun: Next("*/5 * * * *", s.now())}}); err != nil {
		t.Fatal(err)
	}
	sweep := func() {
		t.Helper()
		advance(5 * time.Minute)
		if err := s.Sweep(ctx); err != nil {
			t.Fatal(err)
		}
		s.Wait()
	}
	if err := st.SetMaintenance(ctx, "prj_1", &models.Outage{Reason: "x"}, nil); err != nil {
		t.Fatal(err)
	}
	sweep()
	if len(app.calls) != 1 {
		t.Fatalf("calls in maintenance: %v", app.calls)
	}
	if err := st.SetDisabled(ctx, "prj_1", &models.Outage{Reason: "x"}, false, nil); err != nil {
		t.Fatal(err)
	}
	sweep()
	runs, err := st.ListJobRuns(ctx, "prj_1", "", 10)
	if err != nil || len(app.calls) != 1 || len(runs) != 2 {
		t.Fatalf("calls %v, runs %+v, %v", app.calls, runs, err)
	}
	skipped := 0
	for _, r := range runs {
		if r.Error == "skipped: the app is disabled" && r.FinishedAt != nil {
			skipped++
		}
	}
	if skipped != 1 {
		t.Fatalf("runs = %+v", runs)
	}
	if err := st.SetDisabled(ctx, "prj_1", nil, false, nil); err != nil {
		t.Fatal(err)
	}
	sweep()
	if len(app.calls) != 2 {
		t.Fatalf("calls once enabled: %v", app.calls)
	}
}
