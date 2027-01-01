// Package storetest is a conformance suite that every store.Store
// implementation must pass, so MemStore and Postgres behave identically.
package storetest

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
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
		{"PreviewDatabases", testPreviewDatabases},
		{"ConcurrentWrites", testConcurrentWrites},
		{"Users", testUsers},
		{"APITokens", testAPITokens},
		{"ProjectOwnership", testProjectOwnership},
		{"UserLifecycle", testUserLifecycle},
		{"EraseUser", testEraseUser},
		{"ReplaceUserTokens", testReplaceUserTokens},
		{"TransferProject", testTransferProject},
		{"AuditLog", testAuditLog},
		{"SSOSubject", testSSOSubject},
		{"LoginRequests", testLoginRequests},
		{"Sessions", testSessions},
		{"DeviceAuthorizations", testDeviceAuthorizations},
		{"SCIMProfiles", testSCIMProfiles},
		{"SCIMGroups", testSCIMGroups},
		{"Settings", testSettings},
		{"Organizations", testOrganizations},
		{"TeamsAndGrants", testTeamsAndGrants},
		{"ClaimSkipRule", testClaimSkipRule},
		{"ClaimAcrossProjects", testClaimAcrossProjects},
		{"FinishBuild", testFinishBuild},
		{"DeployChecks", testDeployChecks},
		{"LiveChecks", testLiveChecks},
		{"FailStaleBuilds", testFailStaleBuilds},
		{"ConcurrentClaims", testConcurrentClaims},
		{"FinishDeploy", testFinishDeploy},
		{"ReconcileDeploymentURLs", testReconcileDeploymentURLs},
		{"QueueRollback", testQueueRollback},
		{"Outages", testOutages},
		{"ClaimSkipPerBranch", testClaimSkipPerBranch},
		{"Previews", testPreviews},
		{"Jobs", testJobs},
		{"AppVisits", testAppVisits},
		{"AppVisitDistinct", testAppVisitDistinct},
		{"TaskRuns", testTaskRuns},
		{"SoftDeleteProject", testSoftDeleteProject},
		{"AppAuthPolicy", testAppAuthPolicy},
		{"AppProtectedProjects", testAppProtectedProjects},
		{"AppAuthRequests", testAppAuthRequests},
		{"AppAuthKeys", testAppAuthKeys},
		{"QuotaSettings", testQuotaSettings},
		{"SCIMTokens", testSCIMTokens},
		{"ProjectQuotas", testProjectQuotas},
		{"ConcurrentProjectQuota", testConcurrentProjectQuota},
		{"ClaimLanesAndBuildLimits", testClaimLanesAndBuildLimits},
		{"ReleaseLease", testReleaseLease},
		{"ConcurrentClaimsUnderOrgLimit", testConcurrentClaimsUnderOrgLimit},
		{"HealthQueries", testHealthQueries},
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
		GitRepoPath: "/var/app2it/repos/" + slug + ".git"}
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
		GitRepoPath:     "/var/app2it/repos/my-web-app.git",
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
	want.Kind = models.KindApp
	want.OrgID = models.DefaultOrgID // projects without one join the default organization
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
	p.VerifyFirst = true
	p.GitHubRepo, p.GitHubInstallationID, p.GitHubConfirmed, p.RootDir = "acme/alpha", 42, true, "apps/web"
	p.CreatedAt = base // must be ignored
	if err := s.UpdateProject(ctx, p); err != nil {
		t.Fatalf("update: %v", err)
	}
	got, err := s.GetProjectBySlug(ctx, "alpha-renamed")
	if err != nil || !got.ManualDeploy || !got.VerifyFirst || got.GitHubRepo != "acme/alpha" || got.GitHubInstallationID != 42 || !got.GitHubConfirmed || got.RootDir != "apps/web" {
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

	// The slug is free again.
	mustCreateProject(t, s, "proj_3", "doomed")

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
	if err != nil || !reflect.DeepEqual(*got, *dep) {
		t.Fatalf("get:\n got %+v (%v)\nwant %+v", got, err, *dep)
	}

	if err := s.UpdateDeploymentStatus(ctx, "dep_001", models.StatusDeploying, ""); err != nil {
		t.Fatalf("update status: %v", err)
	}
	got, _ = s.GetDeploymentByID(ctx, "dep_001")
	if got.Status != models.StatusDeploying || got.CompletedAt != nil {
		t.Fatalf("non-terminal status must not set CompletedAt: %+v", got)
	}

	arn, url := "arn:aws:lambda:us-east-1:123:function:app2it-proj_1", "https://app.apps.example.com"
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
	if err := s.SetEnvVar(ctx, &models.EnvVar{ID: "ev_3", ProjectID: "proj_1", Key: "API_KEY", Value: "new", IsSecret: true, Target: models.EnvForBuild}); err != nil {
		t.Fatal(err)
	}

	vars, err := s.GetEnvVarsByProject(ctx, "proj_1")
	if err != nil || len(vars) != 2 {
		t.Fatalf("got %+v, %v", vars, err)
	}
	if vars[0].Key != "API_KEY" || vars[0].Value != "new" || vars[0].ID != "ev_3" || !vars[0].IsSecret || vars[1].Key != "NODE_ENV" ||
		vars[0].Target != models.EnvForBuild || vars[1].Target != models.EnvForBoth {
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
		Host:          "rds-proxy.app2it.internal",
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
	db.Host = "new-proxy.app2it.internal"
	if err := s.SaveDatabaseResource(ctx, db); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetDatabaseResourceByProject(ctx, "proj_1"); got.Host != "new-proxy.app2it.internal" {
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

func testPreviewDatabases(t *testing.T, s store.Store) {
	mustCreateProject(t, s, "proj_1", "app")
	db := &models.DatabaseResource{ID: "db_1", ProjectID: "proj_1", Branch: "feature/x", Engine: "postgres", Host: "h", Port: 5432,
		DBName: "d", DBUser: "u", ConnectionURL: "postgres://u:pw@h/d", CreatedAt: base}
	other := *db
	other.Branch = "a"
	for _, d := range []*models.DatabaseResource{db, &other} {
		if err := s.SavePreviewDatabase(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := s.GetPreviewDatabase(ctx, "proj_1", "feature/x"); err != nil || *got != *db {
		t.Fatalf("get = %+v, %v", got, err)
	}
	list, err := s.ListPreviewDatabases(ctx, "proj_1")
	if err != nil || len(list) != 2 || list[0].Branch != "a" || list[0].ConnectionURL != "" {
		t.Fatalf("list = %+v, %v", list, err)
	}
	// It doesn't count as the project's database.
	_, err = s.GetDatabaseResourceByProject(ctx, "proj_1")
	wantErr(t, err, store.ErrNotFound, "project database")
	for range 2 {
		if err := s.DeletePreviewDatabase(ctx, "proj_1", "a"); err != nil {
			t.Fatal(err)
		}
	}
	_, err = s.GetPreviewDatabase(ctx, "proj_1", "a")
	wantErr(t, err, store.ErrNotFound, "deleted preview database")
	ghost := *db
	ghost.ProjectID = "ghost"
	wantErr(t, s.SavePreviewDatabase(ctx, &ghost), store.ErrNotFound, "unknown project")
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

func mustCreateUser(t *testing.T, s store.Store, id, email string) *models.User {
	t.Helper()
	u := &models.User{ID: id, Email: email, Name: "User " + id}
	if err := s.CreateUser(ctx, u); err != nil {
		t.Fatalf("create user %s: %v", id, err)
	}
	return u
}

func testUsers(t *testing.T, s store.Store) {
	if n, err := s.CountUsers(ctx); err != nil || n != 0 {
		t.Fatalf("empty store: count = %d, %v", n, err)
	}
	u := &models.User{ID: "usr_1", Email: "ada@example.com", Name: "Ada", IsAdmin: true, CreatedAt: base}
	if err := s.CreateUser(ctx, u); err != nil {
		t.Fatalf("create: %v", err)
	}
	wantErr(t, s.CreateUser(ctx, &models.User{ID: "usr_2", Email: "ada@example.com"}), store.ErrAlreadyExists, "duplicate email")
	wantErr(t, s.CreateUser(ctx, &models.User{ID: "usr_1", Email: "other@example.com"}), store.ErrAlreadyExists, "duplicate id")

	got, err := s.GetUserByID(ctx, "usr_1")
	if err != nil || *got != *u {
		t.Fatalf("get by id:\n got %+v (%v)\nwant %+v", got, err, *u)
	}
	byEmail, err := s.GetUserByEmail(ctx, "ada@example.com")
	if err != nil || byEmail.ID != "usr_1" {
		t.Fatalf("get by email: %+v, %v", byEmail, err)
	}
	_, err = s.GetUserByID(ctx, "nope")
	wantErr(t, err, store.ErrNotFound, "missing id")
	_, err = s.GetUserByEmail(ctx, "nope@example.com")
	wantErr(t, err, store.ErrNotFound, "missing email")

	mustCreateUser(t, s, "usr_2", "bob@example.com")
	if n, _ := s.CountUsers(ctx); n != 2 {
		t.Fatalf("count = %d, want 2", n)
	}
}

func testAPITokens(t *testing.T, s store.Store) {
	mustCreateUser(t, s, "usr_1", "ada@example.com")
	mustCreateUser(t, s, "usr_2", "bob@example.com")

	tok := &models.APIToken{ID: "tok_1", UserID: "usr_1", Name: "laptop", Prefix: "app2it_ABCDEF", TokenHash: "hash1", CreatedAt: base}
	if err := s.CreateAPIToken(ctx, tok); err != nil {
		t.Fatalf("create: %v", err)
	}
	wantErr(t, s.CreateAPIToken(ctx, &models.APIToken{ID: "tok_2", UserID: "usr_1", TokenHash: "hash1"}), store.ErrAlreadyExists, "duplicate hash")
	wantErr(t, s.CreateAPIToken(ctx, &models.APIToken{ID: "tok_1", UserID: "usr_1", TokenHash: "hashX"}), store.ErrAlreadyExists, "duplicate id")
	wantErr(t, s.CreateAPIToken(ctx, &models.APIToken{ID: "tok_3", UserID: "ghost", TokenHash: "hash3"}), store.ErrNotFound, "unknown user")

	expires := base.Add(12 * time.Hour)
	if err := s.CreateAPIToken(ctx, &models.APIToken{ID: "tok_exp", UserID: "usr_2", TokenHash: "hashexp", CreatedAt: base, ExpiresAt: &expires}); err != nil {
		t.Fatalf("create expiring: %v", err)
	}
	if got, err := s.GetAPITokenByHash(ctx, "hashexp"); err != nil || got.ExpiresAt == nil || !got.ExpiresAt.Equal(expires) {
		t.Fatalf("expiring token = %+v, %v", got, err)
	}
	scoped := &models.APIToken{ID: "tok_sc", UserID: "usr_2", TokenHash: "hashsc", ScopeProjects: []string{"prj_a", "prj_b"}, ScopeRole: "builder"}
	if err := s.CreateAPIToken(ctx, scoped); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetAPITokenByHash(ctx, "hashsc"); !reflect.DeepEqual(got.ScopeProjects, []string{"prj_a", "prj_b"}) || got.ScopeRole != "builder" || !got.Scoped() {
		t.Fatalf("scoped token = %+v", got)
	}
	if got, _ := s.GetAPITokenByHash(ctx, "hashexp"); got.Scoped() || got.ScopeProjects != nil {
		t.Fatalf("unscoped token reads as scoped: %+v", got)
	}

	got, err := s.GetAPITokenByHash(ctx, "hash1")
	if err != nil || !reflect.DeepEqual(*got, *tok) {
		t.Fatalf("get by hash:\n got %+v (%v)\nwant %+v", got, err, *tok)
	}
	_, err = s.GetAPITokenByHash(ctx, "nope")
	wantErr(t, err, store.ErrNotFound, "missing hash")

	used := base.Add(time.Hour)
	if err := s.TouchAPIToken(ctx, "tok_1", used); err != nil {
		t.Fatalf("touch: %v", err)
	}
	got, _ = s.GetAPITokenByHash(ctx, "hash1")
	if got.LastUsedAt == nil || !got.LastUsedAt.Equal(used) {
		t.Fatalf("LastUsedAt = %v, want %v", got.LastUsedAt, used)
	}
	wantErr(t, s.TouchAPIToken(ctx, "nope", used), store.ErrNotFound, "touch missing")

	if err := s.CreateAPIToken(ctx, &models.APIToken{ID: "tok_4", UserID: "usr_1", TokenHash: "hash4", CreatedAt: base.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateAPIToken(ctx, &models.APIToken{ID: "tok_5", UserID: "usr_2", TokenHash: "hash5"}); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListAPITokensByUser(ctx, "usr_1")
	if err != nil || len(list) != 2 || list[0].ID != "tok_1" || list[1].ID != "tok_4" {
		t.Fatalf("list should be the user's tokens oldest first: %+v, %v", list, err)
	}

	// Users can only delete their own tokens.
	all, err := s.ListAPITokens(ctx)
	if err != nil || len(all) != 5 || all[0].ID != "tok_1" && all[0].ID != "tok_exp" {
		t.Fatalf("all tokens, oldest first: %v %+v", err, all)
	}
	wantErr(t, s.DeleteAPIToken(ctx, "usr_2", "tok_1"), store.ErrNotFound, "delete another user's token")
	if err := s.DeleteAPIToken(ctx, "usr_1", "tok_1"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	_, err = s.GetAPITokenByHash(ctx, "hash1")
	wantErr(t, err, store.ErrNotFound, "deleted token")
	wantErr(t, s.DeleteAPIToken(ctx, "usr_1", "tok_1"), store.ErrNotFound, "delete twice")
}

func testProjectOwnership(t *testing.T, s store.Store) {
	mustCreateUser(t, s, "usr_1", "ada@example.com")
	mustCreateUser(t, s, "usr_2", "bob@example.com")
	for i, p := range []*models.Project{
		{ID: "proj_a", Slug: "a", OwnerID: "usr_1"},
		{ID: "proj_b", Slug: "b", OwnerID: "usr_2"},
		{ID: "proj_c", Slug: "c", OwnerID: "usr_1"},
		{ID: "proj_d", Slug: "d"}, // created before auth: no owner
	} {
		p.CreatedAt = base.Add(time.Duration(i) * time.Minute)
		if err := s.CreateProject(ctx, p); err != nil {
			t.Fatalf("create %s: %v", p.ID, err)
		}
	}
	wantErr(t, s.CreateProject(ctx, &models.Project{ID: "proj_x", Slug: "x", OwnerID: "ghost"}), store.ErrNotFound, "unknown owner")

	list, err := s.ListProjectsByOwner(ctx, "usr_1")
	if err != nil || len(list) != 2 || list[0].ID != "proj_a" || list[1].ID != "proj_c" {
		t.Fatalf("usr_1 projects: %+v, %v", list, err)
	}
	if d, _ := s.GetProjectByID(ctx, "proj_d"); d.OwnerID != "" {
		t.Fatalf("ownerless project OwnerID = %q", d.OwnerID)
	}

	// Ownership can be assigned and transferred.
	d, _ := s.GetProjectByID(ctx, "proj_d")
	d.OwnerID = "usr_2"
	if err := s.UpdateProject(ctx, d); err != nil {
		t.Fatalf("assign owner: %v", err)
	}
	if list, _ := s.ListProjectsByOwner(ctx, "usr_2"); len(list) != 2 {
		t.Fatalf("usr_2 should own 2 projects, got %+v", list)
	}
	d.OwnerID = "ghost"
	wantErr(t, s.UpdateProject(ctx, d), store.ErrNotFound, "assign unknown owner")
}

// queue creates QUEUED deployments for a project, one minute apart, from
// specs like "push:a" or "manual:r".
func queue(t *testing.T, s store.Store, projectID string, start time.Time, specs ...string) {
	t.Helper()
	for i, spec := range specs {
		trigger, id, _ := strings.Cut(spec, ":")
		d := &models.Deployment{ID: id, ProjectID: projectID, Trigger: models.DeploymentTrigger(trigger),
			Status: models.StatusQueued, CreatedAt: start.Add(time.Duration(i) * time.Minute)}
		if err := s.CreateDeployment(ctx, d); err != nil {
			t.Fatalf("queue %s: %v", id, err)
		}
	}
}

func status(t *testing.T, s store.Store, id string) *models.Deployment {
	t.Helper()
	d, err := s.GetDeploymentByID(ctx, id)
	if err != nil {
		t.Fatalf("get %s: %v", id, err)
	}
	return d
}

func claim(t *testing.T, s store.Store) *models.Deployment {
	t.Helper()
	d, err := s.ClaimNextDeployment(ctx)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	return d
}

// finish completes a build with no deployer (terminal BUILT).
func finish(t *testing.T, s store.Store, id string) {
	t.Helper()
	if err := s.FinishBuild(ctx, id, models.BuildResult{Status: models.StatusBuilt, ArtifactKey: "k"}); err != nil {
		t.Fatalf("finish %s: %v", id, err)
	}
}

// startDeploy completes a build and hands it to the deployer (DEPLOYING).
func startDeploy(t *testing.T, s store.Store, id string) {
	t.Helper()
	if err := s.FinishBuild(ctx, id, models.BuildResult{Status: models.StatusDeploying, ArtifactKey: "k"}); err != nil {
		t.Fatalf("start deploy %s: %v", id, err)
	}
}

func testClaimSkipRule(t *testing.T, s store.Store) {
	_, err := s.ClaimNextDeployment(ctx)
	wantErr(t, err, store.ErrNotFound, "empty queue")

	// push A -> rollback R -> push B: R runs, then B; A is skipped.
	mustCreateProject(t, s, "proj_1", "one")
	queue(t, s, "proj_1", base, "push:a", "manual:r", "push:b")

	d := claim(t, s)
	if d.ID != "r" || d.Status != models.StatusBuilding || d.StartedAt == nil {
		t.Fatalf("first claim = %+v, want r BUILDING", d)
	}
	if a := status(t, s, "a"); a.Status != models.StatusSkipped || a.CompletedAt == nil || !strings.Contains(a.ErrorMessage, "b") {
		t.Fatalf("a should be skipped in favor of b: %+v", a)
	}
	// One build per project: nothing more while r is building.
	_, err = s.ClaimNextDeployment(ctx)
	wantErr(t, err, store.ErrNotFound, "project already building")

	finish(t, s, "r")
	if d := claim(t, s); d.ID != "b" {
		t.Fatalf("second claim = %s, want b", d.ID)
	}
	finish(t, s, "b")

	// push A -> push B -> rollback R: only R runs.
	mustCreateProject(t, s, "proj_2", "two")
	queue(t, s, "proj_2", base, "push:a2", "push:b2", "manual:r2")
	if d := claim(t, s); d.ID != "r2" {
		t.Fatalf("claim = %s, want r2", d.ID)
	}
	for _, id := range []string{"a2", "b2"} {
		if st := status(t, s, id).Status; st != models.StatusSkipped {
			t.Errorf("%s status = %s, want SKIPPED", id, st)
		}
	}

	// Manual deployments are never skipped, even with newer ones queued.
	mustCreateProject(t, s, "proj_3", "three")
	queue(t, s, "proj_3", base, "manual:m1", "manual:m2")
	if d := claim(t, s); d.ID != "m1" {
		t.Fatalf("claim = %s, want m1", d.ID)
	}
	if st := status(t, s, "m2").Status; st != models.StatusQueued {
		t.Fatalf("m2 status = %s, want QUEUED", st)
	}
}

func testClaimAcrossProjects(t *testing.T, s store.Store) {
	mustCreateProject(t, s, "proj_1", "one")
	mustCreateProject(t, s, "proj_2", "two")
	queue(t, s, "proj_1", base.Add(time.Hour), "manual:late")
	queue(t, s, "proj_2", base, "manual:early")

	// Projects are served by their oldest waiting deployment, and a busy
	// project does not block others.
	if d := claim(t, s); d.ID != "early" {
		t.Fatalf("first claim = %s, want early", d.ID)
	}
	if d := claim(t, s); d.ID != "late" {
		t.Fatalf("second claim = %s, want late", d.ID)
	}
	_, err := s.ClaimNextDeployment(ctx)
	wantErr(t, err, store.ErrNotFound, "all projects building")
}

func testFinishBuild(t *testing.T, s store.Store) {
	mustCreateProject(t, s, "proj_1", "one")
	if err := s.CreateDeployment(ctx, &models.Deployment{ID: "started", ProjectID: "proj_1", CommitSHA: "abc", Trigger: models.TriggerPush,
		TriggeredBy: "usr_1", Status: models.StatusBuilt, CreatedAt: base}); err != nil {
		t.Fatal(err)
	}
	if d := status(t, s, "started"); d.TriggeredBy != "usr_1" {
		t.Fatalf("started by %q, want usr_1", d.TriggeredBy)
	}
	mustCreateProject(t, s, "proj_2", "two")
	queue(t, s, "proj_1", base, "manual:ok")
	queue(t, s, "proj_2", base, "manual:bad")

	wantErr(t, s.FinishBuild(ctx, "ok", models.BuildResult{Status: models.StatusDeploying}), store.ErrNotFound, "finish before claim")
	claim(t, s)
	claim(t, s)

	if err := s.FinishBuild(ctx, "ok", models.BuildResult{Status: models.StatusDeploying, Log: "built", ArtifactKey: "proj_1/ok.zip", ArtifactVersion: "v42"}); err != nil {
		t.Fatal(err)
	}
	d := status(t, s, "ok")
	if d.Status != models.StatusDeploying || d.BuildLog != "built" || d.S3ArtifactKey != "proj_1/ok.zip" || d.ArtifactVersion != "v42" || d.CompletedAt != nil {
		t.Fatalf("after success: %+v", d)
	}

	if err := s.FinishBuild(ctx, "bad", models.BuildResult{Status: models.StatusFailed, Log: "npm ERR!", Error: "build failed"}); err != nil {
		t.Fatal(err)
	}
	d = status(t, s, "bad")
	if d.Status != models.StatusFailed || d.ErrorMessage != "build failed" || d.BuildLog != "npm ERR!" || d.CompletedAt == nil {
		t.Fatalf("after failure: %+v", d)
	}

	wantErr(t, s.FinishBuild(ctx, "ok", models.BuildResult{Status: models.StatusFailed}), store.ErrNotFound, "finish twice")
}

func testFailStaleBuilds(t *testing.T, s store.Store) {
	mustCreateProject(t, s, "proj_1", "one")
	mustCreateProject(t, s, "proj_2", "two")
	queue(t, s, "proj_1", base, "manual:stuck")
	claim(t, s)
	cutoff := time.Now().Add(time.Second)
	queue(t, s, "proj_2", base, "manual:fresh")

	n, err := s.FailStaleBuilds(ctx, cutoff, "interrupted")
	if err != nil || n != 1 {
		t.Fatalf("failed %d, %v; want 1", n, err)
	}
	if d := status(t, s, "stuck"); d.Status != models.StatusFailed || d.ErrorMessage != "interrupted" || d.CompletedAt == nil {
		t.Fatalf("stuck: %+v", d)
	}
	if st := status(t, s, "fresh").Status; st != models.StatusQueued {
		t.Fatalf("queued deployments must not be touched, got %s", st)
	}
	// The project can build again.
	queue(t, s, "proj_1", base.Add(time.Hour), "manual:next")
	claim(t, s) // fresh (oldest)
	if d := claim(t, s); d.ID != "next" {
		t.Fatalf("claim = %s, want next", d.ID)
	}
}

func testConcurrentClaims(t *testing.T, s store.Store) {
	const projects, perProject, workers = 5, 3, 12
	for p := range projects {
		pid := "proj_" + string(rune('a'+p))
		mustCreateProject(t, s, pid, "slug-"+string(rune('a'+p)))
		var specs []string
		for i := range perProject {
			specs = append(specs, "manual:"+pid+"_"+string(rune('0'+i)))
		}
		queue(t, s, pid, base, specs...)
	}

	var wg sync.WaitGroup
	results := make(chan *models.Deployment, workers)
	errs := make(chan error, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d, err := s.ClaimNextDeployment(ctx)
			if err != nil {
				errs <- err
				return
			}
			results <- d
		}()
	}
	wg.Wait()
	close(results)
	close(errs)

	perProj := map[string]int{}
	for d := range results {
		perProj[d.ProjectID]++
	}
	for err := range errs {
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("unexpected error: %v", err)
		}
	}
	if len(perProj) != projects {
		t.Fatalf("expected one claim for each of %d projects, got %v", projects, perProj)
	}
	for pid, n := range perProj {
		if n != 1 {
			t.Errorf("project %s claimed %d times concurrently", pid, n)
		}
	}
}

func testFinishDeploy(t *testing.T, s store.Store) {
	mustCreateProject(t, s, "proj_1", "one")
	queue(t, s, "proj_1", base, "manual:d1")
	queue(t, s, "proj_1", base.Add(time.Hour), "manual:d2")
	claim(t, s)

	wantErr(t, s.FinishDeploy(ctx, "d1", models.DeployOutcome{Status: models.StatusReady}), store.ErrNotFound, "finish deploy while building")
	startDeploy(t, s, "d1")

	// A deploying project is busy: d2 waits.
	_, err := s.ClaimNextDeployment(ctx)
	wantErr(t, err, store.ErrNotFound, "claim while deploying")
	// Stale recovery covers deploying too, but only past the cutoff.
	if n, err := s.FailStaleBuilds(ctx, base, "stale"); err != nil || n != 0 {
		t.Fatalf("FailStaleBuilds = %d, %v", n, err)
	}

	o := models.DeployOutcome{Status: models.StatusReady, FunctionARN: "arn:rev", URL: "https://x.on.aws", Log: "build+deploy log",
		RevisionID: "rev-1", ColdResponseMS: 900, WarmResponseMS: 40}
	if err := s.FinishDeploy(ctx, "d1", o); err != nil {
		t.Fatal(err)
	}
	d := status(t, s, "d1")
	if d.Status != models.StatusReady || d.FunctionARN != "arn:rev" || d.DeployedURL != "https://x.on.aws" || d.BuildLog != "build+deploy log" || d.CompletedAt == nil ||
		d.RevisionID != "rev-1" || d.ColdResponseMS != 900 || d.WarmResponseMS != 40 {
		t.Fatalf("after deploy: %+v", d)
	}
	wantErr(t, s.FinishDeploy(ctx, "d1", o), store.ErrNotFound, "finish deploy twice")
	if d := claim(t, s); d.ID != "d2" {
		t.Fatalf("claim after deploy = %s, want d2", d.ID)
	}

	// A deploy left running by a crash is recovered.
	startDeploy(t, s, "d2")
	if n, err := s.FailStaleBuilds(ctx, time.Now().Add(time.Second), "stale"); err != nil || n != 1 {
		t.Fatalf("FailStaleBuilds = %d, %v; want 1", n, err)
	}
	if st := status(t, s, "d2").Status; st != models.StatusFailed {
		t.Fatalf("stale deploy status = %s", st)
	}
}

func testReconcileDeploymentURLs(t *testing.T, s store.Store) {
	mustCreateProject(t, s, "prj_one", "one")
	mustCreateProject(t, s, "prj_two", "two")
	for _, d := range []*models.Deployment{
		{ID: "ready", ProjectID: "prj_one", Status: models.StatusReady, FunctionARN: "arn:revision", DeployedURL: "https://old.on.aws", CompletedAt: &base},
		{ID: "failed", ProjectID: "prj_one", Status: models.StatusFailed, ErrorMessage: "failure", CompletedAt: &base},
		{ID: "other", ProjectID: "prj_two", Status: models.StatusReady, FunctionARN: "arn:other", DeployedURL: "https://other.on.aws", CompletedAt: &base},
		{ID: "empty", ProjectID: "prj_one", Status: models.StatusReady},
	} {
		if err := s.CreateDeployment(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	before := map[string]*models.Deployment{}
	for _, id := range []string{"ready", "failed", "other", "empty"} {
		d, err := s.GetDeploymentByID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		before[id] = d
	}
	if err := s.ReconcileDeploymentURLs(ctx, "prj_one", "https://one.platform.test"); err != nil {
		t.Fatal(err)
	}
	for id, expected := range before {
		if id == "ready" {
			expected.DeployedURL = "https://one.platform.test"
		}
		actual, err := s.GetDeploymentByID(ctx, id)
		if err != nil || !reflect.DeepEqual(actual, expected) {
			t.Fatalf("%s collateral mutation: actual%+v expected%+v err%v", id, actual, expected, err)
		}
	}
}

func testQueueRollback(t *testing.T, s store.Store) {
	mustCreateProject(t, s, "proj_1", "app")
	queue(t, s, "proj_1", base, "push:good")
	claim(t, s)
	if err := s.FinishBuild(ctx, "good", models.BuildResult{Status: models.StatusDeploying, ArtifactKey: "proj_1/good.zip",
		ArtifactVersion: "v1", Entry: "server.js", Runtime: "nodejs26.x"}); err != nil {
		t.Fatal(err)
	}
	if got := status(t, s, "good"); got.Entry != "server.js" || got.Runtime != "nodejs26.x" {
		t.Fatalf("entry or runtime not recorded: %+v", got)
	}

	rollback := func(id string) *models.Deployment {
		return &models.Deployment{ID: id, ProjectID: "proj_1", CommitSHA: "abc", Branch: "main", Trigger: models.TriggerRollback,
			Status: models.StatusQueued, SourceDeploymentID: "good", CreatedAt: base.Add(time.Hour)}
	}
	paused, err := s.QueueRollback(ctx, rollback("rb1"), event(models.AuditDeployRollback, "project", "proj_1"))
	if err != nil || !paused {
		t.Fatalf("first rollback: paused=%v err=%v", paused, err)
	}
	if got := status(t, s, "rb1"); got.SourceDeploymentID != "good" || got.Trigger != models.TriggerRollback || got.Status != models.StatusQueued {
		t.Fatalf("rollback deployment: %+v", got)
	}
	if p, _ := s.GetProjectByID(ctx, "proj_1"); !p.ManualDeploy {
		t.Fatal("rollback must pause auto-deploy")
	}
	// Auto-deploy already off: nothing more to pause.
	paused, err = s.QueueRollback(ctx, rollback("rb2"), event(models.AuditDeployRollback, "project", "proj_1"))
	if err != nil || paused {
		t.Fatalf("second rollback: paused=%v err=%v", paused, err)
	}
	_, err = s.QueueRollback(ctx, rollback("rb2"), event(models.AuditDeployRollback, "project", "proj_1"))
	wantErr(t, err, store.ErrAlreadyExists, "duplicate rollback")
	missing := rollback("rb3")
	missing.ProjectID = "proj_x"
	_, err = s.QueueRollback(ctx, missing, event(models.AuditDeployRollback, "project", "proj_x"))
	wantErr(t, err, store.ErrNotFound, "unknown project")
	if _, err := s.GetDeploymentByID(ctx, "rb3"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("failed rollback left a deployment: %v", err)
	}

	events, err := s.ListAuditEvents(ctx, 0, 10)
	if err != nil || len(events) != 2 {
		t.Fatalf("audit: %d events, %v", len(events), err)
	}
	if events[0].Detail["auto_deploy_paused"] != "true" || events[1].Detail["auto_deploy_paused"] != "false" {
		t.Fatalf("audit details: %v / %v", events[0].Detail, events[1].Detail)
	}
}

func testClaimSkipPerBranch(t *testing.T, s store.Store) {
	mustCreateProject(t, s, "proj_1", "app")
	for i, spec := range []struct{ id, branch, target string }{
		{"main1", "main", models.TargetLive}, {"feat1", "feat", models.TargetPreview},
		{"main2", "main", models.TargetLive}, {"feat2", "feat", models.TargetPreview},
	} {
		if err := s.CreateDeployment(ctx, &models.Deployment{ID: spec.id, ProjectID: "proj_1", Branch: spec.branch, Target: spec.target,
			Trigger: models.TriggerPush, Status: models.StatusQueued, CreatedAt: base.Add(time.Duration(i) * time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	// A preview push never skips a production push: each branch keeps its newest.
	if d := claim(t, s); d.ID != "main2" || d.Target != models.TargetLive {
		t.Fatalf("first claim = %+v, want main2", d)
	}
	for id, want := range map[string]models.DeploymentStatus{"main1": models.StatusSkipped, "feat1": models.StatusSkipped, "feat2": models.StatusQueued} {
		if got := status(t, s, id).Status; got != want {
			t.Errorf("%s = %s, want %s", id, got, want)
		}
	}
	finish(t, s, "main2")
	if d := claim(t, s); d.ID != "feat2" || d.Target != models.TargetPreview {
		t.Fatalf("second claim = %+v, want feat2", d)
	}
}

func testPreviews(t *testing.T, s store.Store) {
	mustCreateProject(t, s, "proj_1", "shop")
	// A legacy project whose slug equals a preview label forces a suffix.
	mustCreateProject(t, s, "proj_2", "shop--taken")

	p, err := s.TouchPreview(ctx, "proj_1", "shop", "feature/Login", base)
	if err != nil {
		t.Fatal(err)
	}
	if p.Label != "shop--feature-login" || p.Endpoint != models.PreviewEndpoint("feature/Login") || !p.LastPushAt.Equal(base) || p.RemoveRequested {
		t.Fatalf("new preview = %+v", p)
	}
	// Another branch reducing to the same label gets a unique one.
	q, err := s.TouchPreview(ctx, "proj_1", "shop", "feature-login", base)
	if err != nil || q.Label == p.Label || q.Label != models.PreviewLabel("shop", "feature-login", true) {
		t.Fatalf("clashing preview = %+v, %v", q, err)
	}
	if r, err := s.TouchPreview(ctx, "proj_1", "shop", "taken", base); err != nil || r.Label == "shop--taken" {
		t.Fatalf("label used by a project = %+v, %v", r, err)
	}
	_, err = s.TouchPreview(ctx, "proj_x", "x", "b", base)
	wantErr(t, err, store.ErrNotFound, "preview of unknown project")

	if err := s.SetPreviewDeployment(ctx, "proj_1", "feature/Login", "dep_1", "abc", "https://shop--feature-login.example.com", models.PreviewDatabaseOwn); err != nil {
		t.Fatal(err)
	}
	wantErr(t, s.SetPreviewDeployment(ctx, "proj_1", "nope", "d", "c", "u", ""), store.ErrNotFound, "deployment of missing preview")
	if err := s.RequestPreviewRemoval(ctx, "proj_1", "feature/Login"); err != nil {
		t.Fatal(err)
	}
	// A new push keeps the label and record, and cancels the removal.
	later := base.Add(48 * time.Hour)
	again, err := s.TouchPreview(ctx, "proj_1", "shop", "feature/Login", later)
	if err != nil || again.Label != p.Label || again.RemoveRequested || !again.LastPushAt.Equal(later) {
		t.Fatalf("touched preview = %+v, %v", again, err)
	}
	got, err := s.GetPreview(ctx, "proj_1", "feature/Login")
	if err != nil || got.DeploymentID != "dep_1" || got.URL == "" || got.RemoveRequested || got.Database != models.PreviewDatabaseOwn {
		t.Fatalf("get = %+v, %v", got, err)
	}

	list, err := s.ListPreviews(ctx, "proj_1")
	if err != nil || len(list) != 3 || list[0].Branch != "feature-login" || list[1].Branch != "feature/Login" {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if err := s.RequestPreviewRemoval(ctx, "proj_1", "taken"); err != nil {
		t.Fatal(err)
	}
	expired, err := s.ListExpiredPreviews(ctx, base.Add(time.Hour))
	if err != nil || len(expired) != 2 || expired[0].Branch != "feature-login" || expired[1].Branch != "taken" {
		t.Fatalf("expired = %+v, %v", expired, err)
	}
	// A push since the list was read keeps the preview.
	wantErr(t, s.DeletePreview(ctx, "proj_1", "feature/Login", base.Add(time.Hour)), store.ErrNotFound, "delete a revived preview")
	if err := s.DeletePreview(ctx, "proj_1", "feature-login", base.Add(time.Hour)); err != nil {
		t.Fatalf("delete an idle preview: %v", err)
	}
	if err := s.DeletePreview(ctx, "proj_1", "taken", base.Add(-time.Hour)); err != nil {
		t.Fatalf("delete a preview whose removal was requested: %v", err)
	}
	wantErr(t, s.DeletePreview(ctx, "proj_1", "taken", base.Add(time.Hour)), store.ErrNotFound, "delete twice")
	_, err = s.GetPreview(ctx, "proj_1", "taken")
	wantErr(t, err, store.ErrNotFound, "deleted preview")
	wantErr(t, s.RequestPreviewRemoval(ctx, "proj_1", "taken"), store.ErrNotFound, "remove missing")

	if err := s.DeleteProject(ctx, "proj_1"); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.ListPreviews(ctx, "proj_1"); len(list) != 0 {
		t.Fatalf("previews survived project deletion: %+v", list)
	}
}

func testJobs(t *testing.T, s store.Store) {
	mustCreateProject(t, s, "proj_1", "app")
	at := func(m int) time.Time { return base.Add(time.Duration(m) * time.Minute) }
	jobs := []models.Job{
		{Name: "report", Schedule: "0 3 * * *", Path: "/jobs/report", TimeoutSeconds: 60, NextRun: at(10)},
		{Name: "sync", Schedule: "*/5 * * * *", Path: "/jobs/sync", TimeoutSeconds: 30, NextRun: at(5)},
	}
	if err := s.SetJobs(ctx, "proj_1", jobs); err != nil {
		t.Fatal(err)
	}
	wantErr(t, s.SetJobs(ctx, "proj_x", jobs), store.ErrNotFound, "jobs of unknown project")

	due, err := s.ListDueJobs(ctx, at(7))
	if err != nil || len(due) != 1 || due[0].Name != "sync" || due[0].ProjectID != "proj_1" || !due[0].NextRun.Equal(at(5)) {
		t.Fatalf("due = %+v, %v", due, err)
	}
	// One claim per scheduled time.
	if ok, err := s.ClaimJob(ctx, "proj_1", "sync", at(5), at(10)); err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	if ok, _ := s.ClaimJob(ctx, "proj_1", "sync", at(5), at(10)); ok {
		t.Fatal("a job was claimed twice for one scheduled time")
	}

	// A redeploy keeps NextRun for unchanged schedules, resets changed ones,
	// updates paths and removes jobs no longer declared.
	if err := s.SetJobs(ctx, "proj_1", []models.Job{
		{Name: "sync", Schedule: "*/5 * * * *", Path: "/jobs/sync2", TimeoutSeconds: 30, NextRun: at(99)},
		{Name: "cleanup", Schedule: "@daily", Path: "/jobs/cleanup", TimeoutSeconds: 60, NextRun: at(60)},
	}); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListJobs(ctx, "proj_1")
	if err != nil || len(list) != 2 || list[0].Name != "cleanup" || list[1].Name != "sync" || !list[1].NextRun.Equal(at(10)) || list[1].Path != "/jobs/sync2" {
		t.Fatalf("jobs after redeploy = %+v, %v", list, err)
	}

	for i, id := range []string{"run_1", "run_2", "run_3"} {
		job := "sync"
		if i == 1 {
			job = "cleanup"
		}
		if err := s.CreateJobRun(ctx, &models.JobRun{ID: id, ProjectID: "proj_1", Job: job, Trigger: "schedule", StartedAt: at(i)}); err != nil {
			t.Fatal(err)
		}
	}
	wantErr(t, s.CreateJobRun(ctx, &models.JobRun{ID: "run_1", ProjectID: "proj_1", Job: "sync", StartedAt: base}), store.ErrAlreadyExists, "duplicate run")
	if err := s.FinishJobRun(ctx, "run_1", at(1), 200, ""); err != nil {
		t.Fatal(err)
	}
	wantErr(t, s.FinishJobRun(ctx, "run_1", at(2), 500, "again"), store.ErrNotFound, "finish twice")
	runs, err := s.ListJobRuns(ctx, "proj_1", "sync", 10)
	if err != nil || len(runs) != 2 || runs[0].ID != "run_3" || runs[1].ID != "run_1" || !runs[1].Succeeded() || runs[0].FinishedAt != nil {
		t.Fatalf("sync runs = %+v, %v", runs, err)
	}
	if all, _ := s.ListJobRuns(ctx, "proj_1", "", 2); len(all) != 2 || all[0].ID != "run_3" {
		t.Fatalf("limited runs = %+v", all)
	}

	// A restart closes the runs that were open, and only those.
	if n, err := s.InterruptJobRuns(ctx, at(2), "restarted"); err != nil || n != 1 {
		t.Fatalf("interrupted = %d, %v", n, err)
	}
	runs, err = s.ListJobRuns(ctx, "proj_1", "", 10)
	if err != nil || len(runs) != 3 || runs[0].FinishedAt != nil || runs[1].FinishedAt == nil || runs[1].Error != "restarted" || runs[1].Succeeded() || !runs[2].Succeeded() {
		t.Fatalf("runs after a restart = %+v, %v", runs, err)
	}

	// Deployments carry the jobs their build found.
	queue(t, s, "proj_1", base, "push:d1")
	claim(t, s)
	if err := s.FinishBuild(ctx, "d1", models.BuildResult{Status: models.StatusBuilt, ArtifactKey: "k", Jobs: jobs,
		Tasks: []models.Task{{Name: "backfill", Trigger: "manual", Path: "/b", TimeoutSeconds: 900, Progress: true}}}); err != nil {
		t.Fatal(err)
	}
	if d := status(t, s, "d1"); len(d.Jobs) != 2 || d.Jobs[1].Path != "/jobs/sync" {
		t.Fatalf("deployment jobs = %+v", d.Jobs)
	} else if len(d.DeclaredTasks) != 1 || d.DeclaredTasks[0].TimeoutSeconds != 900 || !d.DeclaredTasks[0].Progress {
		t.Fatalf("deployment tasks = %+v", d.DeclaredTasks)
	}
	if err := s.DeleteProject(ctx, "proj_1"); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.ListJobs(ctx, "proj_1"); len(list) != 0 {
		t.Fatal("jobs survived project deletion")
	}
}

func testTaskRuns(t *testing.T, s store.Store) {
	mustCreateProject(t, s, "proj_1", "shop")
	run := func(id, dep string, at time.Time) *models.TaskRun {
		return &models.TaskRun{ID: id, ProjectID: "proj_1", DeploymentID: dep, Task: "migrate", Trigger: "deploy", StartedAt: at}
	}
	for _, r := range []*models.TaskRun{run("t2", "d1", base.Add(time.Minute)), run("t1", "d1", base), run("t3", "d2", base)} {
		if err := s.CreateTaskRun(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	wantErr(t, s.CreateTaskRun(ctx, run("t1", "d1", base)), store.ErrAlreadyExists, "duplicate run")
	if err := s.FinishTaskRun(ctx, "t1", base.Add(time.Second), 200, "", "applied 2", 0); err != nil {
		t.Fatal(err)
	}
	wantErr(t, s.FinishTaskRun(ctx, "t1", base, 500, "again", "", 0), store.ErrNotFound, "finish twice")
	runs, err := s.ListTaskRuns(ctx, "proj_1", []string{"d1", "d9"})
	if err != nil || len(runs) != 2 || runs[0].ID != "t1" || runs[0].Output != "applied 2" || runs[0].HTTPStatus != 200 || runs[1].FinishedAt != nil {
		t.Fatalf("runs = %+v, %v", runs, err)
	}
	if n, err := s.InterruptTaskRuns(ctx, base.Add(time.Hour), "restarted"); err != nil || n != 2 {
		t.Fatalf("interrupted %d, %v", n, err)
	}
	if none, err := s.ListTaskRuns(ctx, "proj_1", nil); err != nil || len(none) != 0 {
		t.Fatalf("runs of no deployments = %+v, %v", none, err)
	}
	manual := func(id, task, branch string, at time.Time) *models.TaskRun {
		return &models.TaskRun{ID: id, ProjectID: "proj_1", DeploymentID: "d1", Task: task, Trigger: "manual", StartedBy: "usr_1", Branch: branch, StartedAt: at}
	}
	for _, r := range []*models.TaskRun{manual("m1", "backfill", "", base), manual("m2", "backfill", "fix", base.Add(time.Minute)), manual("m3", "report", "", base.Add(2*time.Minute))} {
		if err := s.CreateTaskRun(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SaveTaskOutput(ctx, "m1", "line 9\n", 40); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetTaskRun(ctx, "proj_1", "m1"); err != nil || got.Output != "line 9\n" || got.OutputDropped != 40 || got.StartedBy != "usr_1" || got.FinishedAt != nil {
		t.Fatalf("running run = %+v, %v", got, err)
	}
	if err := s.FinishTaskRun(ctx, "m1", base.Add(time.Hour), 200, "", "done\n", 47); err != nil {
		t.Fatal(err)
	}
	wantErr(t, s.SaveTaskOutput(ctx, "m1", "late", 0), store.ErrNotFound, "save after the end")
	if got, err := s.GetTaskRun(ctx, "proj_1", "m1"); err != nil || got.Output != "done\n" || got.OutputDropped != 47 {
		t.Fatalf("finished run = %+v, %v", got, err)
	}
	_, err = s.GetTaskRun(ctx, "proj_2", "m1")
	wantErr(t, err, store.ErrNotFound, "another project's run")
	if list, err := s.ListManualTaskRuns(ctx, "proj_1", "", 2); err != nil || len(list) != 2 || list[0].ID != "m3" || list[1].ID != "m2" || list[1].Branch != "fix" {
		t.Fatalf("manual runs = %+v, %v", list, err)
	}
	if list, err := s.ListManualTaskRuns(ctx, "proj_1", "backfill", 10); err != nil || len(list) != 2 {
		t.Fatalf("one task's runs = %+v, %v", list, err)
	}
	if runs, err := s.ListTaskRuns(ctx, "proj_1", []string{"d1"}); err != nil || len(runs) != 2 {
		t.Fatalf("a deployment's runs include ones by hand: %+v, %v", runs, err)
	}
}

func testSoftDeleteProject(t *testing.T, s store.Store) {
	mustCreateProject(t, s, "proj_1", "shop")
	mustCreateProject(t, s, "proj_2", "other")
	if err := s.SetEnvVar(ctx, &models.EnvVar{ID: "ev_1", ProjectID: "proj_1", Key: "TOKEN", Value: "secret"}); err != nil {
		t.Fatal(err)
	}
	queue(t, s, "proj_1", base, "push:ready", "push:waiting")
	mustCreateUser(t, s, "usr_visitor", "visitor@example.com")
	if err := s.RecordAppVisit(ctx, "proj_1", "usr_visitor", base); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAppProtection(ctx, "proj_1", true, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAppGrant(ctx, &models.AppGrant{ProjectID: "proj_1", SubjectType: models.AppGrantUser, SubjectID: "usr_visitor", Role: "viewer"}, true, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TouchPreview(ctx, "proj_1", "shop", "feature", base); err != nil {
		t.Fatal(err)
	}
	if err := s.SetJobs(ctx, "proj_1", []models.Job{{Name: "sync", Schedule: "@daily", Path: "/s", TimeoutSeconds: 60, NextRun: base}}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateJobRun(ctx, &models.JobRun{ID: "run_1", ProjectID: "proj_1", Job: "sync", Trigger: "schedule", StartedAt: base}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateTaskRun(ctx, &models.TaskRun{ID: "trun_1", ProjectID: "proj_1", DeploymentID: "waiting", Task: "migrate", Trigger: "deploy", StartedAt: base}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveDatabaseResource(ctx, &models.DatabaseResource{ID: "db_1", ProjectID: "proj_1", DBName: "app2it_proj_1"}); err != nil {
		t.Fatal(err)
	}
	_, err := s.SoftDeleteProject(ctx, "proj_1", "usr_admin", "retired", true, event(models.AuditProjectDelete, "project", "proj_1"))
	wantErr(t, err, store.ErrHasDatabase, "delete with a database")
	if err := s.DeleteDatabaseResource(ctx, "proj_1"); err != nil {
		t.Fatal(err)
	}

	tomb, err := s.SoftDeleteProject(ctx, "proj_1", "usr_admin", "retired", true, event(models.AuditProjectDelete, "project", "proj_1"))
	if err != nil {
		t.Fatal(err)
	}
	if tomb.DeletedAt == nil || tomb.DeletedSlug != "shop" || tomb.Slug != models.TombstoneSlug("shop", "proj_1") || tomb.DeletedBy != "usr_admin" || tomb.DeleteReason != "retired" {
		t.Fatalf("tombstone = %+v", tomb)
	}
	_, err = s.SoftDeleteProject(ctx, "proj_1", "usr_admin", "", true, event(models.AuditProjectDelete, "project", "proj_1"))
	wantErr(t, err, store.ErrNotFound, "delete twice")
	_, err = s.GetProjectBySlug(ctx, "shop")
	wantErr(t, err, store.ErrNotFound, "old slug")
	_, err = s.GetProjectBySlug(ctx, tomb.Slug)
	wantErr(t, err, store.ErrNotFound, "the tombstone's slug")
	late := &models.Deployment{ID: "late", ProjectID: "proj_1", CommitSHA: "abc", Status: models.StatusQueued, SourceDeploymentID: "waiting", CreatedAt: base}
	wantErr(t, s.CreateDeployment(ctx, late), store.ErrNotFound, "deploy a deleted project")
	_, err = s.QueueRollback(ctx, late, event(models.AuditDeployRollback, "project", "proj_1"))
	wantErr(t, err, store.ErrNotFound, "roll back a deleted project")
	if got, err := s.GetProjectByID(ctx, "proj_1"); err != nil || got.DeletedAt == nil {
		t.Fatalf("tombstone by ID = %+v, %v", got, err)
	}
	if list, _ := s.ListProjects(ctx); len(list) != 1 || list[0].ID != "proj_2" {
		t.Fatalf("listed projects = %+v", list)
	}
	// The name is held until cleanup ends: the repository is stored under it.
	wantErr(t, s.CreateProject(ctx, &models.Project{ID: "proj_3", Slug: "shop", Name: "shop"}), store.ErrNameInCleanup, "reuse a name during cleanup")
	if _, err := s.GetProjectByID(ctx, "proj_3"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the refused project was saved: %v", err)
	}
	if st := status(t, s, "waiting").Status; st != models.StatusFailed {
		t.Fatalf("queued deployment = %s, want FAILED", st)
	}
	if due, _ := s.ListDueJobs(ctx, base.Add(time.Hour)); len(due) != 0 {
		t.Fatalf("a deleted project's jobs are still due: %+v", due)
	}
	deleted, err := s.ListDeletedProjects(ctx)
	if err != nil || len(deleted) != 1 || deleted[0].ID != "proj_1" {
		t.Fatalf("deleted = %+v, %v", deleted, err)
	}
	events, _ := s.ListAuditEvents(ctx, 0, 10)
	if last := events[len(events)-1]; last.Action != models.AuditProjectDelete || last.Detail["slug"] != "shop" {
		t.Fatalf("audit = %+v", last)
	}

	if err := s.PurgeProjectData(ctx, "proj_2"); err == nil {
		t.Fatal("purged a live project")
	}
	if err := s.PurgeProjectData(ctx, "proj_1"); err != nil {
		t.Fatal(err)
	}
	// Logs are never deleted, so the builds and runs stay.
	if deps, _ := s.ListDeploymentsByProject(ctx, "proj_1"); len(deps) == 0 {
		t.Fatal("the purge deleted build logs")
	}
	if runs, err := s.ListJobRuns(ctx, "proj_1", "", 10); err != nil || len(runs) != 1 {
		t.Fatalf("job runs after the purge = %+v, %v", runs, err)
	}
	if runs, err := s.ListTaskRuns(ctx, "proj_1", []string{"waiting"}); err != nil || len(runs) != 1 {
		t.Fatalf("task runs after the purge = %+v, %v", runs, err)
	}
	if next, err := s.ClaimNextDeployment(ctx); err == nil && next != nil {
		t.Fatalf("a deleted project's build started: %+v", next)
	}
	if vars, _ := s.GetEnvVarsByProject(ctx, "proj_1"); len(vars) != 0 {
		t.Fatal("environment variables survived the purge")
	}
	if list, _ := s.ListPreviews(ctx, "proj_1"); len(list) != 0 {
		t.Fatal("previews survived the purge")
	}
	if list, _ := s.ListJobs(ctx, "proj_1"); len(list) != 0 {
		t.Fatal("jobs survived the purge")
	}
	if _, d, err := s.AppVisitCounts(ctx, "proj_1", base.AddDate(0, 0, -1), base.AddDate(0, 0, 2)); err != nil || d != 1 {
		t.Fatalf("app visits after the purge: %d, %v", d, err)
	}
	if list, err := s.ListLiveChecks(ctx); err != nil || len(list) != 0 {
		t.Fatalf("live checks survived the purge: %+v, %v", list, err)
	}
	if policy, err := s.GetAppAuthPolicy(ctx, "proj_1"); err == nil && (policy.Protected || len(policy.Grants) != 0) {
		t.Fatalf("app access survived the purge: %+v", policy)
	}
	mustCreateProject(t, s, "proj_3", "shop") // the name is free again
	if deleted, _ := s.ListDeletedProjects(ctx); len(deleted) != 0 {
		t.Fatalf("cleaned tombstone still pending: %+v", deleted)
	}
	if all, err := s.ListAllDeletedProjects(ctx); err != nil || len(all) != 1 || all[0].ID != "proj_1" || all[0].CleanedAt == nil {
		t.Fatalf("all deleted = %+v, %v", all, err)
	}
	if got, _ := s.GetProjectByID(ctx, "proj_1"); got.CleanedAt == nil || got.DeletedSlug != "shop" {
		t.Fatalf("cleaned tombstone = %+v", got)
	}
}

func testDeployChecks(t *testing.T, s store.Store) {
	mustCreateProject(t, s, "proj_1", "one")
	queue(t, s, "proj_1", base, "manual:stopped")
	claim(t, s)
	results := []models.CheckResult{{Check: models.CheckSecrets, Result: models.CheckBlocked, Message: "found",
		Findings: []models.CheckFinding{{File: "a.js", Line: 3, Rule: "aws"}}}}
	if err := s.FinishBuild(ctx, "stopped", models.BuildResult{Status: models.StatusChecksFailed, Error: "x", Checks: results}); err != nil {
		t.Fatal(err)
	}
	d := status(t, s, "stopped")
	if d.Status != models.StatusChecksFailed || d.CompletedAt == nil {
		t.Fatalf("after checks failed: %+v", d)
	}
	if len(d.Checks) != 1 || d.Checks[0].Findings[0] != results[0].Findings[0] || d.Checks[0].Result != models.CheckBlocked {
		t.Fatalf("checks = %+v", d.Checks)
	}

	over := &models.Deployment{ID: "override", ProjectID: "proj_1", CommitSHA: d.CommitSHA, Trigger: models.TriggerManual,
		Status: models.StatusQueued, ChecksOverride: "false positive"}
	if err := s.CreateDeployment(ctx, over); err != nil {
		t.Fatal(err)
	}
	if got := status(t, s, "override"); got.ChecksOverride != "false positive" {
		t.Fatalf("override = %+v", got)
	}

	if err := s.SetProjectPublic(ctx, "proj_1", true, "status page", &models.AuditEvent{ID: "aud_public", Action: models.AuditProjectPublicAllow}); err != nil {
		t.Fatal(err)
	}
	p, err := s.GetProjectByID(ctx, "proj_1")
	if err != nil || !p.PublicAllowed || p.PublicReason != "status page" {
		t.Fatalf("project = %+v, %v", p, err)
	}
	// A request waits until it's answered, or until sign-in is turned on.
	request := func(want string) {
		t.Helper()
		if p, err := s.GetProjectByID(ctx, "proj_1"); err != nil || p.PublicRequest != want {
			t.Fatalf("request = %q, %v; want %q", p.PublicRequest, err, want)
		}
	}
	for i, answer := range []func() error{
		func() error { return s.SetProjectPublic(ctx, "proj_1", false, "", nil) },
		func() error { return s.SetAppProtection(ctx, "proj_1", true, nil) },
	} {
		ev := &models.AuditEvent{ID: fmt.Sprintf("aud_request_%d", i), Action: models.AuditProjectPublicRequest}
		if err := s.SetPublicRequest(ctx, "proj_1", "a game", ev); err != nil {
			t.Fatal(err)
		}
		request("a game")
		if err := answer(); err != nil {
			t.Fatal(err)
		}
		request("")
	}
	wantErr(t, s.SetPublicRequest(ctx, "missing", "x", nil), store.ErrNotFound, "request for a missing project")
	wantErr(t, s.SetProjectPublic(ctx, "missing", true, "x", &models.AuditEvent{ID: "aud_missing"}), store.ErrNotFound, "missing project")
}
