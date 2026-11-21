package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/app2it/app2it/pkg/models"
)

func (s *Postgres) SetUserSSOSubject(ctx context.Context, userID, subject string) error {
	return s.execOne(ctx, `UPDATE users SET sso_subject = $2 WHERE id = $1`, userID, subject)
}

func (s *Postgres) LinkUserSSOSubject(ctx context.Context, userID, subject string, ev *models.AuditEvent) error {
	return s.audited(ctx, ev, func(tx pgx.Tx) error {
		return execOneTx(ctx, tx, `UPDATE users SET sso_subject = $2 WHERE id = $1 AND deleted_at IS NULL`, userID, subject)
	})
}

func (s *Postgres) GetUserBySSOSubject(ctx context.Context, subject string) (*models.User, error) {
	return scanUser(s.pool.QueryRow(ctx, `SELECT `+userColumns+` FROM users WHERE sso_subject = $1`, subject))
}

func (s *Postgres) CreateLoginRequest(ctx context.Context, r *models.LoginRequest) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO login_requests (state_hash, nonce, code_verifier, return_to, created_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6)`, r.StateHash, r.Nonce, r.CodeVerifier, r.ReturnTo, timestamp(r.CreatedAt), timestamp(r.ExpiresAt))
	return mapErr(err)
}

func (s *Postgres) TakeLoginRequest(ctx context.Context, stateHash string) (*models.LoginRequest, error) {
	var r models.LoginRequest
	err := s.pool.QueryRow(ctx, `DELETE FROM login_requests WHERE state_hash = $1 AND expires_at > now()
		RETURNING state_hash, nonce, code_verifier, return_to, created_at, expires_at`, stateHash).
		Scan(&r.StateHash, &r.Nonce, &r.CodeVerifier, &r.ReturnTo, &r.CreatedAt, &r.ExpiresAt)
	if err != nil {
		return nil, mapErr(err)
	}
	r.CreatedAt, r.ExpiresAt = r.CreatedAt.UTC(), r.ExpiresAt.UTC()
	return &r, nil
}

const sessionColumns = "id, user_id, token_hash, created_at, expires_at, last_activity_at"

func sessionActivity(sess *models.Session) *time.Time {
	if sess.LastActivityAt == nil {
		return nil
	}
	at := sess.LastActivityAt.UTC().Truncate(time.Microsecond)
	return &at
}

func scanSession(row pgx.Row) (*models.Session, error) {
	var sess models.Session
	if err := row.Scan(&sess.ID, &sess.UserID, &sess.TokenHash, &sess.CreatedAt, &sess.ExpiresAt, &sess.LastActivityAt); err != nil {
		return nil, mapErr(err)
	}
	sess.CreatedAt, sess.ExpiresAt = sess.CreatedAt.UTC(), sess.ExpiresAt.UTC()
	sess.LastActivityAt = sessionActivity(&sess)
	return &sess, nil
}

func (s *Postgres) CreateSession(ctx context.Context, sess *models.Session) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO sessions (id, user_id, token_hash, created_at, expires_at, last_activity_at)
		VALUES ($1, $2, $3, $4, $5, $6)`, sess.ID, sess.UserID, sess.TokenHash, timestamp(sess.CreatedAt), timestamp(sess.ExpiresAt), sessionActivity(sess))
	return mapErr(err)
}

func (s *Postgres) GetSessionByHash(ctx context.Context, tokenHash string) (*models.Session, error) {
	return scanSession(s.pool.QueryRow(ctx, `SELECT `+sessionColumns+` FROM sessions
		WHERE token_hash = $1 AND expires_at > now()`, tokenHash))
}

func (s *Postgres) GetActiveSession(ctx context.Context, tokenHash string, now time.Time, idle time.Duration) (*models.Session, error) {
	return scanSession(s.pool.QueryRow(ctx, `SELECT `+sessionColumns+` FROM sessions
		WHERE token_hash = $1 AND expires_at > $2 AND last_activity_at > $2::timestamptz - $3::bigint * interval '1 microsecond'`,
		tokenHash, now.UTC().Truncate(time.Microsecond), idle.Microseconds()))
}

func (s *Postgres) TouchActiveSession(ctx context.Context, tokenHash string, now time.Time, idle time.Duration) (*models.Session, error) {
	// PostgreSQL rechecks this predicate after locking a concurrently updated row.
	return scanSession(s.pool.QueryRow(ctx, `UPDATE sessions SET last_activity_at = GREATEST(last_activity_at, $2::timestamptz)
		WHERE token_hash = $1 AND expires_at > $2 AND last_activity_at > $2::timestamptz - $3::bigint * interval '1 microsecond'
		RETURNING `+sessionColumns, tokenHash, now.UTC().Truncate(time.Microsecond), idle.Microseconds()))
}

func (s *Postgres) DeleteSession(ctx context.Context, id string) error {
	return s.execOne(ctx, `DELETE FROM sessions WHERE id = $1`, id)
}

const deviceColumns = `id, device_code_hash, user_code, client_name, status, COALESCE(user_id, ''), token_issued, created_at, expires_at`

func scanDevice(row pgx.Row) (*models.DeviceAuthorization, error) {
	var d models.DeviceAuthorization
	if err := row.Scan(&d.ID, &d.DeviceCodeHash, &d.UserCode, &d.ClientName, &d.Status, &d.UserID, &d.TokenIssued, &d.CreatedAt, &d.ExpiresAt); err != nil {
		return nil, mapErr(err)
	}
	d.CreatedAt, d.ExpiresAt = d.CreatedAt.UTC(), d.ExpiresAt.UTC()
	return &d, nil
}

func (s *Postgres) CreateDeviceAuthorization(ctx context.Context, d *models.DeviceAuthorization) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO device_authorizations (id, device_code_hash, user_code, client_name, status, created_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`, d.ID, d.DeviceCodeHash, d.UserCode, d.ClientName, d.Status, timestamp(d.CreatedAt), timestamp(d.ExpiresAt))
	return mapErr(err)
}

func (s *Postgres) GetDeviceAuthorizationByUserCode(ctx context.Context, userCode string) (*models.DeviceAuthorization, error) {
	return scanDevice(s.pool.QueryRow(ctx, `SELECT `+deviceColumns+` FROM device_authorizations
		WHERE user_code = $1 AND expires_at > now()`, userCode))
}

func (s *Postgres) ResolveDeviceAuthorization(ctx context.Context, id, userID string, approve bool) error {
	status := models.DeviceDenied
	if approve {
		status = models.DeviceApproved
	}
	return s.execOne(ctx, `UPDATE device_authorizations SET status = $3, user_id = $2
		WHERE id = $1 AND status = $4 AND expires_at > now()`, id, userID, status, models.DevicePending)
}

func (s *Postgres) ClaimDeviceToken(ctx context.Context, deviceCodeHash string) (*models.DeviceAuthorization, error) {
	// Claim atomically: only one poller can flip token_issued.
	d, err := scanDevice(s.pool.QueryRow(ctx, `UPDATE device_authorizations SET token_issued = true
		WHERE device_code_hash = $1 AND status = $2 AND NOT token_issued AND expires_at > now()
		RETURNING `+deviceColumns, deviceCodeHash, models.DeviceApproved))
	if err != ErrNotFound {
		return d, err
	}
	// Not claimable: report a pending or denied authorization; anything else
	// (unknown, expired, already issued) is not found.
	return scanDevice(s.pool.QueryRow(ctx, `SELECT `+deviceColumns+` FROM device_authorizations
		WHERE device_code_hash = $1 AND status <> $2 AND expires_at > now()`, deviceCodeHash, models.DeviceApproved))
}
