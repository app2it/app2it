package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

func TestMemStore_Projects(t *testing.T) {
	ctx := context.Background()
	s := store.NewMemStore()

	proj := &models.Project{
		ID:              "proj_123",
		Slug:            "my-web-app",
		Name:            "My Web App",
		GitRepoPath:     "/var/appit/repos/my-web-app.git",
		DefaultBranch:   "main",
		DatabaseEnabled: true,
	}

	// 1. Create Project
	if err := s.CreateProject(ctx, proj); err != nil {
		t.Fatalf("failed to create project: %v", err)
	}

	// 2. Reject Duplicate Slug
	if err := s.CreateProject(ctx, proj); err != store.ErrAlreadyExists {
		t.Fatalf("expected ErrAlreadyExists, got: %v", err)
	}

	// 3. Get By ID
	got, err := s.GetProjectByID(ctx, "proj_123")
	if err != nil {
		t.Fatalf("failed to get project by id: %v", err)
	}
	if got.Slug != "my-web-app" || !got.DatabaseEnabled {
		t.Fatalf("unexpected project data: %+v", got)
	}

	// 4. Get By Slug
	gotSlug, err := s.GetProjectBySlug(ctx, "my-web-app")
	if err != nil {
		t.Fatalf("failed to get project by slug: %v", err)
	}
	if gotSlug.ID != "proj_123" {
		t.Fatalf("unexpected id from slug: %s", gotSlug.ID)
	}

	// 5. List Projects
	list, err := s.ListProjects(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("expected 1 project in list, got %d (err: %v)", len(list), err)
	}

	// 6. Delete Project
	if err := s.DeleteProject(ctx, "proj_123"); err != nil {
		t.Fatalf("failed to delete project: %v", err)
	}
	if _, err := s.GetProjectByID(ctx, "proj_123"); err != store.ErrNotFound {
		t.Fatalf("expected ErrNotFound after deletion, got: %v", err)
	}
}

func TestMemStore_Deployments(t *testing.T) {
	ctx := context.Background()
	s := store.NewMemStore()

	dep := &models.Deployment{
		ID:        "dep_001",
		ProjectID: "proj_123",
		CommitSHA: "abc123def456",
		Branch:    "main",
		Status:    models.StatusQueued,
		CreatedAt: time.Now().UTC(),
	}

	if err := s.CreateDeployment(ctx, dep); err != nil {
		t.Fatalf("failed to create deployment: %v", err)
	}

	// Update status to Deploying
	if err := s.UpdateDeploymentStatus(ctx, "dep_001", models.StatusDeploying, ""); err != nil {
		t.Fatalf("failed to update deployment status: %v", err)
	}

	// Update success
	if err := s.UpdateDeploymentSuccess(ctx, "dep_001", "arn:aws:lambda:us-east-1:123:function:appit-proj_123", "https://my-web-app.appit.dev"); err != nil {
		t.Fatalf("failed to update deployment success: %v", err)
	}

	d, err := s.GetDeploymentByID(ctx, "dep_001")
	if err != nil {
		t.Fatalf("failed to get deployment: %v", err)
	}
	if d.Status != models.StatusReady || d.DeployedURL != "https://my-web-app.appit.dev" {
		t.Fatalf("unexpected deployment state: %+v", d)
	}
}

func TestMemStore_DatabaseResource(t *testing.T) {
	ctx := context.Background()
	s := store.NewMemStore()

	db := &models.DatabaseResource{
		ID:            "db_res_1",
		ProjectID:     "proj_123",
		Engine:        "AURORA_POSTGRESQL",
		Host:          "rds-proxy.appit.internal",
		Port:          5432,
		DBName:        "db_proj_123",
		DBUser:        "usr_proj_123",
		ConnectionURL: "postgres://usr:pwd@proxy:5432/db_proj_123",
	}

	if err := s.SaveDatabaseResource(ctx, db); err != nil {
		t.Fatalf("failed to save db resource: %v", err)
	}

	got, err := s.GetDatabaseResourceByProject(ctx, "proj_123")
	if err != nil {
		t.Fatalf("failed to get db resource: %v", err)
	}
	if got.DBName != "db_proj_123" {
		t.Fatalf("unexpected db name: %s", got.DBName)
	}
}
