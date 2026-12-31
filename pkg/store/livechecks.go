package store

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"

	"github.com/jackc/pgx/v5"

	"github.com/app2it/app2it/pkg/models"
)

func (s *Postgres) ListLiveReleases(ctx context.Context) ([]*models.LiveRelease, error) {
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT ON (p.slug) p.id, p.slug, p.root_dir, d.id, d.commit_sha
		FROM projects p JOIN deployments d ON d.project_id = p.id
		WHERE p.deleted_at IS NULL AND p.kind <> 'page' AND d.status = $1 AND d.target IN ('', $2) AND d.completed_at IS NOT NULL AND d.deployed_url <> ''
		ORDER BY p.slug, d.completed_at DESC, d.created_at DESC, d.id DESC`, models.StatusReady, models.TargetLive)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(row pgx.Row) (*models.LiveRelease, error) {
		var r models.LiveRelease
		err := row.Scan(&r.ProjectID, &r.Slug, &r.RootDir, &r.DeploymentID, &r.CommitSHA)
		return &r, err
	})
}

func (s *Postgres) ListLiveChecks(ctx context.Context) ([]*models.LiveCheck, error) {
	rows, err := s.pool.Query(ctx, `SELECT project_id, created_at, tried_at, tried_deployment_id, problem,
		checked_at, deployment_id, commit_sha, result, message, findings FROM live_checks ORDER BY project_id`)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(row pgx.Row) (*models.LiveCheck, error) {
		var c models.LiveCheck
		var findings []byte
		if err := row.Scan(&c.ProjectID, &c.CreatedAt, &c.TriedAt, &c.TriedDeploymentID, &c.Problem,
			&c.CheckedAt, &c.DeploymentID, &c.CommitSHA, &c.Result, &c.Message, &findings); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(findings, &c.Findings); err != nil {
			return nil, fmt.Errorf("decode live check of %s: %w", c.ProjectID, err)
		}
		c.CreatedAt, c.TriedAt, c.CheckedAt = c.CreatedAt.UTC(), c.TriedAt.UTC(), utcPtr(c.CheckedAt)
		return &c, nil
	})
}

func (s *Postgres) SaveLiveCheck(ctx context.Context, c *models.LiveCheck, evs []*models.AuditEvent) error {
	findings, err := json.Marshal(append([]models.LiveFinding{}, c.Findings...))
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The lock keeps a deletion, and so its cleanup, from passing this row.
		var id string
		if err := tx.QueryRow(ctx, `SELECT id FROM projects WHERE id = $1 AND deleted_at IS NULL FOR SHARE`, c.ProjectID).Scan(&id); err != nil {
			return mapErr(err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO live_checks (project_id, created_at, tried_at, tried_deployment_id, problem,
				checked_at, deployment_id, commit_sha, result, message, findings)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
			ON CONFLICT (project_id) DO UPDATE SET tried_at = EXCLUDED.tried_at, tried_deployment_id = EXCLUDED.tried_deployment_id,
				problem = EXCLUDED.problem, checked_at = EXCLUDED.checked_at, deployment_id = EXCLUDED.deployment_id,
				commit_sha = EXCLUDED.commit_sha, result = EXCLUDED.result, message = EXCLUDED.message, findings = EXCLUDED.findings`,
			c.ProjectID, timestamp(c.CreatedAt), timestamp(c.TriedAt), c.TriedDeploymentID, c.Problem,
			c.CheckedAt, c.DeploymentID, c.CommitSHA, c.Result, c.Message, findings); err != nil {
			return mapErr(err)
		}
		for _, ev := range evs {
			if err := appendAudit(ctx, tx, ev); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *MemStore) ListLiveReleases(_ context.Context) ([]*models.LiveRelease, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	latest := map[string]*models.Deployment{}
	for _, d := range s.deployments {
		if d.Status != models.StatusReady || !d.Live() || d.CompletedAt == nil || d.DeployedURL == "" {
			continue
		}
		if l := latest[d.ProjectID]; l == nil || d.CompletedAt.After(*l.CompletedAt) ||
			d.CompletedAt.Equal(*l.CompletedAt) && d.CreatedAt.After(l.CreatedAt) {
			latest[d.ProjectID] = d
		}
	}
	var out []*models.LiveRelease
	for id, d := range latest {
		if p := s.projects[id]; p != nil && p.DeletedAt == nil && !p.IsPage() {
			out = append(out, &models.LiveRelease{ProjectID: id, Slug: p.Slug, RootDir: p.RootDir, DeploymentID: d.ID, CommitSHA: d.CommitSHA})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out, nil
}

func (s *MemStore) ListLiveChecks(_ context.Context) ([]*models.LiveCheck, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*models.LiveCheck
	for _, c := range s.liveChecks {
		out = append(out, copyLiveCheck(c))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ProjectID < out[j].ProjectID })
	return out, nil
}

func (s *MemStore) SaveLiveCheck(_ context.Context, c *models.LiveCheck, evs []*models.AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p, ok := s.projects[c.ProjectID]; !ok || p.DeletedAt != nil {
		return ErrNotFound
	}
	for _, ev := range evs {
		if s.auditIDs[ev.ID] {
			return ErrAlreadyExists
		}
	}
	saved := copyLiveCheck(c)
	saved.CreatedAt, saved.TriedAt = timestamp(c.CreatedAt), timestamp(c.TriedAt)
	if old := s.liveChecks[c.ProjectID]; old != nil {
		saved.CreatedAt = old.CreatedAt
	}
	s.liveChecks[c.ProjectID] = saved
	for _, ev := range evs {
		if err := s.appendAudit(ev); err != nil {
			return err
		}
	}
	return nil
}

func copyLiveCheck(c *models.LiveCheck) *models.LiveCheck {
	out := *c
	out.Findings = slices.Clone(c.Findings)
	if c.CheckedAt != nil {
		t := timestamp(*c.CheckedAt)
		out.CheckedAt = &t
	}
	return &out
}
