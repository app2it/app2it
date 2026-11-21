package store

import (
	"context"
	"sort"

	"github.com/jackc/pgx/v5"

	"github.com/app2it/app2it/pkg/models"
)

func (s *Postgres) SetSCIMProfile(ctx context.Context, p *models.SCIMProfile) error {
	tag, err := s.pool.Exec(ctx, `INSERT INTO scim_profiles (user_id, user_name, external_id, given_name, family_name)
		SELECT $1, $2, $3, $4, $5 WHERE EXISTS (SELECT 1 FROM users WHERE id = $1 AND deleted_at IS NULL)
		ON CONFLICT (user_id) DO UPDATE SET user_name = EXCLUDED.user_name, external_id = EXCLUDED.external_id,
			given_name = EXCLUDED.given_name, family_name = EXCLUDED.family_name`,
		p.UserID, p.UserName, p.ExternalID, p.GivenName, p.FamilyName)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

const scimProfileColumns = `user_id, user_name, external_id, given_name, family_name`

func scanSCIMProfile(row pgx.Row) (*models.SCIMProfile, error) {
	var p models.SCIMProfile
	if err := row.Scan(&p.UserID, &p.UserName, &p.ExternalID, &p.GivenName, &p.FamilyName); err != nil {
		return nil, mapErr(err)
	}
	return &p, nil
}

func (s *Postgres) GetSCIMProfile(ctx context.Context, userID string) (*models.SCIMProfile, error) {
	return scanSCIMProfile(s.pool.QueryRow(ctx, `SELECT `+scimProfileColumns+` FROM scim_profiles WHERE user_id = $1`, userID))
}

func (s *Postgres) GetSCIMProfileByUserName(ctx context.Context, userName string) (*models.SCIMProfile, error) {
	return scanSCIMProfile(s.pool.QueryRow(ctx, `SELECT `+scimProfileColumns+` FROM scim_profiles WHERE lower(user_name) = lower($1)`, userName))
}

func (s *Postgres) ListSCIMProfilesByExternalID(ctx context.Context, externalID string) ([]*models.SCIMProfile, error) {
	if externalID == "" {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT p.user_id, p.user_name, p.external_id, p.given_name, p.family_name
		FROM scim_profiles p JOIN users u ON u.id = p.user_id
		WHERE p.external_id = $1 AND u.deleted_at IS NULL ORDER BY p.user_id`, externalID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []*models.SCIMProfile
	for rows.Next() {
		p, err := scanSCIMProfile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, mapErr(rows.Err())
}

func (s *Postgres) UpdateUserIdentity(ctx context.Context, userID, email, name string, ev *models.AuditEvent) error {
	return s.audited(ctx, ev, func(tx pgx.Tx) error {
		return execOneTx(ctx, tx, `UPDATE users SET email = $2, name = $3 WHERE id = $1 AND deleted_at IS NULL`, userID, email, name)
	})
}

// setMembers replaces a group's members, which must be undeleted users.
func setMembers(ctx context.Context, tx pgx.Tx, groupID string, members []string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM scim_group_members WHERE group_id = $1`, groupID); err != nil {
		return err
	}
	unique := dedupe(members)
	if len(unique) == 0 {
		return nil
	}
	tag, err := tx.Exec(ctx, `INSERT INTO scim_group_members (group_id, user_id)
		SELECT $1, id FROM users WHERE id = ANY($2) AND deleted_at IS NULL`, groupID, unique)
	if err != nil {
		return mapErr(err)
	}
	if int(tag.RowsAffected()) != len(unique) {
		return ErrNotFound
	}
	return nil
}

func dedupe(ids []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

func (s *Postgres) CreateSCIMGroup(ctx context.Context, g *models.SCIMGroup) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO scim_groups (id, display_name, external_id, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5)`, g.ID, g.DisplayName, g.ExternalID, timestamp(g.CreatedAt), timestamp(g.UpdatedAt)); err != nil {
			return mapErr(err)
		}
		return setMembers(ctx, tx, g.ID, g.MemberIDs)
	})
}

func (s *Postgres) UpdateSCIMGroup(ctx context.Context, g *models.SCIMGroup) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := execOneTx(ctx, tx, `UPDATE scim_groups SET display_name = $2, external_id = $3, updated_at = $4 WHERE id = $1`,
			g.ID, g.DisplayName, g.ExternalID, now()); err != nil {
			return err
		}
		return setMembers(ctx, tx, g.ID, g.MemberIDs)
	})
}

func (s *Postgres) DeleteSCIMGroup(ctx context.Context, id string) error {
	return s.execOne(ctx, `DELETE FROM scim_groups WHERE id = $1`, id)
}

func (s *Postgres) listGroups(ctx context.Context, where string, args ...any) ([]*models.SCIMGroup, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, display_name, external_id, created_at, updated_at FROM scim_groups `+where+` ORDER BY created_at, id`, args...)
	if err != nil {
		return nil, err
	}
	groups, err := collect(rows, func(row pgx.Row) (*models.SCIMGroup, error) {
		var g models.SCIMGroup
		if err := row.Scan(&g.ID, &g.DisplayName, &g.ExternalID, &g.CreatedAt, &g.UpdatedAt); err != nil {
			return nil, err
		}
		g.CreatedAt, g.UpdatedAt = g.CreatedAt.UTC(), g.UpdatedAt.UTC()
		return &g, nil
	})
	if err != nil || len(groups) == 0 {
		return groups, err
	}
	byID := map[string]*models.SCIMGroup{}
	ids := make([]string, 0, len(groups))
	for _, g := range groups {
		byID[g.ID] = g
		ids = append(ids, g.ID)
	}
	mrows, err := s.pool.Query(ctx, `SELECT group_id, user_id FROM scim_group_members WHERE group_id = ANY($1) ORDER BY user_id`, ids)
	if err != nil {
		return nil, err
	}
	defer mrows.Close()
	for mrows.Next() {
		var gid, uid string
		if err := mrows.Scan(&gid, &uid); err != nil {
			return nil, err
		}
		byID[gid].MemberIDs = append(byID[gid].MemberIDs, uid)
	}
	return groups, mrows.Err()
}

func (s *Postgres) GetSCIMGroup(ctx context.Context, id string) (*models.SCIMGroup, error) {
	groups, err := s.listGroups(ctx, `WHERE id = $1`, id)
	if err != nil {
		return nil, err
	}
	if len(groups) == 0 {
		return nil, ErrNotFound
	}
	return groups[0], nil
}

func (s *Postgres) ListSCIMGroups(ctx context.Context) ([]*models.SCIMGroup, error) {
	return s.listGroups(ctx, "")
}

func (s *Postgres) GetSetting(ctx context.Context, key string) (string, error) {
	var v string
	if err := s.pool.QueryRow(ctx, `SELECT value FROM settings WHERE key = $1`, key).Scan(&v); err != nil {
		return "", mapErr(err)
	}
	return v, nil
}

func (s *Postgres) SetSetting(ctx context.Context, key, value string, ev *models.AuditEvent) error {
	return s.audited(ctx, ev, func(tx pgx.Tx) error {
		if value == "" {
			_, err := tx.Exec(ctx, `DELETE FROM settings WHERE key = $1`, key)
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO settings (key, value) VALUES ($1, $2)
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, key, value)
		return err
	})
}
