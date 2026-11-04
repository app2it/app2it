package store

import (
	"context"
	"strings"
	"time"

	"github.com/appit-platform/appit/pkg/models"
)

func (s *Postgres) Ping(ctx context.Context) (PoolStats, error) {
	if err := s.pool.Ping(ctx); err != nil {
		return PoolStats{}, err
	}
	st := s.pool.Stat()
	return PoolStats{InUse: st.AcquiredConns(), Max: st.MaxConns()}, nil
}

func (s *Postgres) BuildQueueSummary(ctx context.Context) (BuildQueue, error) {
	var q BuildQueue
	var oldest *time.Time
	err := s.pool.QueryRow(ctx, `SELECT
			count(*) FILTER (WHERE status = 'QUEUED'),
			count(*) FILTER (WHERE status IN ('BUILDING', 'DEPLOYING')),
			min(created_at) FILTER (WHERE status = 'QUEUED')
		FROM deployments WHERE status IN ('QUEUED', 'BUILDING', 'DEPLOYING')`).Scan(&q.Queued, &q.Building, &oldest)
	if err != nil {
		return BuildQueue{}, err
	}
	if oldest != nil {
		q.OldestQueued = oldest.UTC()
	}
	return q, nil
}

// deploymentColumnsNoLog reads an empty build_log so the (up to 1 MiB, TOASTed)
// value is never fetched.
var deploymentColumnsNoLog = strings.Replace(deploymentColumns, "build_log", "'' AS build_log", 1)

func (s *Postgres) LatestRelease(ctx context.Context) (*models.Deployment, error) {
	return scanDeployment(s.pool.QueryRow(ctx, `SELECT `+deploymentColumnsNoLog+` FROM deployments
		WHERE status = 'READY' AND function_arn <> '' AND completed_at IS NOT NULL
		AND project_id IN (SELECT id FROM projects WHERE deleted_at IS NULL)
		ORDER BY completed_at DESC, id DESC LIMIT 1`))
}
