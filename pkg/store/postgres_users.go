package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/app2it/app2it/pkg/models"
)

// auditLockID serializes audit appends (pg_advisory_xact_lock), so each
// event's seq and prev_hash follow the previous event's.
const auditLockID = 7_160_519_203

// previewLockID serializes preview label allocation.
const previewLockID = 7_160_519_204

func (s *Postgres) ListUsers(ctx context.Context, includeDeleted bool) ([]*models.User, error) {
	where := ` WHERE deleted_at IS NULL`
	if includeDeleted {
		where = ""
	}
	rows, err := s.pool.Query(ctx, `SELECT `+userColumns+` FROM users`+where+` ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanUser)
}

// audited runs change and then appends ev in one transaction. A nil ev is
// for internal bookkeeping that is not an action (SetSetting).
func (s *Postgres) audited(ctx context.Context, ev *models.AuditEvent, change func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := change(tx); err != nil || ev == nil {
			return err
		}
		return appendAudit(ctx, tx, ev)
	})
}

func execOneTx(ctx context.Context, tx pgx.Tx, sql string, args ...any) error {
	tag, err := tx.Exec(ctx, sql, args...)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Postgres) SetUserDisabled(ctx context.Context, id string, disabled bool, ev *models.AuditEvent) error {
	return s.audited(ctx, ev, func(tx pgx.Tx) error {
		if disabled {
			return execOneTx(ctx, tx, `UPDATE users SET disabled_at = COALESCE(disabled_at, $2)
				WHERE id = $1 AND deleted_at IS NULL`, id, now())
		}
		return execOneTx(ctx, tx, `UPDATE users SET disabled_at = NULL WHERE id = $1 AND deleted_at IS NULL`, id)
	})
}

func (s *Postgres) SoftDeleteUser(ctx context.Context, id, reason string, ev *models.AuditEvent) error {
	return s.audited(ctx, ev, func(tx pgx.Tx) error {
		if err := execOneTx(ctx, tx, `UPDATE users SET deleted_at = $2, deleted_by = NULLIF($3, ''), delete_reason = $4
			WHERE id = $1 AND deleted_at IS NULL`, id, now(), ev.ActorID, reason); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM api_tokens WHERE user_id = $1`, id); err != nil {
			return err
		}
		for _, table := range []string{"scim_group_members", "team_members", "org_members"} {
			if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE user_id = $1`, id); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Postgres) EraseUser(ctx context.Context, id string, ev *models.AuditEvent) error {
	return s.audited(ctx, ev, func(tx pgx.Tx) error {
		if err := execOneTx(ctx, tx, `UPDATE users SET email = $2, name = '', sso_subject = NULL, delete_reason = '', erased_at = $3
			WHERE id = $1 AND deleted_at IS NOT NULL AND erased_at IS NULL`, id, models.ErasedEmail(id), now()); err != nil {
			return err
		}
		for _, table := range []string{"scim_profiles", "quota_members", "sessions", "device_authorizations"} {
			if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE user_id = $1`, id); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `DELETE FROM app_grants WHERE subject_type = 'user' AND subject_id = $1`, id)
		return err
	})
}

func (s *Postgres) ReplaceUserTokens(ctx context.Context, userID string, replacement *models.APIToken, ev *models.AuditEvent) (int, error) {
	var revoked int
	err := s.audited(ctx, ev, func(tx pgx.Tx) error {
		var locked string
		if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`, userID).Scan(&locked); err != nil {
			return mapErr(err)
		}
		tag, err := tx.Exec(ctx, `DELETE FROM api_tokens WHERE user_id = $1`, userID)
		if err != nil {
			return err
		}
		revoked = int(tag.RowsAffected())
		setDetail(ev, "revoked", strconv.Itoa(revoked))
		if replacement != nil {
			return insertToken(ctx, tx, replacement)
		}
		return nil
	})
	return revoked, err
}

func (s *Postgres) TransferProject(ctx context.Context, projectID, newOwnerID string, ev *models.AuditEvent) error {
	return s.audited(ctx, ev, func(tx pgx.Tx) error {
		var owner string
		if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE id = $1 AND deleted_at IS NULL FOR SHARE`, newOwnerID).Scan(&owner); err != nil {
			return mapErr(err)
		}
		var orgID, current string
		var kind models.ProjectKind
		if err := tx.QueryRow(ctx, `SELECT org_id, COALESCE(owner_id, ''), kind FROM projects WHERE id = $1`, projectID).Scan(&orgID, &current, &kind); err != nil {
			return mapErr(err)
		}
		if current != newOwnerID {
			slug, err := lockOrg(ctx, tx, orgID)
			if err != nil {
				return err
			}
			if err := admitProject(ctx, tx, orgID, slug, newOwnerID, projectID, kind, false); err != nil {
				return err
			}
		}
		return execOneTx(ctx, tx, `UPDATE projects SET owner_id = $2, updated_at = $3 WHERE id = $1`, projectID, newOwnerID, now())
	})
}

func (s *Postgres) AppendAuditEvent(ctx context.Context, ev *models.AuditEvent) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return appendAudit(ctx, tx, ev) })
}

// appendAudit seals ev after the newest event and inserts it. It must run in
// the transaction of the change it records.
func appendAudit(ctx context.Context, tx pgx.Tx, ev *models.AuditEvent) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, auditLockID); err != nil {
		return fmt.Errorf("lock audit log: %w", err)
	}
	var seq int64
	var prev string
	err := tx.QueryRow(ctx, `SELECT seq, hash FROM audit_events ORDER BY seq DESC LIMIT 1`).Scan(&seq, &prev)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("read audit log head: %w", err)
	}
	models.SealAuditEvent(ev, seq, prev, now())
	detail := ev.Detail
	if detail == nil {
		detail = map[string]string{}
	}
	raw, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO audit_events (seq, id, at, actor_id, actor_email, source, action,
		target_type, target_id, detail, prev_hash, hash) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
		ev.Seq, ev.ID, ev.Time, ev.ActorID, ev.ActorEmail, ev.Source, ev.Action,
		ev.TargetType, ev.TargetID, raw, ev.PrevHash, ev.Hash)
	return mapErr(err)
}

const auditColumns = `seq, id, at, actor_id, actor_email, source, action,
		target_type, target_id, detail, prev_hash, hash`

func (s *Postgres) ListAuditEvents(ctx context.Context, afterSeq int64, limit int) ([]*models.AuditEvent, error) {
	return s.queryAudit(ctx, `SELECT `+auditColumns+` FROM audit_events
		WHERE seq > $1 ORDER BY seq LIMIT $2`, afterSeq, limit)
}

func (s *Postgres) LatestAuditEvents(ctx context.Context, limit int) ([]*models.AuditEvent, error) {
	list, err := s.queryAudit(ctx, `SELECT `+auditColumns+` FROM audit_events ORDER BY seq DESC LIMIT $1`, limit)
	slices.Reverse(list)
	return list, err
}

func (s *Postgres) ListTargetAuditEvents(ctx context.Context, targetType, targetID string, limit int) ([]*models.AuditEvent, error) {
	return s.queryAudit(ctx, `SELECT `+auditColumns+` FROM audit_events
		WHERE target_type = $1 AND target_id = $2 ORDER BY seq DESC LIMIT $3`, targetType, targetID, limit)
}

func (s *Postgres) queryAudit(ctx context.Context, query string, args ...any) ([]*models.AuditEvent, error) {
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(row pgx.Row) (*models.AuditEvent, error) {
		var e models.AuditEvent
		var raw []byte
		if err := row.Scan(&e.Seq, &e.ID, &e.Time, &e.ActorID, &e.ActorEmail, &e.Source, &e.Action,
			&e.TargetType, &e.TargetID, &raw, &e.PrevHash, &e.Hash); err != nil {
			return nil, err
		}
		e.Time = e.Time.UTC()
		if err := json.Unmarshal(raw, &e.Detail); err != nil {
			return nil, fmt.Errorf("audit event %d detail: %w", e.Seq, err)
		}
		if len(e.Detail) == 0 {
			e.Detail = nil
		}
		return &e, nil
	})
}
