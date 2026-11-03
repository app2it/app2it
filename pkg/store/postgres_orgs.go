package store

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/appit-platform/appit/pkg/models"
)

func (s *Postgres) CreateOrg(ctx context.Context, o *models.Organization, ev *models.AuditEvent) error {
	return s.audited(ctx, ev, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO organizations (id, slug, name, created_at) VALUES ($1, $2, $3, $4)`,
			o.ID, o.Slug, o.Name, timestamp(o.CreatedAt))
		return mapErr(err)
	})
}

func scanOrg(row pgx.Row) (*models.Organization, error) {
	var o models.Organization
	if err := row.Scan(&o.ID, &o.Slug, &o.Name, &o.CreatedAt); err != nil {
		return nil, mapErr(err)
	}
	o.CreatedAt = o.CreatedAt.UTC()
	return &o, nil
}

func (s *Postgres) GetOrgByID(ctx context.Context, id string) (*models.Organization, error) {
	return scanOrg(s.pool.QueryRow(ctx, `SELECT id, slug, name, created_at FROM organizations WHERE id = $1`, id))
}

func (s *Postgres) GetOrgBySlug(ctx context.Context, slug string) (*models.Organization, error) {
	return scanOrg(s.pool.QueryRow(ctx, `SELECT id, slug, name, created_at FROM organizations WHERE slug = $1`, slug))
}

func (s *Postgres) ListOrgs(ctx context.Context) ([]*models.Organization, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, slug, name, created_at FROM organizations ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanOrg)
}

func (s *Postgres) SetOrgMember(ctx context.Context, orgID, userID, role string, ev *models.AuditEvent) error {
	return s.audited(ctx, ev, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO org_members (org_id, user_id, role)
			SELECT $1, $2, $3 WHERE EXISTS (SELECT 1 FROM users WHERE id = $2 AND deleted_at IS NULL)
			ON CONFLICT (org_id, user_id) DO UPDATE SET role = EXCLUDED.role`, orgID, userID, role)
		if err != nil {
			return mapErr(err)
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func (s *Postgres) RemoveOrgMember(ctx context.Context, orgID, userID string, ev *models.AuditEvent) error {
	return s.audited(ctx, ev, func(tx pgx.Tx) error {
		if err := execOneTx(ctx, tx, `DELETE FROM org_members WHERE org_id = $1 AND user_id = $2`, orgID, userID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM team_members WHERE user_id = $2 AND team_id IN (SELECT id FROM teams WHERE org_id = $1)`, orgID, userID)
		return err
	})
}

func (s *Postgres) listMemberships(ctx context.Context, where string, arg string) ([]*models.OrgMembership, error) {
	rows, err := s.pool.Query(ctx, `SELECT m.org_id, m.user_id, u.email, m.role FROM org_members m
		JOIN users u ON u.id = m.user_id AND u.deleted_at IS NULL WHERE `+where+` ORDER BY m.org_id, m.user_id`, arg)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(row pgx.Row) (*models.OrgMembership, error) {
		var m models.OrgMembership
		return &m, row.Scan(&m.OrgID, &m.UserID, &m.Email, &m.Role)
	})
}

func (s *Postgres) ListOrgMembers(ctx context.Context, orgID string) ([]*models.OrgMembership, error) {
	return s.listMemberships(ctx, `m.org_id = $1`, orgID)
}

func (s *Postgres) ListUserOrgs(ctx context.Context, userID string) ([]*models.OrgMembership, error) {
	return s.listMemberships(ctx, `m.user_id = $1`, userID)
}

func (s *Postgres) CreateTeam(ctx context.Context, t *models.Team, ev *models.AuditEvent) error {
	return s.audited(ctx, ev, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO teams (id, org_id, slug, name, created_at) VALUES ($1, $2, $3, $4, $5)`,
			t.ID, t.OrgID, t.Slug, t.Name, timestamp(t.CreatedAt))
		return mapErr(err)
	})
}

// effectiveMembers: a linked team's members are its SCIM group's.
const effectiveMembers = `SELECT user_id FROM team_members WHERE team_id = $1
		AND (SELECT scim_group_id FROM teams WHERE id = $1) IS NULL
	UNION
	SELECT m.user_id FROM scim_group_members m JOIN teams t ON t.scim_group_id = m.group_id WHERE t.id = $1
	ORDER BY 1`

func (s *Postgres) listTeams(ctx context.Context, where string, args ...any) ([]*models.Team, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, org_id, slug, name, COALESCE(scim_group_id, ''), created_at FROM teams t
		WHERE `+where+` ORDER BY slug, id`, args...)
	if err != nil {
		return nil, err
	}
	teams, err := collect(rows, func(row pgx.Row) (*models.Team, error) {
		var t models.Team
		if err := row.Scan(&t.ID, &t.OrgID, &t.Slug, &t.Name, &t.SCIMGroupID, &t.CreatedAt); err != nil {
			return nil, err
		}
		t.CreatedAt = t.CreatedAt.UTC()
		return &t, nil
	})
	if err != nil {
		return nil, err
	}
	for _, t := range teams {
		mrows, err := s.pool.Query(ctx, effectiveMembers, t.ID)
		if err != nil {
			return nil, err
		}
		ids, err := pgx.CollectRows(mrows, pgx.RowTo[string])
		if err != nil {
			return nil, err
		}
		t.MemberIDs = ids
	}
	return teams, nil
}

func (s *Postgres) oneTeam(ctx context.Context, where string, args ...any) (*models.Team, error) {
	teams, err := s.listTeams(ctx, where, args...)
	if err != nil {
		return nil, err
	}
	if len(teams) == 0 {
		return nil, ErrNotFound
	}
	return teams[0], nil
}

func (s *Postgres) GetTeam(ctx context.Context, orgID, slug string) (*models.Team, error) {
	return s.oneTeam(ctx, `org_id = $1 AND slug = $2`, orgID, slug)
}

func (s *Postgres) GetTeamByID(ctx context.Context, id string) (*models.Team, error) {
	return s.oneTeam(ctx, `id = $1`, id)
}

func (s *Postgres) ListTeams(ctx context.Context, orgID string) ([]*models.Team, error) {
	return s.listTeams(ctx, `org_id = $1`, orgID)
}

func (s *Postgres) DeleteTeam(ctx context.Context, id string, ev *models.AuditEvent) error {
	return s.audited(ctx, ev, func(tx pgx.Tx) error {
		if err := execOneTx(ctx, tx, `DELETE FROM teams WHERE id = $1`, id); err != nil {
			return err
		}
		// app_grants has no foreign key to teams; remove the team's grants too.
		if _, err := tx.Exec(ctx, `DELETE FROM app_grants WHERE subject_type = $1 AND subject_id = $2`, models.AppGrantTeam, id); err != nil {
			return mapErr(err)
		}
		return nil
	})
}

func (s *Postgres) SetTeamMember(ctx context.Context, teamID, userID string, member bool, ev *models.AuditEvent) error {
	return s.audited(ctx, ev, func(tx pgx.Tx) error {
		if !member {
			return execOneTx(ctx, tx, `DELETE FROM team_members WHERE team_id = $1 AND user_id = $2`, teamID, userID)
		}
		tag, err := tx.Exec(ctx, `INSERT INTO team_members (team_id, user_id)
			SELECT t.id, $2 FROM teams t JOIN org_members m ON m.org_id = t.org_id AND m.user_id = $2 WHERE t.id = $1
			ON CONFLICT DO NOTHING`, teamID, userID)
		if err != nil {
			return mapErr(err)
		}
		if tag.RowsAffected() == 0 {
			var exists bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM team_members WHERE team_id = $1 AND user_id = $2)`, teamID, userID).Scan(&exists); err != nil || !exists {
				return ErrNotFound
			}
		}
		return nil
	})
}

func (s *Postgres) LinkTeam(ctx context.Context, teamID, scimGroupID string, ev *models.AuditEvent) error {
	return s.audited(ctx, ev, func(tx pgx.Tx) error {
		return execOneTx(ctx, tx, `UPDATE teams SET scim_group_id = NULLIF($2, '') WHERE id = $1`, teamID, scimGroupID)
	})
}

func (s *Postgres) ListUserTeams(ctx context.Context, userID string) ([]*models.Team, error) {
	return s.listTeams(ctx, `(t.scim_group_id IS NULL AND EXISTS (SELECT 1 FROM team_members m WHERE m.team_id = t.id AND m.user_id = $1))
		OR EXISTS (SELECT 1 FROM scim_group_members g WHERE g.group_id = t.scim_group_id AND g.user_id = $1)`, userID)
}

func (s *Postgres) SetProjectGrant(ctx context.Context, projectID, teamID, role string, ev *models.AuditEvent) error {
	return s.audited(ctx, ev, func(tx pgx.Tx) error {
		if role == "" {
			return execOneTx(ctx, tx, `DELETE FROM project_grants WHERE project_id = $1 AND team_id = $2`, projectID, teamID)
		}
		tag, err := tx.Exec(ctx, `INSERT INTO project_grants (project_id, team_id, role)
			SELECT p.id, t.id, $3 FROM projects p JOIN teams t ON t.org_id = p.org_id WHERE p.id = $1 AND t.id = $2
			ON CONFLICT (project_id, team_id) DO UPDATE SET role = EXCLUDED.role`, projectID, teamID, role)
		if err != nil {
			return mapErr(err)
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func (s *Postgres) ListProjectGrants(ctx context.Context, projectID string) ([]*models.ProjectGrant, error) {
	rows, err := s.pool.Query(ctx, `SELECT project_id, team_id, role FROM project_grants WHERE project_id = $1 ORDER BY team_id`, projectID)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(row pgx.Row) (*models.ProjectGrant, error) {
		var g models.ProjectGrant
		return &g, row.Scan(&g.ProjectID, &g.TeamID, &g.Role)
	})
}
