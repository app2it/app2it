package store

import (
	"context"

	"github.com/appit-platform/appit/pkg/models"
)

func (s *MemStore) Ping(context.Context) (PoolStats, error) { return PoolStats{}, nil }

func (s *MemStore) BuildQueueSummary(context.Context) (BuildQueue, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var q BuildQueue
	for _, d := range s.deployments {
		switch {
		case d.Status == models.StatusQueued:
			q.Queued++
			if q.OldestQueued.IsZero() || d.CreatedAt.Before(q.OldestQueued) {
				q.OldestQueued = d.CreatedAt
			}
		case active(d):
			q.Building++
		}
	}
	return q, nil
}

func (s *MemStore) LatestRelease(context.Context) (*models.Deployment, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var best *models.Deployment
	for _, d := range s.deployments {
		if d.Status != models.StatusReady || d.FunctionARN == "" || d.CompletedAt == nil {
			continue
		}
		if p, ok := s.projects[d.ProjectID]; !ok || p.DeletedAt != nil {
			continue
		}
		if best == nil || d.CompletedAt.After(*best.CompletedAt) || (d.CompletedAt.Equal(*best.CompletedAt) && d.ID > best.ID) {
			best = d
		}
	}
	if best == nil {
		return nil, ErrNotFound
	}
	c := *best
	c.BuildLog = ""
	return &c, nil
}
