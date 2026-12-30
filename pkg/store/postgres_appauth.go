package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/app2it/app2it/pkg/models"
)

func (s *Postgres) GetAppAuthPolicy(ctx context.Context, projectID string) (*models.AppAuthPolicy, error) {
	p := &models.AppAuthPolicy{ProjectID: projectID, Grants: []*models.AppGrant{}}
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM app_protection WHERE project_id = p.id)
		FROM projects p WHERE p.id = $1`, projectID).Scan(&p.Protected)
	if err != nil {
		return nil, mapErr(err)
	}
	rows, err := s.pool.Query(ctx, `SELECT project_id, subject_type, subject_id, role, created_at FROM app_grants
		WHERE project_id = $1 ORDER BY subject_type, subject_id, role`, projectID)
	if err != nil {
		return nil, err
	}
	grants, err := collect(rows, func(row pgx.Row) (*models.AppGrant, error) {
		var g models.AppGrant
		if err := row.Scan(&g.ProjectID, &g.SubjectType, &g.SubjectID, &g.Role, &g.CreatedAt); err != nil {
			return nil, err
		}
		g.CreatedAt = g.CreatedAt.UTC()
		return &g, nil
	})
	if err != nil {
		return nil, err
	}
	if grants != nil {
		p.Grants = grants
	}
	return p, nil
}

func (s *Postgres) SetAppProtection(ctx context.Context, projectID string, protected bool, ev *models.AuditEvent) error {
	return s.audited(ctx, ev, func(tx pgx.Tx) error {
		var live bool
		err := tx.QueryRow(ctx, `SELECT deleted_at IS NULL FROM projects WHERE id = $1 FOR UPDATE`, projectID).Scan(&live)
		if err != nil {
			return mapErr(err)
		}
		if !live {
			return ErrNotFound
		}
		if !protected {
			_, err = tx.Exec(ctx, `DELETE FROM app_protection WHERE project_id = $1`, projectID)
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE projects SET public_request = '' WHERE id = $1 AND public_request <> ''`, projectID); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO app_protection (project_id, protected_at) VALUES ($1, $2)
			ON CONFLICT (project_id) DO NOTHING`, projectID, now())
		return err
	})
}

func (s *Postgres) ListAppProtectedProjects(ctx context.Context) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT a.project_id FROM app_protection a
		JOIN projects p ON p.id = a.project_id WHERE p.deleted_at IS NULL ORDER BY a.project_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Postgres) SetAppGrant(ctx context.Context, g *models.AppGrant, add bool, ev *models.AuditEvent) error {
	return s.audited(ctx, ev, func(tx pgx.Tx) error {
		if !add {
			return execOneTx(ctx, tx, `DELETE FROM app_grants USING projects p
				WHERE app_grants.project_id = $1 AND p.id = app_grants.project_id AND p.deleted_at IS NULL
				AND subject_type = $2 AND subject_id = $3 AND role = $4`, g.ProjectID, g.SubjectType, g.SubjectID, g.Role)
		}
		var subject string
		switch g.SubjectType {
		case models.AppGrantTeam:
			subject = `SELECT p.id FROM projects p JOIN teams t ON t.org_id = p.org_id
				WHERE p.id = $1 AND p.deleted_at IS NULL AND t.id = $3`
		case models.AppGrantUser:
			subject = `SELECT p.id FROM projects p JOIN users u ON u.id = $3 AND u.deleted_at IS NULL
				WHERE p.id = $1 AND p.deleted_at IS NULL`
		default:
			return ErrNotFound
		}
		tag, err := tx.Exec(ctx, `INSERT INTO app_grants (project_id, subject_type, subject_id, role, created_at)
			SELECT id, $2, $3, $4, $5 FROM (`+subject+`) target`, g.ProjectID, g.SubjectType, g.SubjectID, g.Role, timestamp(g.CreatedAt))
		if err != nil {
			return mapErr(err)
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

const appAuthRequestColumns = `id, project_id, host, next, state_hash, created_at, expires_at,
	COALESCE(user_id, ''), COALESCE(session_id, ''), COALESCE(session_expires_at, 'epoch'),
	COALESCE(code_hash, ''), COALESCE(code_expires_at, 'epoch')`

func scanAppAuthRequest(row pgx.Row) (*models.AppAuthRequest, error) {
	var r models.AppAuthRequest
	err := row.Scan(&r.ID, &r.ProjectID, &r.Host, &r.Next, &r.StateHash, &r.CreatedAt, &r.ExpiresAt,
		&r.UserID, &r.SessionID, &r.SessionExpiresAt, &r.CodeHash, &r.CodeExpiresAt)
	if err != nil {
		return nil, mapErr(err)
	}
	r.CreatedAt, r.ExpiresAt = r.CreatedAt.UTC(), r.ExpiresAt.UTC()
	r.SessionExpiresAt, r.CodeExpiresAt = r.SessionExpiresAt.UTC(), r.CodeExpiresAt.UTC()
	if r.SessionID == "" {
		r.SessionExpiresAt = time.Time{}
	}
	if r.CodeHash == "" {
		r.CodeExpiresAt = time.Time{}
	}
	return &r, nil
}

func (s *Postgres) CreateAppAuthRequest(ctx context.Context, r *models.AppAuthRequest) error {
	if _, err := s.pool.Exec(ctx, `DELETE FROM app_auth_requests WHERE expires_at <= now()`); err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `INSERT INTO app_auth_requests (id, project_id, host, next, state_hash, created_at, expires_at)
		SELECT $1, id, $3, $4, $5, $6, $7 FROM projects WHERE id = $2`,
		r.ID, r.ProjectID, r.Host, r.Next, r.StateHash, timestamp(r.CreatedAt), timestamp(r.ExpiresAt))
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Postgres) GetAppAuthRequest(ctx context.Context, id string) (*models.AppAuthRequest, error) {
	return scanAppAuthRequest(s.pool.QueryRow(ctx, `SELECT `+appAuthRequestColumns+` FROM app_auth_requests
		WHERE id = $1 AND user_id IS NULL AND expires_at > now()`, id))
}

func (s *Postgres) AuthorizeAppAuthRequest(ctx context.Context, a *models.AppAuthRequest) error {
	return s.execOne(ctx, `UPDATE app_auth_requests SET user_id = $2, session_id = $3, session_expires_at = $4,
		code_hash = $5, code_expires_at = $6 WHERE id = $1 AND user_id IS NULL AND expires_at > now()`,
		a.ID, a.UserID, a.SessionID, timestamp(a.SessionExpiresAt), a.CodeHash, timestamp(a.CodeExpiresAt))
}

func (s *Postgres) TakeAppAuthCode(ctx context.Context, codeHash string) (*models.AppAuthRequest, error) {
	r, err := scanAppAuthRequest(s.pool.QueryRow(ctx, `DELETE FROM app_auth_requests WHERE code_hash = $1
		RETURNING `+appAuthRequestColumns, codeHash))
	if err != nil {
		return nil, err
	}
	if !time.Now().Before(r.CodeExpiresAt) {
		return nil, ErrNotFound
	}
	return r, nil
}

func (s *Postgres) MarkAppSignIn(ctx context.Context, sessionID, host string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `INSERT INTO app_signins (session_id, host) VALUES ($1, $2)
		ON CONFLICT (session_id, host) DO NOTHING`, sessionID, host)
	if err != nil {
		return false, mapErr(err)
	}
	return tag.RowsAffected() == 1, nil
}

func (s *Postgres) CreateAppAuthKey(ctx context.Context, k *models.AppAuthKey) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO app_auth_keys (id, private_key, created_at, active_from) VALUES ($1, $2, $3, $4)`,
		k.ID, k.PrivateKey, timestamp(k.CreatedAt), timestamp(k.ActiveFrom))
	return mapErr(err)
}

func (s *Postgres) ListAppAuthKeys(ctx context.Context) ([]*models.AppAuthKey, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, private_key, created_at, active_from FROM app_auth_keys ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	keys, err := collect(rows, func(row pgx.Row) (*models.AppAuthKey, error) {
		var k models.AppAuthKey
		if err := row.Scan(&k.ID, &k.PrivateKey, &k.CreatedAt, &k.ActiveFrom); err != nil {
			return nil, err
		}
		k.CreatedAt, k.ActiveFrom = k.CreatedAt.UTC(), k.ActiveFrom.UTC()
		return &k, nil
	})
	if err != nil {
		return nil, err
	}
	if keys == nil {
		keys = []*models.AppAuthKey{}
	}
	return keys, nil
}

func (s *Postgres) DeleteAppAuthKey(ctx context.Context, id string) error {
	return s.execOne(ctx, `DELETE FROM app_auth_keys WHERE id = $1`, id)
}
