package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/app2it/app2it/pkg/models"
)

// Postgres is the production Store, backed by the metadata database.
type Postgres struct {
	pool *pgxpool.Pool
}

// MaxConnections caps the pool. pgx's default is one connection per CPU, and
// at least 4, which on a large host could exceed the metadata role's limit
// (dbprov.DefaultMetadataConnections).
const MaxConnections = 10

// NewPostgres connects to databaseURL, verifies the connection, and applies
// pending migrations.
func NewPostgres(ctx context.Context, databaseURL string) (*Postgres, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	cfg.MaxConns = min(cfg.MaxConns, MaxConnections)
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("open database pool: %w", err)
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

// deleted_by and sso_subject are NULL until set; the model uses "".
const userColumns = `id, email, name, is_admin, created_at, disabled_at, deleted_at, COALESCE(deleted_by, ''), delete_reason, COALESCE(sso_subject, ''), is_service, erased_at`

func scanUser(row pgx.Row) (*models.User, error) {
	var u models.User
	if err := row.Scan(&u.ID, &u.Email, &u.Name, &u.IsAdmin, &u.CreatedAt, &u.DisabledAt, &u.DeletedAt, &u.DeletedBy, &u.DeleteReason, &u.SSOSubject, &u.IsService, &u.ErasedAt); err != nil {
		return nil, mapErr(err)
	}
	u.CreatedAt = u.CreatedAt.UTC()
	u.DisabledAt, u.DeletedAt = utcPtr(u.DisabledAt), utcPtr(u.DeletedAt)
	u.ErasedAt = utcPtr(u.ErasedAt)
	return &u, nil
}

// CreateUser also makes the user a member of the default organization,
// unless it is a service account.
func (s *Postgres) CreateUser(ctx context.Context, u *models.User) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO users (id, email, name, is_admin, created_at, is_service)
			VALUES ($1, $2, $3, $4, $5, $6)`, u.ID, u.Email, u.Name, u.IsAdmin, timestamp(u.CreatedAt), u.IsService); err != nil {
			return mapErr(err)
		}
		if u.IsService {
			return nil // service accounts join only their own organization
		}
		_, err := tx.Exec(ctx, `INSERT INTO org_members (org_id, user_id, role) VALUES ($1, $2, $3)`,
			models.DefaultOrgID, u.ID, models.OrgRoleMember)
		return mapErr(err)
	})
}

func (s *Postgres) GetUserByID(ctx context.Context, id string) (*models.User, error) {
	return scanUser(s.pool.QueryRow(ctx, `SELECT `+userColumns+` FROM users WHERE id = $1`, id))
}

func (s *Postgres) GetUserByEmail(ctx context.Context, email string) (*models.User, error) {
	return scanUser(s.pool.QueryRow(ctx, `SELECT `+userColumns+` FROM users WHERE email = $1`, email))
}

func (s *Postgres) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n)
	return n, err
}

// API tokens

const tokenColumns = `id, user_id, name, prefix, token_hash, created_at, last_used_at, expires_at, scope_projects, scope_role`

func scanToken(row pgx.Row) (*models.APIToken, error) {
	var t models.APIToken
	if err := row.Scan(&t.ID, &t.UserID, &t.Name, &t.Prefix, &t.TokenHash, &t.CreatedAt, &t.LastUsedAt, &t.ExpiresAt, &t.ScopeProjects, &t.ScopeRole); err != nil {
		return nil, mapErr(err)
	}
	t.CreatedAt = t.CreatedAt.UTC()
	t.ExpiresAt = utcPtr(t.ExpiresAt)
	if len(t.ScopeProjects) == 0 {
		t.ScopeProjects = nil
	}
	if t.LastUsedAt != nil {
		used := t.LastUsedAt.UTC()
		t.LastUsedAt = &used
	}
	return &t, nil
}

func (s *Postgres) CreateAPIToken(ctx context.Context, t *models.APIToken) error {
	return insertToken(ctx, s.pool, t)
}

// insertToken adds t unless its user is missing or deleted (ErrNotFound).
func insertToken(ctx context.Context, db interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, t *models.APIToken) error {
	tag, err := db.Exec(ctx, `INSERT INTO api_tokens (`+tokenColumns+`)
		SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9, $10
		WHERE EXISTS (SELECT 1 FROM users WHERE id = $2 AND deleted_at IS NULL)`,
		t.ID, t.UserID, t.Name, t.Prefix, t.TokenHash, timestamp(t.CreatedAt), t.LastUsedAt, truncPtr(t.ExpiresAt),
		nonNil(t.ScopeProjects), t.ScopeRole)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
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

func (s *Postgres) ListAPITokens(ctx context.Context) ([]*models.APIToken, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+tokenColumns+` FROM api_tokens ORDER BY created_at, id`)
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
const projectColumns = `id, COALESCE(owner_id, ''), org_id, slug, name, git_repo_path, default_branch, database_enabled, manual_deploy, created_at, updated_at, verify_first, github_repo, github_installation_id, root_dir, github_confirmed,
	deleted_at, deleted_by, delete_reason, deleted_slug, cleaned_at, public_allowed, public_reason, public_request, kind, maintenance, disabled`

func scanProject(row pgx.Row) (*models.Project, error) {
	var p models.Project
	err := row.Scan(&p.ID, &p.OwnerID, &p.OrgID, &p.Slug, &p.Name, &p.GitRepoPath, &p.DefaultBranch,
		&p.DatabaseEnabled, &p.ManualDeploy, &p.CreatedAt, &p.UpdatedAt, &p.VerifyFirst, &p.GitHubRepo, &p.GitHubInstallationID, &p.RootDir, &p.GitHubConfirmed,
		&p.DeletedAt, &p.DeletedBy, &p.DeleteReason, &p.DeletedSlug, &p.CleanedAt, &p.PublicAllowed, &p.PublicReason, &p.PublicRequest, &p.Kind, &p.Maintenance, &p.Disabled)
	if err != nil {
		return nil, mapErr(err)
	}
	p.CreatedAt, p.UpdatedAt = p.CreatedAt.UTC(), p.UpdatedAt.UTC()
	p.DeletedAt, p.CleanedAt = utcPtr(p.DeletedAt), utcPtr(p.CleanedAt)
	return &p, nil
}

func (s *Postgres) CreateProject(ctx context.Context, p *models.Project) error {
	created := timestamp(p.CreatedAt)
	orgID := p.OrgID
	if orgID == "" {
		orgID = models.DefaultOrgID
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		slug, err := lockOrg(ctx, tx, orgID)
		if err != nil {
			return err
		}
		if err := admitProject(ctx, tx, orgID, slug, p.OwnerID, "", p.Kind, true); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO projects (id, owner_id, slug, name, git_repo_path,
			default_branch, database_enabled, manual_deploy, created_at, updated_at, org_id, verify_first, github_repo, github_installation_id, root_dir, github_confirmed, kind)
			VALUES ($1, NULLIF($2, ''), $3, $4, $5, $6, $7, $8, $9, $9, $10, $11, $12, $13, $14, $15, COALESCE(NULLIF($16, ''), 'app'))`,
			p.ID, p.OwnerID, p.Slug, p.Name, p.GitRepoPath, p.DefaultBranch, p.DatabaseEnabled, p.ManualDeploy, created, orgID, p.VerifyFirst,
			p.GitHubRepo, p.GitHubInstallationID, p.RootDir, p.GitHubConfirmed, string(p.Kind)); err != nil {
			return mapErr(err)
		}
		// After the insert, which waits for a deletion of the same slug that is
		// still committing: before it, this wouldn't see that deletion.
		var held bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM projects
			WHERE deleted_slug = $1 AND deleted_at IS NOT NULL AND cleaned_at IS NULL)`, p.Slug).Scan(&held); err != nil {
			return err
		}
		if held {
			return ErrNameInCleanup
		}
		return nil
	})
}

func (s *Postgres) GetProjectByID(ctx context.Context, id string) (*models.Project, error) {
	return scanProject(s.pool.QueryRow(ctx, `SELECT `+projectColumns+` FROM projects WHERE id = $1`, id))
}

func (s *Postgres) GetProjectBySlug(ctx context.Context, slug string) (*models.Project, error) {
	return scanProject(s.pool.QueryRow(ctx, `SELECT `+projectColumns+` FROM projects WHERE slug = $1 AND deleted_at IS NULL`, slug))
}

func (s *Postgres) ListProjects(ctx context.Context) ([]*models.Project, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+projectColumns+` FROM projects WHERE deleted_at IS NULL ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanProject)
}

func (s *Postgres) ListProjectsByOwner(ctx context.Context, ownerID string) ([]*models.Project, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+projectColumns+` FROM projects
		WHERE owner_id = $1 AND deleted_at IS NULL ORDER BY created_at, id`, ownerID)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanProject)
}

func (s *Postgres) UpdateProject(ctx context.Context, p *models.Project) error {
	return s.execOne(ctx, `UPDATE projects SET slug = $2, name = $3, git_repo_path = $4,
		default_branch = $5, database_enabled = $6, manual_deploy = $7, updated_at = $8,
		owner_id = NULLIF($9, ''), verify_first = $10, github_repo = $11, github_installation_id = $12, root_dir = $13, github_confirmed = $14 WHERE id = $1`,
		p.ID, p.Slug, p.Name, p.GitRepoPath, p.DefaultBranch, p.DatabaseEnabled, p.ManualDeploy, now(), p.OwnerID, p.VerifyFirst,
		p.GitHubRepo, p.GitHubInstallationID, p.RootDir, p.GitHubConfirmed)
}

func (s *Postgres) DeleteProject(ctx context.Context, id string) error {
	return s.execOne(ctx, `DELETE FROM projects WHERE id = $1`, id)
}

func (s *Postgres) SoftDeleteProject(ctx context.Context, id, deletedBy, reason string, byAdmin bool, ev *models.AuditEvent) (*models.Project, error) {
	var out *models.Project
	err := s.audited(ctx, ev, func(tx pgx.Tx) error {
		p, err := scanProject(tx.QueryRow(ctx, `SELECT `+projectColumns+` FROM projects WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`, id))
		if err != nil {
			return err
		}
		if p.Disabled != nil && p.Disabled.ByAdmin && !byAdmin {
			return ErrDisabledByAdmin
		}
		var hasDB bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM database_resources WHERE project_id = $1)`, id).Scan(&hasDB); err != nil {
			return err
		}
		if hasDB {
			return ErrHasDatabase
		}
		t := now()
		tomb := models.TombstoneSlug(p.Slug, p.ID)
		if _, err := tx.Exec(ctx, `UPDATE projects SET slug = $2, deleted_slug = $3, deleted_at = $4, deleted_by = $5,
			delete_reason = $6, updated_at = $4, github_repo = '' WHERE id = $1`, id, tomb, p.Slug, t, deletedBy, reason); err != nil {
			return mapErr(err)
		}
		if _, err := tx.Exec(ctx, `UPDATE deployments SET status = $2, error_message = $3, completed_at = $4
			WHERE project_id = $1 AND status = 'QUEUED'`, id, models.StatusFailed, "project deleted", t); err != nil {
			return err
		}
		// Its jobs stop at once, not after teardown.
		if _, err := tx.Exec(ctx, `DELETE FROM jobs WHERE project_id = $1`, id); err != nil {
			return err
		}
		setDetail(ev, "slug", p.Slug)
		p.DeletedSlug, p.Slug, p.DeletedAt, p.DeletedBy, p.DeleteReason, p.GitHubRepo = p.Slug, tomb, &t, deletedBy, reason, ""
		out = p
		return nil
	})
	return out, err
}

func (s *Postgres) ListDeletedProjects(ctx context.Context) ([]*models.Project, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+projectColumns+` FROM projects
		WHERE deleted_at IS NOT NULL AND cleaned_at IS NULL ORDER BY deleted_at, id`)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanProject)
}

func (s *Postgres) ListAllDeletedProjects(ctx context.Context) ([]*models.Project, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+projectColumns+` FROM projects
		WHERE deleted_at IS NOT NULL ORDER BY deleted_at DESC, id`)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanProject)
}

// projectTables hold rows that belong to a project and go when it is purged.
// database_resources isn't here: a project with a database can't be deleted.
// Neither are logs, which app2it never deletes: deployments (build logs),
// job_runs, task_runs and app_visits.
var projectTables = []string{"env_vars", "previews", "preview_databases", "jobs", "project_grants",
	"app_protection", "app_grants", "app_auth_requests", "live_checks"}

func (s *Postgres) PurgeProjectData(ctx context.Context, id string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var deleted bool
		if err := tx.QueryRow(ctx, `SELECT deleted_at IS NOT NULL FROM projects WHERE id = $1 FOR UPDATE`, id).Scan(&deleted); err != nil {
			return mapErr(err)
		}
		if !deleted {
			return errors.New("refusing to purge a project that is not deleted")
		}
		for _, table := range projectTables {
			if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE project_id = $1`, id); err != nil {
				return fmt.Errorf("purge %s: %w", table, err)
			}
		}
		_, err := tx.Exec(ctx, `UPDATE projects SET cleaned_at = $2 WHERE id = $1`, id, now())
		return err
	})
}

// Deployments

const deploymentColumns = `id, project_id, commit_sha, branch, trigger, status, build_log,
	s3_artifact_key, artifact_version, function_arn, deployed_url, error_message, created_at, started_at, completed_at,
	entry, source_deployment_id, target, revision_id, cold_response_ms, warm_response_ms, jobs, checks, checks_override, runtime, triggered_by, tasks`

func scanDeployment(row pgx.Row) (*models.Deployment, error) {
	var d models.Deployment
	var jobs, checks, tasks []byte
	err := row.Scan(&d.ID, &d.ProjectID, &d.CommitSHA, &d.Branch, &d.Trigger, &d.Status, &d.BuildLog,
		&d.S3ArtifactKey, &d.ArtifactVersion, &d.FunctionARN, &d.DeployedURL, &d.ErrorMessage, &d.CreatedAt, &d.StartedAt, &d.CompletedAt,
		&d.Entry, &d.SourceDeploymentID, &d.Target, &d.RevisionID, &d.ColdResponseMS, &d.WarmResponseMS, &jobs, &checks, &d.ChecksOverride, &d.Runtime, &d.TriggeredBy, &tasks)
	if err != nil {
		return nil, mapErr(err)
	}
	if err := json.Unmarshal(jobs, &d.Jobs); err != nil {
		return nil, fmt.Errorf("decode jobs of %s: %w", d.ID, err)
	}
	if len(d.Jobs) == 0 {
		d.Jobs = nil
	}
	if err := json.Unmarshal(tasks, &d.DeclaredTasks); err != nil {
		return nil, fmt.Errorf("decode tasks of %s: %w", d.ID, err)
	}
	if len(d.DeclaredTasks) == 0 {
		d.DeclaredTasks = nil
	}
	if err := json.Unmarshal(checks, &d.Checks); err != nil {
		return nil, fmt.Errorf("decode checks of %s: %w", d.ID, err)
	}
	if len(d.Checks) == 0 {
		d.Checks = nil
	}
	d.CreatedAt = d.CreatedAt.UTC()
	d.StartedAt = utcPtr(d.StartedAt)
	d.CompletedAt = utcPtr(d.CompletedAt)
	return &d, nil
}

func (s *Postgres) CreateDeployment(ctx context.Context, d *models.Deployment) error {
	// A deployment that slips in while the project is being disabled is
	// stopped by the build worker.
	var disabled bool
	err := s.pool.QueryRow(ctx, `SELECT disabled IS NOT NULL FROM projects WHERE id = $1 AND deleted_at IS NULL`, d.ProjectID).Scan(&disabled)
	if err != nil {
		return mapErr(err)
	}
	if disabled {
		return ErrDisabled
	}
	return insertDeployment(ctx, s.pool, d)
}

func insertDeployment(ctx context.Context, db interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, d *models.Deployment) error {
	created := timestamp(d.CreatedAt)
	_, err := db.Exec(ctx, `INSERT INTO deployments (`+deploymentColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26, $27)`,
		d.ID, d.ProjectID, d.CommitSHA, d.Branch, d.Trigger, d.Status, d.BuildLog,
		d.S3ArtifactKey, d.ArtifactVersion, d.FunctionARN, d.DeployedURL, d.ErrorMessage, created, d.StartedAt, d.CompletedAt,
		d.Entry, d.SourceDeploymentID, d.Target, d.RevisionID, d.ColdResponseMS, d.WarmResponseMS, jobsJSON(d.Jobs), checksJSON(d.Checks), d.ChecksOverride, d.Runtime, d.TriggeredBy, tasksJSON(d.DeclaredTasks))
	return mapErr(err)
}

// QueueRollback queues d and pauses auto-deploy in one transaction, with ev.
func (s *Postgres) QueueRollback(ctx context.Context, d *models.Deployment, ev *models.AuditEvent) (bool, error) {
	paused := false
	err := s.audited(ctx, ev, func(tx pgx.Tx) error {
		var manual, disabled bool
		if err := tx.QueryRow(ctx, `SELECT manual_deploy, disabled IS NOT NULL FROM projects WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`, d.ProjectID).Scan(&manual, &disabled); err != nil {
			return mapErr(err)
		}
		if disabled {
			return ErrDisabled
		}
		if !manual {
			if _, err := tx.Exec(ctx, `UPDATE projects SET manual_deploy = true, updated_at = $2 WHERE id = $1`, d.ProjectID, now()); err != nil {
				return err
			}
			paused = true
		}
		setDetail(ev, "auto_deploy_paused", strconv.FormatBool(paused))
		return insertDeployment(ctx, tx, d)
	})
	return paused, err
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
	// Projects with a queued deployment in a lane that is not building.
	rows, err := s.pool.Query(ctx, `SELECT project_id FROM deployments d
		WHERE status = 'QUEUED' AND NOT EXISTS (
			SELECT 1 FROM deployments b WHERE b.project_id = d.project_id AND b.status IN ('BUILDING', 'DEPLOYING')
				AND `+laneSQL("b")+` = `+laneSQL("d")+`)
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
			continue // at capacity, or another worker holds or just claimed this project
		}
		return dep, err
	}
	return nil, ErrNotFound
}

// laneSQL is models.DeploymentLane for the deployments row alias a.
func laneSQL(a string) string {
	return `(CASE WHEN ` + a + `.target = 'preview' THEN 'preview:' || ` + a + `.branch ELSE 'production' END)`
}

// claimForProject applies the skip rule and claims one deployment for a
// project while holding its organization's and its own row locks, so
// concurrent workers never exceed a build limit or start two builds in one
// lane.
func (s *Postgres) claimForProject(ctx context.Context, projectID string) (*models.Deployment, error) {
	var claimed *models.Deployment
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var orgID string
		if err := tx.QueryRow(ctx, `SELECT org_id FROM projects WHERE id = $1`, projectID).Scan(&orgID); err != nil {
			return mapErr(err)
		}
		if _, err := lockOrg(ctx, tx, orgID); err != nil {
			return err
		}
		var locked string
		err := tx.QueryRow(ctx, `SELECT id FROM projects WHERE id = $1 FOR UPDATE SKIP LOCKED`, projectID).Scan(&locked)
		if err != nil {
			return mapErr(err)
		}

		defaults, err := quotaDefaults(ctx, tx)
		if err != nil {
			return err
		}
		q, err := orgQuota(ctx, tx, orgID)
		if err != nil {
			return err
		}
		var inProject, inOrg int
		if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE d.project_id = $1), count(*)
			FROM deployments d JOIN projects p ON p.id = d.project_id
			WHERE p.org_id = $2 AND d.status IN ('BUILDING', 'DEPLOYING')`, projectID, orgID).Scan(&inProject, &inOrg); err != nil {
			return err
		}
		if !models.AtMost(inProject, q.Effective(defaults, models.QuotaProjectBuilds)) ||
			!models.AtMost(inOrg, q.Effective(defaults, models.QuotaOrgBuilds)) {
			return ErrNotFound // waits for capacity
		}

		rows, err := tx.Query(ctx, `SELECT DISTINCT `+laneSQL("d")+` FROM deployments d
			WHERE d.project_id = $1 AND d.status IN ('BUILDING', 'DEPLOYING')`, projectID)
		if err != nil {
			return err
		}
		lanes, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		busy := make(map[string]bool, len(lanes))
		for _, l := range lanes {
			busy[l] = true
		}

		rows, err = tx.Query(ctx, `SELECT `+deploymentColumns+` FROM deployments
			WHERE project_id = $1 AND status = 'QUEUED' ORDER BY created_at, id`, projectID)
		if err != nil {
			return err
		}
		queued, err := collect(rows, scanDeployment)
		if err != nil {
			return err
		}

		t := now()
		for i, d := range queued {
			if newer := supersededBy(queued, i); newer != "" {
				if _, err := tx.Exec(ctx, `UPDATE deployments SET status = $2, error_message = $3,
					completed_at = $4 WHERE id = $1`, d.ID, models.StatusSkipped, "superseded by "+newer, t); err != nil {
					return err
				}
				continue
			}
			if busy[models.DeploymentLane(d)] {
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
		return ErrNotFound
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
		artifact_version = $5, error_message = $6, completed_at = $7, entry = $8, jobs = $9, checks = $10, runtime = $11, tasks = $12 WHERE id = $1 AND status = 'BUILDING'`,
		id, r.Status, r.Log, r.ArtifactKey, r.ArtifactVersion, r.Error, completed, r.Entry, jobsJSON(r.Jobs), checksJSON(r.Checks), r.Runtime, tasksJSON(r.Tasks))
}

// checksJSON encodes deploy check results for the deployments.checks column.
func checksJSON(checks []models.CheckResult) []byte {
	if len(checks) == 0 {
		return []byte("[]")
	}
	b, err := json.Marshal(checks)
	if err != nil {
		return []byte("[]")
	}
	return b
}

// SetProjectPublic records or revokes a project's sign-in exemption, with ev.
func (s *Postgres) SetProjectPublic(ctx context.Context, projectID string, allowed bool, reason string, ev *models.AuditEvent) error {
	return s.audited(ctx, ev, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE projects SET public_allowed = $2, public_reason = $3, public_request = '', updated_at = $4
			WHERE id = $1 AND deleted_at IS NULL`, projectID, allowed, reason, now())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// SetMaintenance puts a project in or out of maintenance, with ev.
func (s *Postgres) SetMaintenance(ctx context.Context, projectID string, o *models.Outage, ev *models.AuditEvent) error {
	return s.audited(ctx, ev, func(tx pgx.Tx) error {
		return execOneTx(ctx, tx, `UPDATE projects SET maintenance = $2, updated_at = $3 WHERE id = $1 AND deleted_at IS NULL`, projectID, outageJSON(o), now())
	})
}

// SetDisabled disables or enables a project, with ev. The row lock keeps the
// admin rule true when two changes meet.
func (s *Postgres) SetDisabled(ctx context.Context, projectID string, o *models.Outage, byAdmin bool, ev *models.AuditEvent) error {
	return s.audited(ctx, ev, func(tx pgx.Tx) error {
		var current *models.Outage
		if err := tx.QueryRow(ctx, `SELECT disabled FROM projects WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`, projectID).Scan(&current); err != nil {
			return mapErr(err)
		}
		if current != nil && current.ByAdmin && !byAdmin {
			return ErrDisabledByAdmin
		}
		return execOneTx(ctx, tx, `UPDATE projects SET disabled = $2, updated_at = $3 WHERE id = $1`, projectID, outageJSON(o), now())
	})
}

// outageJSON is the column's value: NULL when o is nil.
func outageJSON(o *models.Outage) any {
	if o == nil {
		return nil
	}
	return o
}

// SetPublicRequest records that the owner asks to make the app public, with ev.
func (s *Postgres) SetPublicRequest(ctx context.Context, projectID, reason string, ev *models.AuditEvent) error {
	return s.audited(ctx, ev, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE projects SET public_request = $2, updated_at = $3
			WHERE id = $1 AND deleted_at IS NULL`, projectID, reason, now())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func (s *Postgres) FinishDeploy(ctx context.Context, id string, o models.DeployOutcome) error {
	return s.execOne(ctx, `UPDATE deployments SET status = $2, function_arn = $3, deployed_url = $4,
		build_log = $5, error_message = $6, completed_at = $7, revision_id = $8, cold_response_ms = $9,
		warm_response_ms = $10 WHERE id = $1 AND status = 'DEPLOYING'`,
		id, o.Status, o.FunctionARN, o.URL, o.Log, o.Error, now(), o.RevisionID, o.ColdResponseMS, o.WarmResponseMS)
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
	if err := row.Scan(&ev.ID, &ev.ProjectID, &ev.Key, &ev.Value, &ev.IsSecret, &ev.Target); err != nil {
		return nil, mapErr(err)
	}
	return &ev, nil
}

func (s *Postgres) SetEnvVar(ctx context.Context, ev *models.EnvVar) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO env_vars (id, project_id, key, value, is_secret, target)
		VALUES ($1, $2, $3, $4, $5, COALESCE(NULLIF($6, ''), 'both'))
		ON CONFLICT (project_id, key) DO UPDATE SET id = EXCLUDED.id, value = EXCLUDED.value, is_secret = EXCLUDED.is_secret, target = EXCLUDED.target`,
		ev.ID, ev.ProjectID, ev.Key, ev.Value, ev.IsSecret, ev.Target)
	return mapErr(err)
}

func (s *Postgres) GetEnvVarsByProject(ctx context.Context, projectID string) ([]*models.EnvVar, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, project_id, key, value, is_secret, target FROM env_vars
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

const previewDatabaseColumns = `id, project_id, branch, engine, host, port, db_name, db_user, connection_url, created_at`

func scanPreviewDatabase(row pgx.Row) (*models.DatabaseResource, error) {
	var db models.DatabaseResource
	if err := row.Scan(&db.ID, &db.ProjectID, &db.Branch, &db.Engine, &db.Host, &db.Port, &db.DBName, &db.DBUser, &db.ConnectionURL, &db.CreatedAt); err != nil {
		return nil, mapErr(err)
	}
	db.CreatedAt = db.CreatedAt.UTC()
	return &db, nil
}

func (s *Postgres) SavePreviewDatabase(ctx context.Context, db *models.DatabaseResource) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO preview_databases (`+previewDatabaseColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (project_id, branch) DO UPDATE SET id = EXCLUDED.id, engine = EXCLUDED.engine, host = EXCLUDED.host,
			port = EXCLUDED.port, db_name = EXCLUDED.db_name, db_user = EXCLUDED.db_user,
			connection_url = EXCLUDED.connection_url, created_at = EXCLUDED.created_at`,
		db.ID, db.ProjectID, db.Branch, db.Engine, db.Host, db.Port, db.DBName, db.DBUser, db.ConnectionURL, timestamp(db.CreatedAt))
	return mapErr(err)
}

func (s *Postgres) GetPreviewDatabase(ctx context.Context, projectID, branch string) (*models.DatabaseResource, error) {
	return scanPreviewDatabase(s.pool.QueryRow(ctx, `SELECT `+previewDatabaseColumns+` FROM preview_databases
		WHERE project_id = $1 AND branch = $2`, projectID, branch))
}

func (s *Postgres) ListPreviewDatabases(ctx context.Context, projectID string) ([]*models.DatabaseResource, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, project_id, branch, engine, host, port, db_name, db_user, '', created_at
		FROM preview_databases WHERE project_id = $1 ORDER BY branch`, projectID)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanPreviewDatabase)
}

func (s *Postgres) DeletePreviewDatabase(ctx context.Context, projectID, branch string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM preview_databases WHERE project_id = $1 AND branch = $2`, projectID, branch)
	return err
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// truncPtr normalizes an optional time like timestamp, keeping nil.
func truncPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	v := t.UTC().Truncate(time.Microsecond)
	return &v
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

func (s *Postgres) ReconcileDeploymentURLs(ctx context.Context, projectID, url string) error {
	_, err := s.pool.Exec(ctx, `UPDATE deployments SET deployed_url=$2 WHERE project_id=$1 AND status=$3 AND function_arn<>''`, projectID, url, models.StatusReady)
	if err != nil {
		return fmt.Errorf("reconcile deployment URLs: %w", err)
	}
	return nil
}

// Previews

const previewColumns = `project_id, branch, label, endpoint, deployment_id, commit_sha, url, last_push_at, created_at, remove_requested, database`

func scanPreview(row pgx.Row) (*models.Preview, error) {
	var p models.Preview
	err := row.Scan(&p.ProjectID, &p.Branch, &p.Label, &p.Endpoint, &p.DeploymentID, &p.CommitSHA, &p.URL,
		&p.LastPushAt, &p.CreatedAt, &p.RemoveRequested, &p.Database)
	if err != nil {
		return nil, mapErr(err)
	}
	p.LastPushAt, p.CreatedAt = p.LastPushAt.UTC(), p.CreatedAt.UTC()
	return &p, nil
}

func (s *Postgres) TouchPreview(ctx context.Context, projectID, slug, branch string, at time.Time) (*models.Preview, error) {
	var out *models.Preview
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Serialize label allocation across the installation.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, previewLockID); err != nil {
			return err
		}
		existing, err := scanPreview(tx.QueryRow(ctx, `SELECT `+previewColumns+` FROM previews WHERE project_id = $1 AND branch = $2`, projectID, branch))
		switch {
		case err == nil:
			existing.LastPushAt, existing.RemoveRequested = timestamp(at), false
			out = existing
			return execOneTx(ctx, tx, `UPDATE previews SET last_push_at = $3, remove_requested = false
				WHERE project_id = $1 AND branch = $2`, projectID, branch, existing.LastPushAt)
		case !errors.Is(err, ErrNotFound):
			return err
		}
		label := models.PreviewLabel(slug, branch, false)
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM previews WHERE label = $1)
			OR EXISTS (SELECT 1 FROM projects WHERE slug = $1)`, label).Scan(&taken); err != nil {
			return err
		}
		if taken {
			label = models.PreviewLabel(slug, branch, true)
		}
		p := &models.Preview{ProjectID: projectID, Branch: branch, Label: label, Endpoint: models.PreviewEndpoint(branch),
			LastPushAt: timestamp(at), CreatedAt: timestamp(at)}
		if _, err := tx.Exec(ctx, `INSERT INTO previews (`+previewColumns+`) VALUES ($1, $2, $3, $4, '', '', '', $5, $6, false, '')`,
			p.ProjectID, p.Branch, p.Label, p.Endpoint, p.LastPushAt, p.CreatedAt); err != nil {
			return mapErr(err)
		}
		out = p
		return nil
	})
	return out, err
}

func (s *Postgres) GetPreview(ctx context.Context, projectID, branch string) (*models.Preview, error) {
	return scanPreview(s.pool.QueryRow(ctx, `SELECT `+previewColumns+` FROM previews WHERE project_id = $1 AND branch = $2`, projectID, branch))
}

func (s *Postgres) ListPreviews(ctx context.Context, projectID string) ([]*models.Preview, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+previewColumns+` FROM previews WHERE project_id = $1 ORDER BY branch`, projectID)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanPreview)
}

func (s *Postgres) SetPreviewDeployment(ctx context.Context, projectID, branch, deploymentID, commitSHA, url, database string) error {
	return s.execOne(ctx, `UPDATE previews SET deployment_id = $3, commit_sha = $4, url = $5, database = $6
		WHERE project_id = $1 AND branch = $2`, projectID, branch, deploymentID, commitSHA, url, database)
}

func (s *Postgres) RequestPreviewRemoval(ctx context.Context, projectID, branch string) error {
	return s.execOne(ctx, `UPDATE previews SET remove_requested = true WHERE project_id = $1 AND branch = $2`, projectID, branch)
}

func (s *Postgres) ListExpiredPreviews(ctx context.Context, idleBefore time.Time) ([]*models.Preview, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+previewColumns+` FROM previews
		WHERE remove_requested OR last_push_at < $1 ORDER BY project_id, branch`, idleBefore)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanPreview)
}

func (s *Postgres) DeletePreview(ctx context.Context, projectID, branch string, idleBefore time.Time) error {
	return s.execOne(ctx, `DELETE FROM previews WHERE project_id = $1 AND branch = $2
		AND (remove_requested OR last_push_at < $3)`, projectID, branch, idleBefore)
}

// Scheduled jobs

func tasksJSON(tasks []models.Task) []byte {
	if len(tasks) == 0 {
		return []byte("[]")
	}
	b, _ := json.Marshal(tasks)
	return b
}

func jobsJSON(jobs []models.Job) []byte {
	if len(jobs) == 0 {
		return []byte("[]")
	}
	b, _ := json.Marshal(jobs)
	return b
}

const jobColumns = `project_id, name, schedule, path, timeout_seconds, next_run`

func scanJob(row pgx.Row) (models.Job, error) {
	var j models.Job
	err := row.Scan(&j.ProjectID, &j.Name, &j.Schedule, &j.Path, &j.TimeoutSeconds, &j.NextRun)
	j.NextRun = j.NextRun.UTC()
	return j, mapErr(err)
}

func (s *Postgres) SetJobs(ctx context.Context, projectID string, jobs []models.Job) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		names := make([]string, 0, len(jobs))
		for _, j := range jobs {
			names = append(names, j.Name)
			if _, err := tx.Exec(ctx, `INSERT INTO jobs (`+jobColumns+`) VALUES ($1, $2, $3, $4, $5, $6)
				ON CONFLICT (project_id, name) DO UPDATE SET path = EXCLUDED.path, timeout_seconds = EXCLUDED.timeout_seconds,
				next_run = CASE WHEN jobs.schedule = EXCLUDED.schedule THEN jobs.next_run ELSE EXCLUDED.next_run END,
				schedule = EXCLUDED.schedule`, projectID, j.Name, j.Schedule, j.Path, j.TimeoutSeconds, timestamp(j.NextRun)); err != nil {
				return mapErr(err)
			}
		}
		_, err := tx.Exec(ctx, `DELETE FROM jobs WHERE project_id = $1 AND NOT (name = ANY($2))`, projectID, names)
		return err
	})
}

func (s *Postgres) ListJobs(ctx context.Context, projectID string) ([]models.Job, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+jobColumns+` FROM jobs WHERE project_id = $1 ORDER BY name`, projectID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (models.Job, error) { return scanJob(r) })
}

func (s *Postgres) ListDueJobs(ctx context.Context, now time.Time) ([]models.Job, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+jobColumns+` FROM jobs WHERE next_run <= $1 ORDER BY next_run, project_id, name`, now)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (models.Job, error) { return scanJob(r) })
}

func (s *Postgres) ClaimJob(ctx context.Context, projectID, name string, due, next time.Time) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE jobs SET next_run = $4 WHERE project_id = $1 AND name = $2 AND next_run = $3`,
		projectID, name, due, timestamp(next))
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (s *Postgres) CreateJobRun(ctx context.Context, r *models.JobRun) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO job_runs (id, project_id, job, trigger, started_at) VALUES ($1, $2, $3, $4, $5)`,
		r.ID, r.ProjectID, r.Job, r.Trigger, timestamp(r.StartedAt))
	return mapErr(err)
}

func (s *Postgres) FinishJobRun(ctx context.Context, id string, finished time.Time, status int, errMsg string) error {
	return s.execOne(ctx, `UPDATE job_runs SET finished_at = $2, http_status = $3, error = $4 WHERE id = $1 AND finished_at IS NULL`,
		id, timestamp(finished), status, errMsg)
}

func (s *Postgres) InterruptJobRuns(ctx context.Context, at time.Time, errMsg string) (int, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE job_runs SET finished_at = $1, error = $2 WHERE finished_at IS NULL AND started_at < $1`, timestamp(at), errMsg)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

func (s *Postgres) CreateTaskRun(ctx context.Context, r *models.TaskRun) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO task_runs (id, project_id, deployment_id, task, trigger, started_by, branch, started_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		r.ID, r.ProjectID, r.DeploymentID, r.Task, r.Trigger, r.StartedBy, r.Branch, timestamp(r.StartedAt))
	return mapErr(err)
}

func (s *Postgres) FinishTaskRun(ctx context.Context, id string, finished time.Time, status int, errMsg, output string, dropped int64) error {
	return s.execOne(ctx, `UPDATE task_runs SET finished_at = $2, http_status = $3, error = $4, output = $5, output_dropped = $6
		WHERE id = $1 AND finished_at IS NULL`, id, timestamp(finished), status, errMsg, output, dropped)
}

func (s *Postgres) SaveTaskOutput(ctx context.Context, id, output string, dropped int64) error {
	return s.execOne(ctx, `UPDATE task_runs SET output = $2, output_dropped = $3 WHERE id = $1 AND finished_at IS NULL`, id, output, dropped)
}

func (s *Postgres) InterruptTaskRuns(ctx context.Context, at time.Time, errMsg string) (int, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE task_runs SET finished_at = $1, error = $2 WHERE finished_at IS NULL AND started_at < $1`, timestamp(at), errMsg)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

const taskRunColumns = `id, project_id, deployment_id, task, trigger, started_by, branch, started_at, finished_at, http_status, error, output, output_dropped`

func scanTaskRun(row pgx.Row) (*models.TaskRun, error) {
	var r models.TaskRun
	if err := row.Scan(&r.ID, &r.ProjectID, &r.DeploymentID, &r.Task, &r.Trigger, &r.StartedBy, &r.Branch, &r.StartedAt, &r.FinishedAt,
		&r.HTTPStatus, &r.Error, &r.Output, &r.OutputDropped); err != nil {
		return nil, mapErr(err)
	}
	r.StartedAt, r.FinishedAt = r.StartedAt.UTC(), utcPtr(r.FinishedAt)
	return &r, nil
}

func (s *Postgres) ListTaskRuns(ctx context.Context, projectID string, deploymentIDs []string) ([]*models.TaskRun, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+taskRunColumns+` FROM task_runs
		WHERE project_id = $1 AND deployment_id = ANY($2) AND trigger = 'deploy' ORDER BY started_at, id`, projectID, deploymentIDs)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanTaskRun)
}

func (s *Postgres) ListManualTaskRuns(ctx context.Context, projectID, task string, limit int) ([]*models.TaskRun, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+taskRunColumns+` FROM task_runs
		WHERE project_id = $1 AND trigger = 'manual' AND ($2 = '' OR task = $2) ORDER BY started_at DESC, id DESC LIMIT $3`, projectID, task, limit)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanTaskRun)
}

func (s *Postgres) GetTaskRun(ctx context.Context, projectID, id string) (*models.TaskRun, error) {
	return scanTaskRun(s.pool.QueryRow(ctx, `SELECT `+taskRunColumns+` FROM task_runs WHERE project_id = $1 AND id = $2`, projectID, id))
}

func (s *Postgres) ListJobRuns(ctx context.Context, projectID, job string, limit int) ([]*models.JobRun, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, project_id, job, trigger, started_at, finished_at, http_status, error FROM job_runs
		WHERE project_id = $1 AND ($2 = '' OR job = $2) ORDER BY started_at DESC, id DESC LIMIT $3`, projectID, job, limit)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(row pgx.Row) (*models.JobRun, error) {
		var r models.JobRun
		if err := row.Scan(&r.ID, &r.ProjectID, &r.Job, &r.Trigger, &r.StartedAt, &r.FinishedAt, &r.HTTPStatus, &r.Error); err != nil {
			return nil, mapErr(err)
		}
		r.StartedAt, r.FinishedAt = r.StartedAt.UTC(), utcPtr(r.FinishedAt)
		return &r, nil
	})
}
