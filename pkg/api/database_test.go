package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/app2it/app2it/pkg/models"
)

type fakeDBs struct{ creates, destroys int }

func (f *fakeDBs) Create(_ context.Context, id string) (*models.DatabaseResource, error) {
	f.creates++
	return &models.DatabaseResource{ID: "db_1", ProjectID: id, Engine: "postgres", Host: "cluster", Port: 5432,
		DBName: "app2it_" + id, DBUser: "app2it_" + id, ConnectionURL: "postgres://app2it_" + id + ":pw@cluster:5432/app2it_" + id}, nil
}

func (f *fakeDBs) Destroy(context.Context, string) error { f.destroys++; return nil }
func (f *fakeDBs) CreatePreview(_ context.Context, id, branch string) (*models.DatabaseResource, error) {
	return &models.DatabaseResource{ID: "db_2", ProjectID: id, Branch: branch}, nil
}
func (f *fakeDBs) DestroyPreview(context.Context, string, string) error { return nil }

func newDBFixture(t *testing.T) (*apiFixture, *fakeDBs) {
	t.Helper()
	f := newFixture(t, &fakeResolver{})
	dbs := &fakeDBs{}
	f.h = NewHandler(f.st, &fakeResolver{}, "http://git.test", WithDatabases(dbs))
	return f, dbs
}

func TestDatabaseLifecycle(t *testing.T) {
	f, dbs := newDBFixture(t)
	owner := withToken(f.h, f.owner)

	if rec := do(owner, http.MethodGet, "/api/projects/demo/database", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("info before create: %d", rec.Code)
	}

	rec := do(owner, http.MethodPost, "/api/projects/demo/database", "")
	var info models.DatabaseInfo
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &info) != nil || info.DBName != "app2it_prj_1" {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	if info.ConnectionURL != "" || strings.Contains(rec.Body.String(), "pw@") {
		t.Fatal("create must not return the password")
	}
	if rec := do(owner, http.MethodPost, "/api/projects/demo/database", ""); rec.Code != http.StatusOK || dbs.creates != 1 {
		t.Fatalf("second create should return the existing database: %d (creates=%d)", rec.Code, dbs.creates)
	}

	// Info hides the URL unless asked for.
	if rec := do(owner, http.MethodGet, "/api/projects/demo/database", ""); strings.Contains(rec.Body.String(), "pw@") {
		t.Fatal("info leaked the connection URL")
	}
	rec = do(owner, http.MethodGet, "/api/projects/demo/database?include=connection_url", "")
	_ = json.Unmarshal(rec.Body.Bytes(), &info)
	if info.ConnectionURL != "postgres://app2it_prj_1:pw@cluster:5432/app2it_prj_1" {
		t.Fatalf("connection URL = %q", info.ConnectionURL)
	}

	// DATABASE_URL can't be set by hand while app2it manages it.
	if rec := do(owner, http.MethodPost, "/api/projects/demo/env", `[{"key":"DATABASE_URL","value":"x"}]`); rec.Code != http.StatusConflict {
		t.Fatalf("setting DATABASE_URL: %d", rec.Code)
	}

	// Destroy requires confirmation.
	if rec := do(owner, http.MethodDelete, "/api/projects/demo/database", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("delete without confirm: %d", rec.Code)
	}
	if rec := do(owner, http.MethodDelete, "/api/projects/demo/database?confirm=wrong", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("delete with wrong confirm: %d", rec.Code)
	}
	if rec := do(owner, http.MethodDelete, "/api/projects/demo/database?confirm=demo", ""); rec.Code != http.StatusNoContent || dbs.destroys != 1 {
		t.Fatalf("delete: %d (destroys=%d)", rec.Code, dbs.destroys)
	}
	if rec := do(owner, http.MethodDelete, "/api/projects/demo/database?confirm=demo", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("second delete: %d", rec.Code)
	}
	// With the database gone, DATABASE_URL may point elsewhere.
	if rec := do(owner, http.MethodPost, "/api/projects/demo/env", `[{"key":"DATABASE_URL","value":"postgres://neon"}]`); rec.Code != http.StatusOK {
		t.Fatalf("setting DATABASE_URL after destroy: %d %s", rec.Code, rec.Body)
	}
	// ...and then creating an app2it database is refused rather than overriding it.
	if rec := do(owner, http.MethodPost, "/api/projects/demo/database", ""); rec.Code != http.StatusConflict {
		t.Fatalf("create with DATABASE_URL set: %d", rec.Code)
	}

	// Creating, reading the credentials and deleting are audited; the
	// repeated create, plain info and refused requests are not. The URL set
	// by hand is recorded by key only.
	got := auditActions(t, withToken(f.h, f.adminToken))
	want := "database.create,database.credentials.read,database.delete,env.set"
	if strings.Join(got, ",") != want {
		t.Errorf("audit = %v, want %s", got, want)
	}
	events := decode[[]*models.AuditEvent](t, do(withToken(f.h, f.adminToken), http.MethodGet, "/api/admin/audit", ""), http.StatusOK)
	for _, e := range events {
		for _, v := range e.Detail {
			if strings.Contains(v, "pw@") || strings.Contains(v, "neon") {
				t.Errorf("audit event %s leaks a URL: %v", e.Action, e.Detail)
			}
		}
	}
}

func TestDatabaseAccessAndConfiguration(t *testing.T) {
	f, _ := newDBFixture(t)
	other := withToken(f.h, f.other)
	for _, req := range []struct{ method, path string }{
		{http.MethodPost, "/api/projects/demo/database"},
		{http.MethodGet, "/api/projects/demo/database"},
		{http.MethodDelete, "/api/projects/demo/database?confirm=demo"},
	} {
		if rec := do(other, req.method, req.path, ""); rec.Code != http.StatusNotFound {
			t.Errorf("non-owner %s %s: %d, want 404", req.method, req.path, rec.Code)
		}
	}

	// Without a provisioner, creation reports that databases aren't configured.
	plain := newFixture(t, &fakeResolver{})
	if rec := do(withToken(plain.h, plain.owner), http.MethodPost, "/api/projects/demo/database", ""); rec.Code != http.StatusNotImplemented {
		t.Fatalf("unconfigured create: %d", rec.Code)
	}
}

// statsDBs also reports statistics, like dbprov.Provisioner.
type statsDBs struct {
	fakeDBs
	err error
}

func (s *statsDBs) Stats(context.Context, string) (*models.DatabaseStats, error) {
	return &models.DatabaseStats{SizeBytes: 2048, Connections: 1, ConnectionLimit: 7, Tables: 3}, s.err
}

func TestDatabaseStats(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	dbs := &statsDBs{}
	f.h = NewHandler(f.st, &fakeResolver{}, "http://git.test", WithDatabases(dbs))
	viewer := withToken(f.h, f.owner)
	if rec := do(viewer, http.MethodPost, "/api/projects/demo/database", ""); rec.Code != http.StatusCreated {
		t.Fatal(rec.Body)
	}
	var info models.DatabaseInfo
	rec := do(viewer, http.MethodGet, "/api/projects/demo/database?stats=true", "")
	if json.Unmarshal(rec.Body.Bytes(), &info) != nil || info.Stats == nil || info.Stats.Tables != 3 || info.ConnectionURL != "" {
		t.Fatalf("stats: %s", rec.Body)
	}
	if rec := do(viewer, http.MethodGet, "/api/projects/demo/database", ""); strings.Contains(rec.Body.String(), "stats") {
		t.Fatal("stats returned without being asked for")
	}
	// A statistics failure still returns the database details.
	dbs.err = context.DeadlineExceeded
	rec = do(viewer, http.MethodGet, "/api/projects/demo/database?stats=true", "")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "stats") {
		t.Fatalf("stats failure: %d %s", rec.Code, rec.Body)
	}
}
