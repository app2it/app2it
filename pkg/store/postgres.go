package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/appit-platform/appit/pkg/models"
)

// Postgres is the production Store, backed by the appit_control_plane database.
type Postgres struct {
	pool *pgxpool.Pool
}

// NewPostgres connects to databaseURL, verifies the connection, and applies
// pending migrations.
func NewPostgres(ctx context.Context, databaseURL string) (*Postgres, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("connect to postgres: %w", err)
	}
	if err := Migrate(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	return &Postgres{pool: pool}, nil
}

// Migrate applies any pending migrations. NewPostgres already calls it.
func (s *Postgres) Migrate(ctx context.Context) error {
	return Migrate(ctx, s.pool)
}

// Close releases all pooled connections.
func (s *Postgres) Close() error {
	s.pool.Close()
	return nil
}

// mapErr translates driver errors into the Store's sentinel errors.
func mapErr(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505": // unique_violation
			return ErrAlreadyExists
		case "23503": // foreign_key_violation: the parent project does not exist
			return ErrNotFound
		}
	}
	return err
}

// execOne runs a statement that must affect exactly one row.
func (s *Postgres) execOne(ctx context.Context, sql string, args ...any) error {
	tag, err := s.pool.Exec(ctx, sql, args...)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// now matches the microsecond precision of TIMESTAMPTZ so values read back
// compare equal to the ones written.
func now() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }

// Projects

const projectColumns = `id, slug, name, git_repo_path, default_branch, database_enabled, manual_deploy, created_at, updated_at`

func scanProject(row pgx.Row) (*models.Project, error) {
	var p models.Project
	err := row.Scan(&p.ID, &p.Slug, &p.Name, &p.GitRepoPath, &p.DefaultBranch,
		&p.DatabaseEnabled, &p.ManualDeploy, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return nil, mapErr(err)
	}
	p.CreatedAt, p.UpdatedAt = p.CreatedAt.UTC(), p.UpdatedAt.UTC()
	return &p, nil
}

func (s *Postgres) CreateProject(ctx context.Context, p *models.Project) error {
	created := p.CreatedAt.UTC().Truncate(time.Microsecond)
	if p.CreatedAt.IsZero() {
		created = now()
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO projects (`+projectColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $8)`,
		p.ID, p.Slug, p.Name, p.GitRepoPath, p.DefaultBranch, p.DatabaseEnabled, p.ManualDeploy, created)
	return mapErr(err)
}

func (s *Postgres) GetProjectByID(ctx context.Context, id string) (*models.Project, error) {
	return scanProject(s.pool.QueryRow(ctx, `SELECT `+projectColumns+` FROM projects WHERE id = $1`, id))
}

func (s *Postgres) GetProjectBySlug(ctx context.Context, slug string) (*models.Project, error) {
	return scanProject(s.pool.QueryRow(ctx, `SELECT `+projectColumns+` FROM projects WHERE slug = $1`, slug))
}

func (s *Postgres) ListProjects(ctx context.Context) ([]*models.Project, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+projectColumns+` FROM projects ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanProject)
}

func (s *Postgres) UpdateProject(ctx context.Context, p *models.Project) error {
	return s.execOne(ctx, `UPDATE projects SET slug = $2, name = $3, git_repo_path = $4,
		default_branch = $5, database_enabled = $6, manual_deploy = $7, updated_at = $8
		WHERE id = $1`,
		p.ID, p.Slug, p.Name, p.GitRepoPath, p.DefaultBranch, p.DatabaseEnabled, p.ManualDeploy, now())
}

func (s *Postgres) DeleteProject(ctx context.Context, id string) error {
	return s.execOne(ctx, `DELETE FROM projects WHERE id = $1`, id)
}

// Deployments

const deploymentColumns = `id, project_id, commit_sha, branch, trigger, status, build_log,
	s3_artifact_key, function_arn, deployed_url, error_message, created_at, completed_at`

func scanDeployment(row pgx.Row) (*models.Deployment, error) {
	var d models.Deployment
	err := row.Scan(&d.ID, &d.ProjectID, &d.CommitSHA, &d.Branch, &d.Trigger, &d.Status, &d.BuildLog,
		&d.S3ArtifactKey, &d.FunctionARN, &d.DeployedURL, &d.ErrorMessage, &d.CreatedAt, &d.CompletedAt)
	if err != nil {
		return nil, mapErr(err)
	}
	d.CreatedAt = d.CreatedAt.UTC()
	if d.CompletedAt != nil {
		t := d.CompletedAt.UTC()
		d.CompletedAt = &t
	}
	return &d, nil
}

func (s *Postgres) CreateDeployment(ctx context.Context, d *models.Deployment) error {
	created := d.CreatedAt.UTC().Truncate(time.Microsecond)
	if d.CreatedAt.IsZero() {
		created = now()
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO deployments (`+deploymentColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
		d.ID, d.ProjectID, d.CommitSHA, d.Branch, d.Trigger, d.Status, d.BuildLog,
		d.S3ArtifactKey, d.FunctionARN, d.DeployedURL, d.ErrorMessage, created, d.CompletedAt)
	return mapErr(err)
}

func (s *Postgres) GetDeploymentByID(ctx context.Context, id string) (*models.Deployment, error) {
	return scanDeployment(s.pool.QueryRow(ctx, `SELECT `+deploymentColumns+` FROM deployments WHERE id = $1`, id))
}

func (s *Postgres) ListDeploymentsByProject(ctx context.Context, projectID string) ([]*models.Deployment, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+deploymentColumns+` FROM deployments
		WHERE project_id = $1 ORDER BY created_at DESC, id DESC`, projectID)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanDeployment)
}

func (s *Postgres) UpdateDeploymentStatus(ctx context.Context, id string, status models.DeploymentStatus, errMsg string) error {
	var completed *time.Time
	if status.Terminal() {
		t := now()
		completed = &t
	}
	return s.execOne(ctx, `UPDATE deployments SET status = $2, error_message = $3,
		completed_at = COALESCE($4::timestamptz, completed_at) WHERE id = $1`, id, status, errMsg, completed)
}

func (s *Postgres) UpdateDeploymentSuccess(ctx context.Context, id, functionARN, deployedURL string) error {
	return s.execOne(ctx, `UPDATE deployments SET status = $2, function_arn = $3, deployed_url = $4,
		completed_at = $5 WHERE id = $1`, id, models.StatusReady, functionARN, deployedURL, now())
}

// Environment variables

func scanEnvVar(row pgx.Row) (*models.EnvVar, error) {
	var ev models.EnvVar
	if err := row.Scan(&ev.ID, &ev.ProjectID, &ev.Key, &ev.Value, &ev.IsSecret); err != nil {
		return nil, mapErr(err)
	}
	return &ev, nil
}

func (s *Postgres) SetEnvVar(ctx context.Context, ev *models.EnvVar) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO env_vars (id, project_id, key, value, is_secret)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (project_id, key) DO UPDATE SET id = EXCLUDED.id, value = EXCLUDED.value, is_secret = EXCLUDED.is_secret`,
		ev.ID, ev.ProjectID, ev.Key, ev.Value, ev.IsSecret)
	return mapErr(err)
}

func (s *Postgres) GetEnvVarsByProject(ctx context.Context, projectID string) ([]*models.EnvVar, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, project_id, key, value, is_secret FROM env_vars
		WHERE project_id = $1 ORDER BY key`, projectID)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanEnvVar)
}

func (s *Postgres) DeleteEnvVar(ctx context.Context, projectID, key string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM env_vars WHERE project_id = $1 AND key = $2`, projectID, key)
	return err
}

// Database resources

func (s *Postgres) SaveDatabaseResource(ctx context.Context, db *models.DatabaseResource) error {
	created := db.CreatedAt.UTC().Truncate(time.Microsecond)
	if db.CreatedAt.IsZero() {
		created = now()
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO database_resources
		(project_id, id, engine, host, port, db_name, db_user, connection_url, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (project_id) DO UPDATE SET id = EXCLUDED.id, engine = EXCLUDED.engine,
			host = EXCLUDED.host, port = EXCLUDED.port, db_name = EXCLUDED.db_name,
			db_user = EXCLUDED.db_user, connection_url = EXCLUDED.connection_url,
			created_at = EXCLUDED.created_at`,
		db.ProjectID, db.ID, db.Engine, db.Host, db.Port, db.DBName, db.DBUser, db.ConnectionURL, created)
	return mapErr(err)
}

func (s *Postgres) GetDatabaseResourceByProject(ctx context.Context, projectID string) (*models.DatabaseResource, error) {
	var db models.DatabaseResource
	err := s.pool.QueryRow(ctx, `SELECT id, project_id, engine, host, port, db_name, db_user, connection_url, created_at
		FROM database_resources WHERE project_id = $1`, projectID).
		Scan(&db.ID, &db.ProjectID, &db.Engine, &db.Host, &db.Port, &db.DBName, &db.DBUser, &db.ConnectionURL, &db.CreatedAt)
	if err != nil {
		return nil, mapErr(err)
	}
	db.CreatedAt = db.CreatedAt.UTC()
	return &db, nil
}

func (s *Postgres) DeleteDatabaseResource(ctx context.Context, projectID string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM database_resources WHERE project_id = $1`, projectID)
	return err
}

// Domain mappings

func scanDomain(row pgx.Row) (*models.DomainMapping, error) {
	var dm models.DomainMapping
	if err := row.Scan(&dm.ID, &dm.ProjectID, &dm.Hostname, &dm.Status, &dm.ACMCertificateARN); err != nil {
		return nil, mapErr(err)
	}
	return &dm, nil
}

func (s *Postgres) CreateDomainMapping(ctx context.Context, dm *models.DomainMapping) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO domain_mappings (id, project_id, hostname, status, acm_certificate_arn)
		VALUES ($1, $2, $3, $4, $5)`, dm.ID, dm.ProjectID, dm.Hostname, dm.Status, dm.ACMCertificateARN)
	return mapErr(err)
}

func (s *Postgres) GetDomainMappingByHostname(ctx context.Context, hostname string) (*models.DomainMapping, error) {
	return scanDomain(s.pool.QueryRow(ctx, `SELECT id, project_id, hostname, status, acm_certificate_arn
		FROM domain_mappings WHERE hostname = $1`, hostname))
}

func (s *Postgres) ListDomainMappingsByProject(ctx context.Context, projectID string) ([]*models.DomainMapping, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, project_id, hostname, status, acm_certificate_arn
		FROM domain_mappings WHERE project_id = $1 ORDER BY hostname`, projectID)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanDomain)
}

func (s *Postgres) DeleteDomainMapping(ctx context.Context, id string) error {
	return s.execOne(ctx, `DELETE FROM domain_mappings WHERE id = $1`, id)
}

// collect scans every row with scan and closes rows.
func collect[T any](rows pgx.Rows, scan func(pgx.Row) (*T, error)) ([]*T, error) {
	defer rows.Close()
	var list []*T
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, v)
	}
	return list, rows.Err()
}
