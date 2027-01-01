package storetest

import (
	"reflect"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

func testLiveChecks(t *testing.T, s store.Store) {
	for _, id := range []string{"proj_a", "proj_b", "proj_c", "proj_d"} {
		mustCreateProject(t, s, id, id[5:]+"-app")
	}
	at := func(m int) *time.Time { v := base.Add(time.Duration(m) * time.Minute); return &v }
	ready := func(id, project, target string, created, completed int) {
		t.Helper()
		if err := s.CreateDeployment(ctx, &models.Deployment{ID: id, ProjectID: project, CommitSHA: "sha-" + id, Status: models.StatusReady,
			Target: target, DeployedURL: "https://x.example", CreatedAt: *at(created), CompletedAt: at(completed)}); err != nil {
			t.Fatal(err)
		}
	}
	// The live release is the last to finish, not the last to be requested.
	ready("a1", "proj_a", "", 1, 9)
	ready("a2", "proj_a", models.TargetLive, 2, 3)
	ready("a3", "proj_a", models.TargetPreview, 4, 20)
	ready("a4", "proj_a", models.TargetNext, 5, 21)
	if err := s.CreateDeployment(ctx, &models.Deployment{ID: "a5", ProjectID: "proj_a", CommitSHA: "x", Status: models.StatusFailed, CreatedAt: *at(30), CompletedAt: at(31)}); err != nil {
		t.Fatal(err)
	}
	ready("b1", "proj_b", "", 1, 2)
	ready("c1", "proj_c", "", 1, 2)
	if _, err := s.SoftDeleteProject(ctx, "proj_c", "", "", true, &models.AuditEvent{ID: "aud_del_c", Action: models.AuditProjectDelete}); err != nil {
		t.Fatal(err)
	}
	// A page has no packages.
	if err := s.CreateProject(ctx, &models.Project{ID: "proj_page", Slug: "page", Name: "page", Kind: models.KindPage}); err != nil {
		t.Fatal(err)
	}
	ready("p1", "proj_page", "", 1, 2)
	releases, err := s.ListLiveReleases(ctx)
	if err != nil || len(releases) != 2 {
		t.Fatalf("releases = %+v, %v", releases, err)
	}
	if want := (models.LiveRelease{ProjectID: "proj_a", Slug: "a-app", DeploymentID: "a1", CommitSHA: "sha-a1"}); *releases[0] != want {
		t.Fatalf("release = %+v, want %+v", *releases[0], want)
	}

	first := &models.LiveCheck{ProjectID: "proj_a", CreatedAt: *at(1), TriedAt: *at(1), TriedDeploymentID: "a1", Problem: "no"}
	if err := s.SaveLiveCheck(ctx, first, nil); err != nil {
		t.Fatal(err)
	}
	second := &models.LiveCheck{ProjectID: "proj_a", CreatedAt: *at(5), TriedAt: *at(6), TriedDeploymentID: "a1", CheckedAt: at(6), DeploymentID: "a1",
		CommitSHA: "sha-a1", Result: models.CheckFailed, Message: "m", Findings: []models.LiveFinding{{FoundAt: *at(6),
			CheckFinding: models.CheckFinding{File: "yarn.lock", Package: "p", Version: "1", Rule: "GHSA-1", Severity: "critical", Fixed: "2"}}}}
	ev := func(id string) *models.AuditEvent {
		return &models.AuditEvent{ID: id, Action: models.AuditAppVulnerable, TargetType: "project", TargetID: "proj_a"}
	}
	if err := s.SaveLiveCheck(ctx, second, []*models.AuditEvent{ev("aud_1"), ev("aud_2")}); err != nil {
		t.Fatal(err)
	}
	second.CreatedAt = *at(1) // the first attempt's
	list, err := s.ListLiveChecks(ctx)
	if err != nil || len(list) != 1 || !reflect.DeepEqual(list[0], second) {
		t.Fatalf("checks = %+v, %v; want %+v", list[0], err, second)
	}
	if events, _ := s.ListTargetAuditEvents(ctx, "project", "proj_a", 10); len(events) != 2 {
		t.Fatalf("events = %+v", events)
	}
	// A check that can't be audited isn't saved.
	third := *second
	third.Result = models.CheckPassed
	if err := s.SaveLiveCheck(ctx, &third, []*models.AuditEvent{ev("aud_1")}); err == nil {
		t.Fatal("saved with a duplicate audit event")
	}
	if list, _ := s.ListLiveChecks(ctx); list[0].Result != models.CheckFailed {
		t.Fatalf("saved without its audit event: %+v", list[0])
	}
	for _, id := range []string{"proj_c", "missing"} {
		wantErr(t, s.SaveLiveCheck(ctx, &models.LiveCheck{ProjectID: id}, nil), store.ErrNotFound, "check of "+id)
	}
	if _, err := s.SoftDeleteProject(ctx, "proj_a", "", "", true, &models.AuditEvent{ID: "aud_del_a", Action: models.AuditProjectDelete}); err != nil {
		t.Fatal(err)
	}
	if err := s.PurgeProjectData(ctx, "proj_a"); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.ListLiveChecks(ctx); len(list) != 0 {
		t.Fatalf("checks survived the purge: %+v", list)
	}
}
