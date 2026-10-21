package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/appit-platform/appit/pkg/models"
)

const scimTokenColumns = `id, hash, prefix, created_at, created_by, expires_at, revoked_at, last_used_at`

func scanSCIMToken(row pgx.Row) (*models.SCIMToken, error) {
	k := &models.SCIMToken{}
	err := row.Scan(&k.ID, &k.Hash, &k.Prefix, &k.CreatedAt, &k.CreatedBy, &k.ExpiresAt, &k.RevokedAt, &k.LastUsedAt)
	return k, mapErr(err)
}

func (s *Postgres) CreateSCIMToken(ctx context.Context, t *models.SCIMToken, overlapUntil time.Time, ev *models.AuditEvent) error {
	return s.audited(ctx, ev, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE scim_tokens SET expires_at = $1
			WHERE revoked_at IS NULL AND (expires_at IS NULL OR expires_at > $1)`, overlapUntil); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO scim_tokens (`+scimTokenColumns+`) VALUES ($1, $2, $3, $4, $5, $6, NULL, NULL)`,
			t.ID, t.Hash, t.Prefix, timestamp(t.CreatedAt), t.CreatedBy, t.ExpiresAt)
		return mapErr(err)
	})
}

func (s *Postgres) RevokeSCIMTokens(ctx context.Context, ev *models.AuditEvent) error {
	return s.audited(ctx, ev, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE scim_tokens SET revoked_at = $1
			WHERE revoked_at IS NULL AND (expires_at IS NULL OR expires_at > $1)`, now())
		return err
	})
}

func (s *Postgres) AuthenticateSCIM(ctx context.Context, hash string, at time.Time) (*models.SCIMToken, error) {
	k, err := scanSCIMToken(s.pool.QueryRow(ctx, `SELECT `+scimTokenColumns+` FROM scim_tokens
		WHERE hash = $1 AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > $2)`, hash, at))
	if err != nil {
		return nil, err
	}
	if k.LastUsedAt == nil || at.Sub(*k.LastUsedAt) >= scimTokenTouch {
		t := at.UTC()
		if _, err := s.pool.Exec(ctx, `UPDATE scim_tokens SET last_used_at = $2 WHERE id = $1`, k.ID, t); err != nil {
			return nil, err
		}
		k.LastUsedAt = &t
	}
	return k, nil
}

func (s *Postgres) ListSCIMTokens(ctx context.Context) ([]*models.SCIMToken, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+scimTokenColumns+` FROM scim_tokens ORDER BY created_at DESC, id DESC LIMIT 50`)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanSCIMToken)
}
