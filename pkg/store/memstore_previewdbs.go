package store

import (
	"context"
	"sort"

	"github.com/app2it/app2it/pkg/models"
)

func (s *MemStore) SavePreviewDatabase(_ context.Context, db *models.DatabaseResource) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.requireProject(db.ProjectID); err != nil {
		return err
	}
	c := *db
	c.CreatedAt = timestamp(db.CreatedAt)
	s.previewDBs[[2]string{db.ProjectID, db.Branch}] = &c
	return nil
}

func (s *MemStore) GetPreviewDatabase(_ context.Context, projectID, branch string) (*models.DatabaseResource, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	db, ok := s.previewDBs[[2]string{projectID, branch}]
	if !ok {
		return nil, ErrNotFound
	}
	c := *db
	return &c, nil
}

func (s *MemStore) ListPreviewDatabases(_ context.Context, projectID string) ([]*models.DatabaseResource, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*models.DatabaseResource
	for k, db := range s.previewDBs {
		if k[0] == projectID {
			c := *db
			c.ConnectionURL = ""
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Branch < out[j].Branch })
	return out, nil
}

func (s *MemStore) DeletePreviewDatabase(_ context.Context, projectID, branch string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.previewDBs, [2]string{projectID, branch})
	return nil
}

// deletePreviewDBs forgets a project's preview databases; the caller holds s.mu.
func (s *MemStore) deletePreviewDBs(projectID string) {
	for k := range s.previewDBs {
		if k[0] == projectID {
			delete(s.previewDBs, k)
		}
	}
}
