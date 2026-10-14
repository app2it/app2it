package store

import (
	"context"
	"errors"
	"time"

	"github.com/appit-platform/appit/pkg/models"
)

var (
	ErrNotFound      = errors.New("record not found")
	ErrAlreadyExists = errors.New("record already exists")
)

// Store defines the persistent storage operations required by the appit control plane.
type Store interface {
	// Users
	CreateUser(ctx context.Context, u *models.User) error // ErrAlreadyExists on duplicate ID or email
	GetUserByID(ctx context.Context, id string) (*models.User, error)
	GetUserByEmail(ctx context.Context, email string) (*models.User, error)
	CountUsers(ctx context.Context) (int, error)

	// API tokens
	CreateAPIToken(ctx context.Context, t *models.APIToken) error // ErrNotFound if the user does not exist
	GetAPITokenByHash(ctx context.Context, hash string) (*models.APIToken, error)
	ListAPITokensByUser(ctx context.Context, userID string) ([]*models.APIToken, error) // oldest first
	TouchAPIToken(ctx context.Context, id string, usedAt time.Time) error
	DeleteAPIToken(ctx context.Context, userID, id string) error // ErrNotFound unless the token belongs to userID

	// Projects
	CreateProject(ctx context.Context, p *models.Project) error
	GetProjectByID(ctx context.Context, id string) (*models.Project, error)
	GetProjectBySlug(ctx context.Context, slug string) (*models.Project, error)
	ListProjects(ctx context.Context) ([]*models.Project, error)
	ListProjectsByOwner(ctx context.Context, ownerID string) ([]*models.Project, error) // oldest first
	UpdateProject(ctx context.Context, p *models.Project) error
	DeleteProject(ctx context.Context, id string) error

	// Deployments
	CreateDeployment(ctx context.Context, d *models.Deployment) error
	GetDeploymentByID(ctx context.Context, id string) (*models.Deployment, error)
	ListDeploymentsByProject(ctx context.Context, projectID string) ([]*models.Deployment, error)
	UpdateDeploymentStatus(ctx context.Context, id string, status models.DeploymentStatus, errMsg string) error
	UpdateDeploymentSuccess(ctx context.Context, id, functionARN, deployedURL string) error

	// ClaimNextDeployment atomically picks the next deployment to build and
	// marks it BUILDING with StartedAt set. Projects with a deployment
	// BUILDING or DEPLOYING are passed over. A project's QUEUED deployments are considered oldest
	// first; a push-triggered one with any newer QUEUED deployment behind it
	// is marked SKIPPED instead (manual deployments are never skipped).
	// Returns ErrNotFound when nothing is claimable.
	ClaimNextDeployment(ctx context.Context) (*models.Deployment, error)
	// FinishBuild records a build's outcome. It returns ErrNotFound unless
	// the deployment is still BUILDING.
	FinishBuild(ctx context.Context, id string, r models.BuildResult) error
	// FinishDeploy records a release's outcome. It returns ErrNotFound unless
	// the deployment is DEPLOYING.
	FinishDeploy(ctx context.Context, id string, o models.DeployOutcome) error
	// FailStaleBuilds marks BUILDING or DEPLOYING deployments started before
	// cutoff as FAILED with errMsg, recovering from a crashed worker. It
	// returns how many were failed.
	FailStaleBuilds(ctx context.Context, cutoff time.Time, errMsg string) (int, error)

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

// now matches the microsecond precision of Postgres TIMESTAMPTZ so values read
// back compare equal to the ones written, in every Store.
func now() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }

// timestamp defaults a zero time to now and normalizes others to UTC
// microseconds.
func timestamp(t time.Time) time.Time {
	if t.IsZero() {
		return now()
	}
	return t.UTC().Truncate(time.Microsecond)
}
