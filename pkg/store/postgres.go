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

// Users

func scanUser(row pgx.Row) (*models.User, error) {
	var u models.User
	if err := row.Scan(&u.ID, &u.Email, &u.Name, &u.IsAdmin, &u.CreatedAt); err != nil {
		return nil, mapErr(err)
	}
	u.CreatedAt = u.CreatedAt.UTC()
	return &u, nil
}

func (s *Postgres) CreateUser(ctx context.Context, u *models.User) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO users (id, email, name, is_admin, created_at)
		VALUES ($1, $2, $3, $4, $5)`, u.ID, u.Email, u.Name, u.IsAdmin, timestamp(u.CreatedAt))
	return mapErr(err)
}

func (s *Postgres) GetUserByID(ctx context.Context, id string) (*models.User, error) {
	return scanUser(s.pool.QueryRow(ctx, `SELECT id, email, name, is_admin, created_at FROM users WHERE id = $1`, id))
}

func (s *Postgres) GetUserByEmail(ctx context.Context, email string) (*models.User, error) {
	return scanUser(s.pool.QueryRow(ctx, `SELECT id, email, name, is_admin, created_at FROM users WHERE email = $1`, email))
}

func (s *Postgres) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n)
	return n, err
}

// API tokens

const tokenColumns = `id, user_id, name, prefix, token_hash, created_at, last_used_at`

func scanToken(row pgx.Row) (*models.APIToken, error) {
	var t models.APIToken
	if err := row.Scan(&t.ID, &t.UserID, &t.Name, &t.Prefix, &t.TokenHash, &t.CreatedAt, &t.LastUsedAt); err != nil {
		return nil, mapErr(err)
	}
	t.CreatedAt = t.CreatedAt.UTC()
	if t.LastUsedAt != nil {
		used := t.LastUsedAt.UTC()
		t.LastUsedAt = &used
	}
	return &t, nil
}

func (s *Postgres) CreateAPIToken(ctx context.Context, t *models.APIToken) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO api_tokens (`+tokenColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		t.ID, t.UserID, t.Name, t.Prefix, t.TokenHash, timestamp(t.CreatedAt), t.LastUsedAt)
	return mapErr(err)
}

func (s *Postgres) GetAPITokenByHash(ctx context.Context, hash string) (*models.APIToken, error) {
	return scanToken(s.pool.QueryRow(ctx, `SELECT `+tokenColumns+` FROM api_tokens WHERE token_hash = $1`, hash))
}

func (s *Postgres) ListAPITokensByUser(ctx context.Context, userID string) ([]*models.APIToken, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+tokenColumns+` FROM api_tokens
		WHERE user_id = $1 ORDER BY created_at, id`, userID)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanToken)
}

func (s *Postgres) TouchAPIToken(ctx context.Context, id string, usedAt time.Time) error {
	return s.execOne(ctx, `UPDATE api_tokens SET last_used_at = $2 WHERE id = $1`, id, timestamp(usedAt))
}

func (s *Postgres) DeleteAPIToken(ctx context.Context, userID, id string) error {
	return s.execOne(ctx, `DELETE FROM api_tokens WHERE id = $1 AND user_id = $2`, id, userID)
}

// Projects

// owner_id is NULL for projects without an owner; the model uses "".
const projectColumns = `id, COALESCE(owner_id, ''), slug, name, git_repo_path, default_branch, database_enabled, manual_deploy, created_at, updated_at`

func scanProject(row pgx.Row) (*models.Project, error) {
	var p models.Project
	err := row.Scan(&p.ID, &p.OwnerID, &p.Slug, &p.Name, &p.GitRepoPath, &p.DefaultBranch,
		&p.DatabaseEnabled, &p.ManualDeploy, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return nil, mapErr(err)
	}
	p.CreatedAt, p.UpdatedAt = p.CreatedAt.UTC(), p.UpdatedAt.UTC()
	return &p, nil
}

func (s *Postgres) CreateProject(ctx context.Context, p *models.Project) error {
	created := timestamp(p.CreatedAt)
	_, err := s.pool.Exec(ctx, `INSERT INTO projects (id, owner_id, slug, name, git_repo_path,
		default_branch, database_enabled, manual_deploy, created_at, updated_at)
		VALUES ($1, NULLIF($2, ''), $3, $4, $5, $6, $7, $8, $9, $9)`,
		p.ID, p.OwnerID, p.Slug, p.Name, p.GitRepoPath, p.DefaultBranch, p.DatabaseEnabled, p.ManualDeploy, created)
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

func (s *Postgres) ListProjectsByOwner(ctx context.Context, ownerID string) ([]*models.Project, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+projectColumns+` FROM projects
		WHERE owner_id = $1 ORDER BY created_at, id`, ownerID)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanProject)
}

func (s *Postgres) UpdateProject(ctx context.Context, p *models.Project) error {
	return s.execOne(ctx, `UPDATE projects SET slug = $2, name = $3, git_repo_path = $4,
		default_branch = $5, database_enabled = $6, manual_deploy = $7, updated_at = $8,
		owner_id = NULLIF($9, '') WHERE id = $1`,
		p.ID, p.Slug, p.Name, p.GitRepoPath, p.DefaultBranch, p.DatabaseEnabled, p.ManualDeploy, now(), p.OwnerID)
}

func (s *Postgres) DeleteProject(ctx context.Context, id string) error {
	return s.execOne(ctx, `DELETE FROM projects WHERE id = $1`, id)
}

// Deployments

const deploymentColumns = `id, project_id, commit_sha, branch, trigger, status, build_log,
	s3_artifact_key, artifact_version, function_arn, deployed_url, error_message, created_at, started_at, completed_at`

func scanDeployment(row pgx.Row) (*models.Deployment, error) {
	var d models.Deployment
	err := row.Scan(&d.ID, &d.ProjectID, &d.CommitSHA, &d.Branch, &d.Trigger, &d.Status, &d.BuildLog,
		&d.S3ArtifactKey, &d.ArtifactVersion, &d.FunctionARN, &d.DeployedURL, &d.ErrorMessage, &d.CreatedAt, &d.StartedAt, &d.CompletedAt)
	if err != nil {
		return nil, mapErr(err)
	}
	d.CreatedAt = d.CreatedAt.UTC()
	d.StartedAt = utcPtr(d.StartedAt)
	d.CompletedAt = utcPtr(d.CompletedAt)
	return &d, nil
}

func (s *Postgres) CreateDeployment(ctx context.Context, d *models.Deployment) error {
	created := timestamp(d.CreatedAt)
	_, err := s.pool.Exec(ctx, `INSERT INTO deployments (`+deploymentColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`,
		d.ID, d.ProjectID, d.CommitSHA, d.Branch, d.Trigger, d.Status, d.BuildLog,
		d.S3ArtifactKey, d.ArtifactVersion, d.FunctionARN, d.DeployedURL, d.ErrorMessage, created, d.StartedAt, d.CompletedAt)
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

// claimCandidates bounds how many projects one claim attempt considers when
// others are locked by concurrent workers.
const claimCandidates = 16

func (s *Postgres) ClaimNextDeployment(ctx context.Context) (*models.Deployment, error) {
	rows, err := s.pool.Query(ctx, `SELECT project_id FROM deployments d
		WHERE status = 'QUEUED' AND NOT EXISTS (
			SELECT 1 FROM deployments b WHERE b.project_id = d.project_id AND b.status IN ('BUILDING', 'DEPLOYING'))
		GROUP BY project_id ORDER BY min(created_at), min(id) LIMIT $1`, claimCandidates)
	if err != nil {
		return nil, err
	}
	projects, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}

	for _, pid := range projects {
		dep, err := s.claimForProject(ctx, pid)
		if errors.Is(err, ErrNotFound) {
			continue // another worker holds or just claimed this project
		}
		return dep, err
	}
	return nil, ErrNotFound
}

// claimForProject applies the skip rule and claims one deployment for a
// project while holding its row lock, so concurrent workers can never start
// two builds for the same project.
func (s *Postgres) claimForProject(ctx context.Context, projectID string) (*models.Deployment, error) {
	var claimed *models.Deployment
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var locked string
		err := tx.QueryRow(ctx, `SELECT id FROM projects WHERE id = $1 FOR UPDATE SKIP LOCKED`, projectID).Scan(&locked)
		if err != nil {
			return mapErr(err)
		}
		var busy bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM deployments
			WHERE project_id = $1 AND status IN ('BUILDING', 'DEPLOYING'))`, projectID).Scan(&busy); err != nil {
			return err
		}
		if busy {
			return ErrNotFound
		}

		rows, err := tx.Query(ctx, `SELECT `+deploymentColumns+` FROM deployments
			WHERE project_id = $1 AND status = 'QUEUED' ORDER BY created_at, id`, projectID)
		if err != nil {
			return err
		}
		queued, err := collect(rows, scanDeployment)
		if err != nil {
			return err
		}
		if len(queued) == 0 {
			return ErrNotFound
		}

		t := now()
		newest := queued[len(queued)-1].ID
		for i, d := range queued {
			if d.Trigger == models.TriggerPush && i < len(queued)-1 {
				if _, err := tx.Exec(ctx, `UPDATE deployments SET status = $2, error_message = $3,
					completed_at = $4 WHERE id = $1`, d.ID, models.StatusSkipped, "superseded by "+newest, t); err != nil {
					return err
				}
				continue
			}
			if _, err := tx.Exec(ctx, `UPDATE deployments SET status = $2, started_at = $3 WHERE id = $1`,
				d.ID, models.StatusBuilding, t); err != nil {
				return err
			}
			d.Status, d.StartedAt = models.StatusBuilding, &t
			claimed = d
			return nil
		}
		return errors.New("unreachable: the newest queued deployment is never skipped")
	})
	return claimed, err
}

func (s *Postgres) FinishBuild(ctx context.Context, id string, r models.BuildResult) error {
	var completed *time.Time
	if r.Status.Terminal() {
		t := now()
		completed = &t
	}
	return s.execOne(ctx, `UPDATE deployments SET status = $2, build_log = $3, s3_artifact_key = $4,
		artifact_version = $5, error_message = $6, completed_at = $7 WHERE id = $1 AND status = 'BUILDING'`,
		id, r.Status, r.Log, r.ArtifactKey, r.ArtifactVersion, r.Error, completed)
}

func (s *Postgres) FinishDeploy(ctx context.Context, id string, o models.DeployOutcome) error {
	return s.execOne(ctx, `UPDATE deployments SET status = $2, function_arn = $3, deployed_url = $4,
		build_log = $5, error_message = $6, completed_at = $7 WHERE id = $1 AND status = 'DEPLOYING'`,
		id, o.Status, o.FunctionARN, o.URL, o.Log, o.Error, now())
}

func (s *Postgres) FailStaleBuilds(ctx context.Context, cutoff time.Time, errMsg string) (int, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE deployments SET status = $1, error_message = $2, completed_at = $3
		WHERE status IN ('BUILDING', 'DEPLOYING') AND started_at < $4`, models.StatusFailed, errMsg, now(), cutoff)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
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
	created := timestamp(db.CreatedAt)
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

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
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
