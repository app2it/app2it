package storetest

import (
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

func testOutages(t *testing.T, s store.Store) {
	mustCreateProject(t, s, "proj_1", "shop")
	back := base.Add(time.Hour)
	maintenance := &models.Outage{Reason: "New prices", Since: base, By: "usr_1", BackAt: &back}
	if err := s.SetMaintenance(ctx, "proj_1", maintenance, event(models.AuditMaintenanceOn, "project", "proj_1")); err != nil {
		t.Fatal(err)
	}
	deployment := func(id string) *models.Deployment {
		return &models.Deployment{ID: id, ProjectID: "proj_1", CommitSHA: "abc", Status: models.StatusQueued, CreatedAt: base}
	}
	if err := s.CreateDeployment(ctx, deployment("dep_1")); err != nil {
		t.Fatalf("deploy in maintenance: %v", err)
	}
	if err := s.SetDisabled(ctx, "proj_1", &models.Outage{Reason: "Owner left", Since: base, By: "usr_2", ByAdmin: true}, true, event(models.AuditProjectDisable, "project", "proj_1")); err != nil {
		t.Fatal(err)
	}
	p, err := s.GetProjectBySlug(ctx, "shop")
	if err != nil {
		t.Fatal(err)
	}
	if m := p.Maintenance; m == nil || m.Reason != "New prices" || m.By != "usr_1" || !m.Since.Equal(base) || m.BackAt == nil || !m.BackAt.Equal(back) {
		t.Errorf("maintenance = %+v", m)
	}
	if d := p.Disabled; d == nil || d.Reason != "Owner left" || !d.ByAdmin || d.BackAt != nil {
		t.Errorf("disabled = %+v", d)
	}
	wantErr(t, s.CreateDeployment(ctx, deployment("dep_2")), store.ErrDisabled, "deploy a disabled project")
	rollback := deployment("dep_3")
	rollback.SourceDeploymentID = "dep_1"
	_, err = s.QueueRollback(ctx, rollback, event(models.AuditDeployRollback, "project", "proj_1"))
	wantErr(t, err, store.ErrDisabled, "roll back a disabled project")
	if p, _ = s.GetProjectByID(ctx, "proj_1"); p.ManualDeploy {
		t.Error("a refused rollback paused automatic deploys")
	}

	// Each ends on its own, and other changes to the project keep them.
	for _, o := range []*models.Outage{nil, {Reason: "Mine", Since: base, By: "usr_1"}} {
		refused := event(models.AuditProjectEnable, "project", "proj_1")
		wantErr(t, s.SetDisabled(ctx, "proj_1", o, false, refused), store.ErrDisabledByAdmin, "undo an admin's disable")
		wantErr(t, s.AppendAuditEvent(ctx, refused), nil, "the refused change wasn't audited")
	}
	_, err = s.SoftDeleteProject(ctx, "proj_1", "usr_1", "", false, event(models.AuditProjectDelete, "project", "proj_1"))
	wantErr(t, err, store.ErrDisabledByAdmin, "delete what an admin disabled")
	if p, _ = s.GetProjectByID(ctx, "proj_1"); p.DeletedAt != nil || p.Disabled == nil || p.Disabled.Reason != "Owner left" {
		t.Fatalf("a refused change was made: %+v", p.Disabled)
	}
	if err := s.SetDisabled(ctx, "proj_1", nil, true, nil); err != nil {
		t.Fatal(err)
	}
	if p, _ = s.GetProjectByID(ctx, "proj_1"); p.Disabled != nil || p.Maintenance == nil {
		t.Fatalf("enabled: disabled %+v, maintenance %+v", p.Disabled, p.Maintenance)
	}
	p.Name = "Renamed"
	if err := s.UpdateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	if p, _ = s.GetProjectByID(ctx, "proj_1"); p.Maintenance == nil {
		t.Error("an update of the project ended its maintenance")
	}
	if err := s.CreateDeployment(ctx, deployment("dep_2")); err != nil {
		t.Errorf("deploy once enabled: %v", err)
	}
	wantErr(t, s.SetMaintenance(ctx, "nope", maintenance, nil), store.ErrNotFound, "maintenance of no project")
	wantErr(t, s.SetDisabled(ctx, "nope", nil, true, nil), store.ErrNotFound, "enable no project")
}
