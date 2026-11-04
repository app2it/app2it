package storetest

import (
	"errors"
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

func testHealthQueries(t *testing.T, s store.Store) {
	if _, err := s.Ping(ctx); err != nil {
		t.Fatalf("ping: %v", err)
	}
	q, err := s.BuildQueueSummary(ctx)
	if err != nil || q.Queued != 0 || q.Building != 0 || !q.OldestQueued.IsZero() {
		t.Fatalf("empty summary = %+v, %v", q, err)
	}
	if _, err := s.LatestRelease(ctx); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("latest release on empty store: %v, want ErrNotFound", err)
	}

	mustCreateProject(t, s, "proj_h", "health")
	for _, d := range []*models.Deployment{
		{ID: "dep_q1", Status: models.StatusQueued, CreatedAt: base},
		{ID: "dep_q2", Status: models.StatusQueued, CreatedAt: base.Add(time.Minute)},
		{ID: "dep_b", Status: models.StatusBuilding, CreatedAt: base.Add(2 * time.Minute)},
		{ID: "dep_d", Status: models.StatusDeploying, CreatedAt: base.Add(3 * time.Minute)},
		{ID: "dep_r1", Status: models.StatusBuilding, CreatedAt: base.Add(4 * time.Minute)},
		{ID: "dep_r2", Status: models.StatusBuilding, CreatedAt: base.Add(5 * time.Minute), BuildLog: "build output"},
		{ID: "dep_f", Status: models.StatusFailed, CreatedAt: base.Add(6 * time.Minute)},
	} {
		d.ProjectID, d.CommitSHA, d.Branch, d.Trigger = "proj_h", "abc123def456", "main", models.TriggerPush
		if err := s.CreateDeployment(ctx, d); err != nil {
			t.Fatalf("create %s: %v", d.ID, err)
		}
	}
	arn := "arn:aws:lambda:us-east-1:123456789012:web-function/appit-proj_h/revision/rev-"
	if err := s.UpdateDeploymentSuccess(ctx, "dep_r1", arn+"one", "https://health.example"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateDeploymentSuccess(ctx, "dep_r2", arn+"two", "https://health.example"); err != nil {
		t.Fatal(err)
	}

	// A newer release in a project that is then soft-deleted must be ignored.
	mustCreateProject(t, s, "proj_gone", "gone")
	if err := s.CreateDeployment(ctx, &models.Deployment{ID: "dep_gone", ProjectID: "proj_gone", CommitSHA: "abc123def456",
		Branch: "main", Trigger: models.TriggerPush, Status: models.StatusBuilding, CreatedAt: base.Add(7 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateDeploymentSuccess(ctx, "dep_gone", arn+"gone", "https://gone.example"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SoftDeleteProject(ctx, "proj_gone", "usr_admin", "retired", event(models.AuditProjectDelete, "project", "proj_gone")); err != nil {
		t.Fatal(err)
	}
	// A READY deployment without a function ARN, completed last, is skipped.
	if err := s.CreateDeployment(ctx, &models.Deployment{ID: "dep_noarn", ProjectID: "proj_h", CommitSHA: "abc123def456",
		Branch: "main", Trigger: models.TriggerPush, Status: models.StatusBuilding, CreatedAt: base.Add(8 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateDeploymentSuccess(ctx, "dep_noarn", "", "https://health.example"); err != nil {
		t.Fatal(err)
	}

	q, err = s.BuildQueueSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if q.Queued != 2 || q.Building != 2 || !q.OldestQueued.Equal(base) {
		t.Fatalf("summary = %+v, want 2 queued (oldest %v), 2 building", q, base)
	}
	latest, err := s.LatestRelease(ctx)
	if err != nil || latest.ID != "dep_r2" || latest.FunctionARN != arn+"two" || latest.BuildLog != "" {
		t.Fatalf("latest release = %+v, %v", latest, err)
	}
}
