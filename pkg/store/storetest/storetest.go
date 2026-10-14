// Package storetest is a conformance suite that every store.Store
// implementation must pass, so MemStore and Postgres behave identically.
package storetest

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

// Run executes the suite. newStore must return an empty store for each call.
func Run(t *testing.T, newStore func(t *testing.T) store.Store) {
	tests := []struct {
		name string
		fn   func(*testing.T, store.Store)
	}{
		{"Projects", testProjects},
		{"ProjectUpdate", testProjectUpdate},
		{"ProjectDeleteCascades", testProjectDeleteCascades},
		{"Deployments", testDeployments},
		{"DeploymentOrdering", testDeploymentOrdering},
		{"ChildrenRequireProject", testChildrenRequireProject},
		{"EnvVars", testEnvVars},
		{"DatabaseResource", testDatabaseResource},
		{"DomainMappings", testDomainMappings},
		{"ConcurrentWrites", testConcurrentWrites},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newStore(t)
			t.Cleanup(func() { _ = s.Close() })
			tt.fn(t, s)
		})
	}
}

var ctx = context.Background()

// base is a fixed, microsecond-aligned time so values round-trip exactly.
var base = time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC)

func mustCreateProject(t *testing.T, s store.Store, id, slug string) *models.Project {
	t.Helper()
	p := &models.Project{ID: id, Slug: slug, Name: "Project " + slug, DefaultBranch: "main",
		GitRepoPath: "/var/appit/repos/" + slug + ".git"}
	if err := s.CreateProject(ctx, p); err != nil {
		t.Fatalf("create project %s: %v", slug, err)
	}
	return p
}

func wantErr(t *testing.T, got, want error, what string) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Fatalf("%s: err = %v, want %v", what, got, want)
	}
}

func testProjects(t *testing.T, s store.Store) {
	p := &models.Project{
		ID:              "proj_123",
		Slug:            "my-web-app",
		Name:            "My Web App",
		GitRepoPath:     "/var/appit/repos/my-web-app.git",
		DefaultBranch:   "main",
		DatabaseEnabled: true,
		ManualDeploy:    true,
		CreatedAt:       base,
	}
	if err := s.CreateProject(ctx, p); err != nil {
		t.Fatalf("create: %v", err)
	}
	wantErr(t, s.CreateProject(ctx, p), store.ErrAlreadyExists, "duplicate project")
	wantErr(t, s.CreateProject(ctx, &models.Project{ID: "proj_other", Slug: "my-web-app"}), store.ErrAlreadyExists, "duplicate slug")
	wantErr(t, s.CreateProject(ctx, &models.Project{ID: "proj_123", Slug: "other"}), store.ErrAlreadyExists, "duplicate id")

	got, err := s.GetProjectByID(ctx, "proj_123")
	if err != nil {
		t.Fatalf("get by id: %v", err)
	}
	want := *p
	want.UpdatedAt = base
	if *got != want {
		t.Fatalf("get by id:\n got %+v\nwant %+v", *got, want)
	}

	bySlug, err := s.GetProjectBySlug(ctx, "my-web-app")
	if err != nil || bySlug.ID != "proj_123" {
		t.Fatalf("get by slug: %+v, %v", bySlug, err)
	}
	_, err = s.GetProjectByID(ctx, "nope")
	wantErr(t, err, store.ErrNotFound, "get missing id")
	_, err = s.GetProjectBySlug(ctx, "nope")
	wantErr(t, err, store.ErrNotFound, "get missing slug")

	if err := s.CreateProject(ctx, &models.Project{ID: "proj_456", Slug: "second", CreatedAt: base.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListProjects(ctx)
	if err != nil || len(list) != 2 || list[0].ID != "proj_123" || list[1].ID != "proj_456" {
		t.Fatalf("list should be oldest first: %+v, %v", list, err)
	}

	// Zero CreatedAt defaults to now.
	before := time.Now().Add(-time.Second)
	mustCreateProject(t, s, "proj_789", "third")
	third, _ := s.GetProjectByID(ctx, "proj_789")
	if third.CreatedAt.Before(before) || third.CreatedAt.Location() != time.UTC {
		t.Fatalf("CreatedAt should default to now in UTC, got %v", third.CreatedAt)
	}
}

func testProjectUpdate(t *testing.T, s store.Store) {
	p := mustCreateProject(t, s, "proj_1", "alpha")
	mustCreateProject(t, s, "proj_2", "beta")
	orig, _ := s.GetProjectByID(ctx, "proj_1")

	p.Slug = "alpha-renamed"
	p.ManualDeploy = true
	p.CreatedAt = base // must be ignored
	if err := s.UpdateProject(ctx, p); err != nil {
		t.Fatalf("update: %v", err)
	}
	got, err := s.GetProjectBySlug(ctx, "alpha-renamed")
	if err != nil || !got.ManualDeploy {
		t.Fatalf("renamed project: %+v, %v", got, err)
	}
	if !got.CreatedAt.Equal(orig.CreatedAt) {
		t.Errorf("CreatedAt changed on update: %v -> %v", orig.CreatedAt, got.CreatedAt)
	}
	if got.UpdatedAt.Before(orig.UpdatedAt) {
		t.Errorf("UpdatedAt went backwards: %v -> %v", orig.UpdatedAt, got.UpdatedAt)
	}
	_, err = s.GetProjectBySlug(ctx, "alpha")
	wantErr(t, err, store.ErrNotFound, "old slug after rename")

	p.Slug = "beta"
	wantErr(t, s.UpdateProject(ctx, p), store.ErrAlreadyExists, "rename onto taken slug")
	wantErr(t, s.UpdateProject(ctx, &models.Project{ID: "nope", Slug: "x"}), store.ErrNotFound, "update missing")
}

func testProjectDeleteCascades(t *testing.T, s store.Store) {
	mustCreateProject(t, s, "proj_1", "doomed")
	keep := mustCreateProject(t, s, "proj_2", "keeper")

	for _, pid := range []string{"proj_1", keep.ID} {
		if err := s.CreateDeployment(ctx, &models.Deployment{ID: "dep_" + pid, ProjectID: pid, Status: models.StatusQueued}); err != nil {
			t.Fatal(err)
		}
		if err := s.SetEnvVar(ctx, &models.EnvVar{ID: "ev_" + pid, ProjectID: pid, Key: "K", Value: "v"}); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveDatabaseResource(ctx, &models.DatabaseResource{ID: "db_" + pid, ProjectID: pid}); err != nil {
			t.Fatal(err)
		}
		if err := s.CreateDomainMapping(ctx, &models.DomainMapping{ID: "dm_" + pid, ProjectID: pid, Hostname: pid + ".example.com"}); err != nil {
			t.Fatal(err)
		}
	}

	if err := s.DeleteProject(ctx, "proj_1"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	wantErr(t, s.DeleteProject(ctx, "proj_1"), store.ErrNotFound, "delete twice")

	_, err := s.GetDeploymentByID(ctx, "dep_proj_1")
	wantErr(t, err, store.ErrNotFound, "deployment after project delete")
	if vars, _ := s.GetEnvVarsByProject(ctx, "proj_1"); len(vars) != 0 {
		t.Errorf("env vars survived project delete: %+v", vars)
	}
	_, err = s.GetDatabaseResourceByProject(ctx, "proj_1")
	wantErr(t, err, store.ErrNotFound, "database resource after project delete")
	_, err = s.GetDomainMappingByHostname(ctx, "proj_1.example.com")
	wantErr(t, err, store.ErrNotFound, "domain after project delete")

	// The slug and hostname are free again.
	mustCreateProject(t, s, "proj_3", "doomed")
	if err := s.CreateDomainMapping(ctx, &models.DomainMapping{ID: "dm_new", ProjectID: "proj_3", Hostname: "proj_1.example.com"}); err != nil {
		t.Fatalf("reuse hostname: %v", err)
	}

	// The other project is untouched.
	if _, err := s.GetDeploymentByID(ctx, "dep_proj_2"); err != nil {
		t.Errorf("other project's deployment: %v", err)
	}
	if vars, _ := s.GetEnvVarsByProject(ctx, keep.ID); len(vars) != 1 {
		t.Errorf("other project's env vars: %+v", vars)
	}
}

func testDeployments(t *testing.T, s store.Store) {
	mustCreateProject(t, s, "proj_1", "app")
	dep := &models.Deployment{
		ID:        "dep_001",
		ProjectID: "proj_1",
		CommitSHA: "abc123def456",
		Branch:    "main",
		Trigger:   models.TriggerPush,
		Status:    models.StatusQueued,
		CreatedAt: base,
	}
	if err := s.CreateDeployment(ctx, dep); err != nil {
		t.Fatalf("create: %v", err)
	}
	wantErr(t, s.CreateDeployment(ctx, dep), store.ErrAlreadyExists, "duplicate deployment")

	got, err := s.GetDeploymentByID(ctx, "dep_001")
	if err != nil || *got != *dep {
		t.Fatalf("get:\n got %+v (%v)\nwant %+v", got, err, *dep)
	}

	if err := s.UpdateDeploymentStatus(ctx, "dep_001", models.StatusDeploying, ""); err != nil {
		t.Fatalf("update status: %v", err)
	}
	got, _ = s.GetDeploymentByID(ctx, "dep_001")
	if got.Status != models.StatusDeploying || got.CompletedAt != nil {
		t.Fatalf("non-terminal status must not set CompletedAt: %+v", got)
	}

	arn, url := "arn:aws:lambda:us-east-1:123:function:appit-proj_1", "https://app.appit.dev"
	if err := s.UpdateDeploymentSuccess(ctx, "dep_001", arn, url); err != nil {
		t.Fatalf("update success: %v", err)
	}
	got, _ = s.GetDeploymentByID(ctx, "dep_001")
	if got.Status != models.StatusReady || got.FunctionARN != arn || got.DeployedURL != url || got.CompletedAt == nil {
		t.Fatalf("after success: %+v", got)
	}

	if err := s.CreateDeployment(ctx, &models.Deployment{ID: "dep_002", ProjectID: "proj_1", Status: models.StatusBuilding}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateDeploymentStatus(ctx, "dep_002", models.StatusFailed, "build exploded"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetDeploymentByID(ctx, "dep_002")
	if got.Status != models.StatusFailed || got.ErrorMessage != "build exploded" || got.CompletedAt == nil {
		t.Fatalf("after failure: %+v", got)
	}

	wantErr(t, s.UpdateDeploymentStatus(ctx, "nope", models.StatusFailed, ""), store.ErrNotFound, "update missing status")
	wantErr(t, s.UpdateDeploymentSuccess(ctx, "nope", "", ""), store.ErrNotFound, "update missing success")
	_, err = s.GetDeploymentByID(ctx, "nope")
	wantErr(t, err, store.ErrNotFound, "get missing")
}

func testDeploymentOrdering(t *testing.T, s store.Store) {
	mustCreateProject(t, s, "proj_1", "app")
	mustCreateProject(t, s, "proj_2", "other")
	for i, id := range []string{"dep_a", "dep_b", "dep_c"} {
		d := &models.Deployment{ID: id, ProjectID: "proj_1", Status: models.StatusQueued, CreatedAt: base.Add(time.Duration(i) * time.Minute)}
		if err := s.CreateDeployment(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	// Same timestamp: ties break by ID, descending.
	if err := s.CreateDeployment(ctx, &models.Deployment{ID: "dep_d", ProjectID: "proj_1", CreatedAt: base.Add(2 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateDeployment(ctx, &models.Deployment{ID: "dep_x", ProjectID: "proj_2", CreatedAt: base}); err != nil {
		t.Fatal(err)
	}

	list, err := s.ListDeploymentsByProject(ctx, "proj_1")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, d := range list {
		ids = append(ids, d.ID)
	}
	want := []string{"dep_d", "dep_c", "dep_b", "dep_a"}
	if len(ids) != len(want) {
		t.Fatalf("got %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("got %v, want newest first %v", ids, want)
		}
	}
	if empty, err := s.ListDeploymentsByProject(ctx, "proj_none"); err != nil || len(empty) != 0 {
		t.Fatalf("unknown project: %v, %v", empty, err)
	}
}

func testChildrenRequireProject(t *testing.T, s store.Store) {
	wantErr(t, s.CreateDeployment(ctx, &models.Deployment{ID: "dep_1", ProjectID: "ghost"}), store.ErrNotFound, "deployment")
	wantErr(t, s.SetEnvVar(ctx, &models.EnvVar{ID: "ev_1", ProjectID: "ghost", Key: "K"}), store.ErrNotFound, "env var")
	wantErr(t, s.SaveDatabaseResource(ctx, &models.DatabaseResource{ID: "db_1", ProjectID: "ghost"}), store.ErrNotFound, "database resource")
	wantErr(t, s.CreateDomainMapping(ctx, &models.DomainMapping{ID: "dm_1", ProjectID: "ghost", Hostname: "a.example.com"}), store.ErrNotFound, "domain mapping")
}

func testEnvVars(t *testing.T, s store.Store) {
	mustCreateProject(t, s, "proj_1", "app")
	for _, ev := range []*models.EnvVar{
		{ID: "ev_2", ProjectID: "proj_1", Key: "NODE_ENV", Value: "production"},
		{ID: "ev_1", ProjectID: "proj_1", Key: "API_KEY", Value: "old", IsSecret: true},
	} {
		if err := s.SetEnvVar(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	// Setting an existing key replaces it.
	if err := s.SetEnvVar(ctx, &models.EnvVar{ID: "ev_3", ProjectID: "proj_1", Key: "API_KEY", Value: "new", IsSecret: true}); err != nil {
		t.Fatal(err)
	}

	vars, err := s.GetEnvVarsByProject(ctx, "proj_1")
	if err != nil || len(vars) != 2 {
		t.Fatalf("got %+v, %v", vars, err)
	}
	if vars[0].Key != "API_KEY" || vars[0].Value != "new" || vars[0].ID != "ev_3" || !vars[0].IsSecret || vars[1].Key != "NODE_ENV" {
		t.Fatalf("expected sorted, replaced vars, got %+v %+v", *vars[0], *vars[1])
	}

	if err := s.DeleteEnvVar(ctx, "proj_1", "API_KEY"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteEnvVar(ctx, "proj_1", "MISSING"); err != nil {
		t.Fatalf("deleting a missing key must succeed: %v", err)
	}
	if vars, _ := s.GetEnvVarsByProject(ctx, "proj_1"); len(vars) != 1 {
		t.Fatalf("after delete: %+v", vars)
	}
}

func testDatabaseResource(t *testing.T, s store.Store) {
	mustCreateProject(t, s, "proj_1", "app")
	db := &models.DatabaseResource{
		ID:            "db_res_1",
		ProjectID:     "proj_1",
		Engine:        "AURORA_POSTGRESQL",
		Host:          "rds-proxy.appit.internal",
		Port:          5432,
		DBName:        "db_app",
		DBUser:        "usr_app",
		ConnectionURL: "postgres://usr:pwd@proxy:5432/db_app",
		CreatedAt:     base,
	}
	if err := s.SaveDatabaseResource(ctx, db); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetDatabaseResourceByProject(ctx, "proj_1")
	if err != nil || *got != *db {
		t.Fatalf("get:\n got %+v (%v)\nwant %+v", got, err, *db)
	}

	// Saving again replaces the project's single resource.
	db.Host = "new-proxy.appit.internal"
	if err := s.SaveDatabaseResource(ctx, db); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetDatabaseResourceByProject(ctx, "proj_1"); got.Host != "new-proxy.appit.internal" {
		t.Fatalf("save should replace, got %+v", got)
	}

	if err := s.DeleteDatabaseResource(ctx, "proj_1"); err != nil {
		t.Fatal(err)
	}
	_, err = s.GetDatabaseResourceByProject(ctx, "proj_1")
	wantErr(t, err, store.ErrNotFound, "after delete")
	if err := s.DeleteDatabaseResource(ctx, "proj_1"); err != nil {
		t.Fatalf("deleting a missing resource must succeed: %v", err)
	}
}

func testDomainMappings(t *testing.T, s store.Store) {
	mustCreateProject(t, s, "proj_1", "app")
	for _, dm := range []*models.DomainMapping{
		{ID: "dm_2", ProjectID: "proj_1", Hostname: "www.example.com", Status: "PENDING"},
		{ID: "dm_1", ProjectID: "proj_1", Hostname: "api.example.com", Status: "ACTIVE", ACMCertificateARN: "arn:acm:1"},
	} {
		if err := s.CreateDomainMapping(ctx, dm); err != nil {
			t.Fatal(err)
		}
	}
	wantErr(t, s.CreateDomainMapping(ctx, &models.DomainMapping{ID: "dm_3", ProjectID: "proj_1", Hostname: "www.example.com"}), store.ErrAlreadyExists, "duplicate hostname")
	wantErr(t, s.CreateDomainMapping(ctx, &models.DomainMapping{ID: "dm_1", ProjectID: "proj_1", Hostname: "new.example.com"}), store.ErrAlreadyExists, "duplicate id")

	got, err := s.GetDomainMappingByHostname(ctx, "api.example.com")
	if err != nil || got.ID != "dm_1" || got.ACMCertificateARN != "arn:acm:1" || got.Status != "ACTIVE" {
		t.Fatalf("get: %+v, %v", got, err)
	}
	list, err := s.ListDomainMappingsByProject(ctx, "proj_1")
	if err != nil || len(list) != 2 || list[0].Hostname != "api.example.com" {
		t.Fatalf("list should be sorted by hostname: %+v, %v", list, err)
	}

	if err := s.DeleteDomainMapping(ctx, "dm_1"); err != nil {
		t.Fatal(err)
	}
	wantErr(t, s.DeleteDomainMapping(ctx, "dm_1"), store.ErrNotFound, "delete twice")
	_, err = s.GetDomainMappingByHostname(ctx, "api.example.com")
	wantErr(t, err, store.ErrNotFound, "get after delete")
}

func testConcurrentWrites(t *testing.T, s store.Store) {
	mustCreateProject(t, s, "proj_1", "app")
	const n = 20
	var wg sync.WaitGroup
	errs := make(chan error, 2*n)
	for i := range n {
		wg.Add(2)
		go func() {
			defer wg.Done()
			id := "dep_" + string(rune('a'+i))
			errs <- s.CreateDeployment(ctx, &models.Deployment{ID: id, ProjectID: "proj_1", Status: models.StatusQueued})
		}()
		go func() {
			defer wg.Done()
			// Every goroutine races for the same slug; exactly one may win.
			errs <- s.CreateProject(ctx, &models.Project{ID: "race_" + string(rune('a'+i)), Slug: "contested"})
		}()
	}
	wg.Wait()
	close(errs)

	losers := 0
	for err := range errs {
		switch {
		case err == nil:
		case errors.Is(err, store.ErrAlreadyExists):
			losers++
		default:
			t.Errorf("unexpected error: %v", err)
		}
	}
	list, _ := s.ListDeploymentsByProject(ctx, "proj_1")
	if len(list) != n {
		t.Errorf("expected %d deployments, got %d", n, len(list))
	}
	if losers != n-1 {
		t.Errorf("expected exactly one project to claim the slug, got %d losers of %d", losers, n)
	}
}
