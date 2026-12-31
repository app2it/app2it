package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/app2it/app2it/pkg/models"
)

// querier is satisfied by both the pool and a transaction.
type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func (s *Postgres) GetQuotaDefaults(ctx context.Context) (models.QuotaValues, error) {
	return quotaDefaults(ctx, s.pool)
}

func quotaDefaults(ctx context.Context, q querier) (models.QuotaValues, error) {
	var v models.QuotaValues
	err := q.QueryRow(ctx, `SELECT org_projects, user_projects, user_pages, org_builds, project_builds FROM quota_defaults`).
		Scan(&v.OrgProjects, &v.UserProjects, &v.UserPages, &v.OrgBuilds, &v.ProjectBuilds)
	if errors.Is(err, pgx.ErrNoRows) {
		return models.DefaultQuotas, nil
	}
	return v, err
}

func (s *Postgres) SetQuotaDefaults(ctx context.Context, v models.QuotaValues, ev *models.AuditEvent) error {
	if err := v.Check(); err != nil {
		return err
	}
	return s.audited(ctx, ev, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO quota_defaults (singleton, org_projects, user_projects, org_builds, project_builds, updated_at, user_pages)
			VALUES (true, $1, $2, $3, $4, $5, $6)
			ON CONFLICT (singleton) DO UPDATE SET org_projects = $1, user_projects = $2, org_builds = $3,
				project_builds = $4, updated_at = $5, user_pages = $6`,
			v.OrgProjects, v.UserProjects, v.OrgBuilds, v.ProjectBuilds, now(), v.UserPages)
		return err
	})
}

const orgQuotaColumns = `org_id, ceiling_org_projects, ceiling_user_projects, ceiling_org_builds, ceiling_project_builds,
	limit_org_projects, limit_user_projects, limit_org_builds, limit_project_builds, updated_at, ceiling_user_pages, limit_user_pages`

func (s *Postgres) GetOrgQuota(ctx context.Context, orgID string) (*models.OrgQuota, error) {
	var exists bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM organizations WHERE id = $1)`, orgID).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}
	return orgQuota(ctx, s.pool, orgID)
}

// orgQuota returns the organization's settings, empty when it has none.
func orgQuota(ctx context.Context, q querier, orgID string) (*models.OrgQuota, error) {
	o := &models.OrgQuota{OrgID: orgID}
	c, l := &o.Ceilings, &o.Limits
	err := q.QueryRow(ctx, `SELECT `+orgQuotaColumns+` FROM org_quotas WHERE org_id = $1`, orgID).Scan(&o.OrgID,
		&c.OrgProjects, &c.UserProjects, &c.OrgBuilds, &c.ProjectBuilds,
		&l.OrgProjects, &l.UserProjects, &l.OrgBuilds, &l.ProjectBuilds, &o.UpdatedAt, &c.UserPages, &l.UserPages)
	if errors.Is(err, pgx.ErrNoRows) {
		return &models.OrgQuota{OrgID: orgID}, nil
	}
	return o, err
}

func (s *Postgres) SetOrgQuota(ctx context.Context, q *models.OrgQuota, ev *models.AuditEvent) error {
	if err := q.Ceilings.Check(); err != nil {
		return err
	}
	if err := q.Limits.Check(); err != nil {
		return err
	}
	c, l := q.Ceilings, q.Limits
	return s.audited(ctx, ev, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO org_quotas (`+orgQuotaColumns+`)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
			ON CONFLICT (org_id) DO UPDATE SET ceiling_org_projects = $2, ceiling_user_projects = $3,
				ceiling_org_builds = $4, ceiling_project_builds = $5, limit_org_projects = $6,
				limit_user_projects = $7, limit_org_builds = $8, limit_project_builds = $9, updated_at = $10,
				ceiling_user_pages = $11, limit_user_pages = $12`,
			q.OrgID, c.OrgProjects, c.UserProjects, c.OrgBuilds, c.ProjectBuilds,
			l.OrgProjects, l.UserProjects, l.OrgBuilds, l.ProjectBuilds, now(), c.UserPages, l.UserPages)
		return mapErr(err)
	})
}

func (s *Postgres) ListMemberQuotas(ctx context.Context, orgID string) ([]*models.MemberQuota, error) {
	if _, err := s.GetOrgQuota(ctx, orgID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT m.org_id, m.user_id, u.email, m.projects FROM quota_members m
		JOIN users u ON u.id = m.user_id WHERE m.org_id = $1 ORDER BY u.email`, orgID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*models.MemberQuota, error) {
		m := &models.MemberQuota{}
		return m, row.Scan(&m.OrgID, &m.UserID, &m.Email, &m.Projects)
	})
}

func (s *Postgres) SetMemberQuota(ctx context.Context, orgID, userID string, projects *int, ev *models.AuditEvent) error {
	if projects != nil {
		if err := models.QuotaUserProjects.CheckValue(*projects); err != nil {
			return err
		}
	}
	return s.audited(ctx, ev, func(tx pgx.Tx) error {
		var ok bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM organizations WHERE id = $1)
			AND EXISTS (SELECT 1 FROM users WHERE id = $2 AND deleted_at IS NULL)`, orgID, userID).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		if projects == nil {
			_, err := tx.Exec(ctx, `DELETE FROM quota_members WHERE org_id = $1 AND user_id = $2`, orgID, userID)
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO quota_members (org_id, user_id, projects) VALUES ($1, $2, $3)
			ON CONFLICT (org_id, user_id) DO UPDATE SET projects = $3`, orgID, userID, *projects)
		return err
	})
}

func (s *Postgres) GetQuotaUsage(ctx context.Context, orgID string) (*models.QuotaUsage, error) {
	if _, err := s.GetOrgQuota(ctx, orgID); err != nil {
		return nil, err
	}
	u := &models.QuotaUsage{OwnedByUser: map[string]int{}, BuildsByProject: map[string]int{}}
	rows, err := s.pool.Query(ctx, `SELECT COALESCE(owner_id, ''), count(*) FROM projects
		WHERE org_id = $1 AND deleted_at IS NULL AND kind <> 'page' GROUP BY owner_id`, orgID)
	if err != nil {
		return nil, err
	}
	var owner string
	var n int
	if _, err := pgx.ForEachRow(rows, []any{&owner, &n}, func() error {
		u.Projects += n
		if owner != "" {
			u.OwnedByUser[owner] = n
		}
		return nil
	}); err != nil {
		return nil, err
	}
	rows, err = s.pool.Query(ctx, `SELECT d.project_id, count(*) FROM deployments d JOIN projects p ON p.id = d.project_id
		WHERE p.org_id = $1 AND d.status IN ('BUILDING', 'DEPLOYING') GROUP BY d.project_id`, orgID)
	if err != nil {
		return nil, err
	}
	var project string
	if _, err := pgx.ForEachRow(rows, []any{&project, &n}, func() error {
		u.ActiveBuilds += n
		u.BuildsByProject[project] = n
		return nil
	}); err != nil {
		return nil, err
	}
	return u, nil
}

// lockOrg takes the organization's row lock, serializing quota admissions in
// it. Lock order is organization, then project.
func lockOrg(ctx context.Context, tx pgx.Tx, orgID string) (slug string, err error) {
	err = tx.QueryRow(ctx, `SELECT slug FROM organizations WHERE id = $1 FOR UPDATE`, orgID).Scan(&slug)
	return slug, mapErr(err)
}

// admitProject returns a *models.QuotaError when one more project owned by
// ownerID would exceed a limit. Pages and other projects are counted apart.
// exclude is a project not to count (the one being transferred). The caller holds the organization lock.
func admitProject(ctx context.Context, tx pgx.Tx, orgID, orgSlug, ownerID, exclude string, kind models.ProjectKind, countOrg bool) error {
	defaults, err := quotaDefaults(ctx, tx)
	if err != nil {
		return err
	}
	q, err := orgQuota(ctx, tx, orgID)
	if err != nil {
		return err
	}
	page := kind == models.KindPage
	var inOrg, owned int
	if err := tx.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE owner_id = $2) FROM projects
		WHERE org_id = $1 AND deleted_at IS NULL AND id <> $3 AND (kind = 'page') = $4`, orgID, ownerID, exclude, page).Scan(&inOrg, &owned); err != nil {
		return err
	}
	if page {
		if limit := q.Effective(defaults, models.QuotaUserPages); ownerID != "" && !models.AtMost(owned, limit) {
			return &models.QuotaError{Kind: models.QuotaUserPages, Limit: limit, Used: owned, Scope: ownerEmail(ctx, tx, ownerID)}
		}
		return nil
	}
	if limit := q.Effective(defaults, models.QuotaOrgProjects); countOrg && !models.AtMost(inOrg, limit) {
		return &models.QuotaError{Kind: models.QuotaOrgProjects, Limit: limit, Used: inOrg, Scope: orgSlug}
	}
	if ownerID == "" {
		return nil
	}
	var member *models.MemberQuota
	var n int
	err = tx.QueryRow(ctx, `SELECT projects FROM quota_members WHERE org_id = $1 AND user_id = $2`, orgID, ownerID).Scan(&n)
	switch {
	case err == nil:
		member = &models.MemberQuota{Projects: n}
	case !errors.Is(err, pgx.ErrNoRows):
		return err
	}
	if limit := q.UserEffective(defaults, member); !models.AtMost(owned, limit) {
		return &models.QuotaError{Kind: models.QuotaUserProjects, Limit: limit, Used: owned, Scope: ownerEmail(ctx, tx, ownerID)}
	}
	return nil
}

// ownerEmail names an owner in a quota error.
func ownerEmail(ctx context.Context, tx pgx.Tx, id string) string {
	var email string
	if err := tx.QueryRow(ctx, `SELECT email FROM users WHERE id = $1`, id).Scan(&email); err != nil {
		return id
	}
	return email
}

func (s *Postgres) AcquireRelease(ctx context.Context, deploymentID string) (bool, error) {
	var deploying bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM deployments WHERE id = $1 AND status = 'DEPLOYING')`,
		deploymentID).Scan(&deploying); err != nil {
		return false, err
	}
	if !deploying {
		return false, ErrNotFound
	}
	// The row lock serializes contenders: a second UPDATE re-reads the lease
	// the first one took and finds it held by a DEPLOYING deployment.
	tag, err := s.pool.Exec(ctx, `UPDATE projects p SET release_lock = d.id FROM deployments d
		WHERE d.id = $1 AND d.status = 'DEPLOYING' AND p.id = d.project_id AND (
			p.release_lock IS NULL OR p.release_lock = d.id OR NOT EXISTS (
				SELECT 1 FROM deployments h WHERE h.id = p.release_lock AND h.status = 'DEPLOYING'))`, deploymentID)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}
