package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/app2it/app2it/pkg/client"
	"github.com/app2it/app2it/pkg/dbprov"
	"github.com/app2it/app2it/pkg/models"
)

type fakeDumper struct {
	write string
	err   error
}

func (f *fakeDumper) Dump(_ context.Context, _ *models.DatabaseResource, start func() io.Writer, flush func() error) error {
	if f.write != "" {
		if _, err := io.WriteString(start(), f.write); err != nil {
			return err
		}
		if err := flush(); err != nil {
			return err
		}
	}
	return f.err
}

func auditTrail(t *testing.T, f *apiFixture) string {
	t.Helper()
	events, err := f.st.ListAuditEvents(context.Background(), 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range events {
		out = append(out, e.Action)
	}
	return strings.Join(out, " ")
}

func TestExportProject(t *testing.T) {
	ctx := context.Background()
	f, _ := newDBFixture(t)
	if err := f.st.SetEnvVar(ctx, &models.EnvVar{ID: "e1", ProjectID: "prj_1", Key: "API_KEY", Value: "hunter2-secret", IsSecret: true}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetEnvVar(ctx, &models.EnvVar{ID: "e2", ProjectID: "prj_1", Key: "MODE", Value: "hunter2-plain"}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.CreateDeployment(ctx, &models.Deployment{ID: "dep_1", ProjectID: "prj_1", CommitSHA: "abc", Status: models.StatusReady, BuildLog: "hunter2-log"}); err != nil {
		t.Fatal(err)
	}
	if rec := do(withToken(f.h, f.other), http.MethodPost, "/api/projects/demo/export", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("stranger: %d", rec.Code)
	}
	rec := do(withToken(f.h, f.owner), http.MethodPost, "/api/projects/demo/export", "")
	var out models.ProjectExport
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("export: %d %s", rec.Code, rec.Body)
	}
	if out.Owner != "owner@example.com" || len(out.Environment) != 2 || len(out.Deployments) != 1 || out.Deployments[0].Target != models.TargetLive || out.HasDatabase {
		t.Fatalf("export = %+v", out)
	}
	if strings.Contains(rec.Body.String(), "hunter2") {
		t.Fatalf("the export has a value or a log: %s", rec.Body)
	}
	if got := auditTrail(t, f); got != models.AuditProjectExport {
		t.Fatalf("audit = %s", got)
	}
}

// The export needs the owner's role; a maintainer can't take the data.
func TestExportNeedsOwner(t *testing.T) {
	ctx := context.Background()
	f, _ := newDBFixture(t)
	other, err := f.st.GetUserByEmail(ctx, "other@example.com")
	if err != nil {
		t.Fatal(err)
	}
	ev := func(id string) *models.AuditEvent {
		return &models.AuditEvent{ID: "aud_test_" + id, Action: models.AuditAccessGrant, TargetType: "project", TargetID: "prj_1"}
	}
	if err := f.st.CreateTeam(ctx, &models.Team{ID: "team_1", OrgID: models.DefaultOrgID, Slug: "ops", Name: "Ops"}, ev("1")); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetTeamMember(ctx, "team_1", other.ID, true, ev("2")); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetProjectGrant(ctx, "prj_1", "team_1", "maintainer", ev("3")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/projects/demo/export", "/api/projects/demo/database/export"} {
		if rec := do(withToken(f.h, f.other), http.MethodPost, path, ""); rec.Code != http.StatusForbidden {
			t.Errorf("maintainer %s: %d %s", path, rec.Code, rec.Body)
		}
	}
}

func TestExportDatabase(t *testing.T) {
	f, _ := newDBFixture(t)
	dumper := &fakeDumper{write: "data"}
	h := NewHandler(f.st, &fakeResolver{}, "http://git.test", WithDatabases(&fakeDBs{}), WithDatabaseDumper(dumper))
	srv := httptest.NewServer(h)
	defer srv.Close()
	c := &client.Client{BaseURL: srv.URL, Token: f.owner}
	var got strings.Builder
	export := func() error { got.Reset(); return c.ExportDatabase(context.Background(), "demo", &got) }

	if err := export(); err == nil || !strings.Contains(err.Error(), "has no database") {
		t.Fatalf("no database: %v", err)
	}
	if rec := do(withToken(h, f.owner), http.MethodPost, "/api/projects/demo/database", ""); rec.Code != http.StatusCreated {
		t.Fatal(rec.Body)
	}
	if err := export(); err != nil || got.String() != "data" {
		t.Fatalf("export = %q, %v", got.String(), err)
	}
	if !strings.Contains(auditTrail(t, f), models.AuditDatabaseExport) {
		t.Fatal("the export isn't in the audit log")
	}
	// A failure part-way must reach the client as one.
	dumper.err = errors.New("lost the server at db.internal")
	if err := export(); err == nil || !strings.Contains(err.Error(), "ended early") {
		t.Fatalf("partial export: %v", err)
	}
	for want, cause := range map[string]error{"another database export": dbprov.ErrDumpBusy, "no pg_dump": dbprov.ErrNoDumpProgram, "internal error": errors.New("db.internal refused")} {
		*dumper = fakeDumper{err: cause}
		if err := export(); err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "db.internal") {
			t.Errorf("%v: %v", cause, err)
		}
	}
}

func TestListDeletedProjects(t *testing.T) {
	ctx := context.Background()
	f, _ := newDBFixture(t)
	if rec := do(withToken(f.h, f.owner), http.MethodDelete, "/api/projects/demo?confirm=demo", `{"reason":"done"}`); rec.Code != http.StatusAccepted {
		t.Fatal(rec.Body)
	}
	if rec := do(withToken(f.h, f.owner), http.MethodGet, "/api/admin/projects/deleted", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin: %d", rec.Code)
	}
	list := func() models.DeletedProject {
		rec := do(withToken(f.h, f.adminToken), http.MethodGet, "/api/admin/projects/deleted", "")
		var out []models.DeletedProject
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || len(out) != 1 {
			t.Fatalf("list: %d %s", rec.Code, rec.Body)
		}
		return out[0]
	}
	if p := list(); p.Slug != "demo" || p.DeletedBy != "owner@example.com" || p.Reason != "done" || p.CleanedAt != nil || p.BackupsExpireAt != nil {
		t.Fatalf("during cleanup = %+v", p)
	}
	if err := f.st.PurgeProjectData(ctx, "prj_1"); err != nil {
		t.Fatal(err)
	}
	if p := list(); p.CleanedAt == nil || p.BackupsExpireAt == nil || p.BackupsExpireAt.Sub(*p.CleanedAt).Hours() != 31*24 {
		t.Fatalf("after cleanup = %+v", p)
	}
}
