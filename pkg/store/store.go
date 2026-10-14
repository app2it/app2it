package store

import (
	"context"
	"errors"

	"github.com/appit-platform/appit/pkg/models"
)

var (
	ErrNotFound      = errors.New("record not found")
	ErrAlreadyExists = errors.New("record already exists")
)

// Store defines the persistent storage operations required by the appit control plane.
type Store interface {
	// Projects
	CreateProject(ctx context.Context, p *models.Project) error
	GetProjectByID(ctx context.Context, id string) (*models.Project, error)
	GetProjectBySlug(ctx context.Context, slug string) (*models.Project, error)
	ListProjects(ctx context.Context) ([]*models.Project, error)
	UpdateProject(ctx context.Context, p *models.Project) error
	DeleteProject(ctx context.Context, id string) error

	// Deployments
	CreateDeployment(ctx context.Context, d *models.Deployment) error
	GetDeploymentByID(ctx context.Context, id string) (*models.Deployment, error)
	ListDeploymentsByProject(ctx context.Context, projectID string) ([]*models.Deployment, error)
	UpdateDeploymentStatus(ctx context.Context, id string, status models.DeploymentStatus, errMsg string) error
	UpdateDeploymentSuccess(ctx context.Context, id, functionARN, deployedURL string) error

	// Environment Variables
	SetEnvVar(ctx context.Context, ev *models.EnvVar) error
	GetEnvVarsByProject(ctx context.Context, projectID string) ([]*models.EnvVar, error)
	DeleteEnvVar(ctx context.Context, projectID, key string) error

	// Database Resources
	SaveDatabaseResource(ctx context.Context, db *models.DatabaseResource) error
	GetDatabaseResourceByProject(ctx context.Context, projectID string) (*models.DatabaseResource, error)
	DeleteDatabaseResource(ctx context.Context, projectID string) error

	// Domain Mappings
	CreateDomainMapping(ctx context.Context, dm *models.DomainMapping) error
	GetDomainMappingByHostname(ctx context.Context, hostname string) (*models.DomainMapping, error)
	ListDomainMappingsByProject(ctx context.Context, projectID string) ([]*models.DomainMapping, error)
	DeleteDomainMapping(ctx context.Context, id string) error

	// Close cleanly terminates connections
	Close() error
}
