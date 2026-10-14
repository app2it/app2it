package store

import (
	"context"
	"sync"
	"time"

	"github.com/appit-platform/appit/pkg/models"
)

// MemStore is a thread-safe, in-memory implementation of Store for testing and local dev.
type MemStore struct {
	mu          sync.RWMutex
	projects    map[string]*models.Project
	slugToID    map[string]string
	deployments map[string]*models.Deployment
	envVars     map[string]map[string]*models.EnvVar // projectID -> key -> EnvVar
	databases   map[string]*models.DatabaseResource  // projectID -> DatabaseResource
	domains     map[string]*models.DomainMapping     // id -> DomainMapping
	hostToID    map[string]string
}

// NewMemStore returns a new initialized MemStore.
func NewMemStore() *MemStore {
	return &MemStore{
		projects:    make(map[string]*models.Project),
		slugToID:    make(map[string]string),
		deployments: make(map[string]*models.Deployment),
		envVars:     make(map[string]map[string]*models.EnvVar),
		databases:   make(map[string]*models.DatabaseResource),
		domains:     make(map[string]*models.DomainMapping),
		hostToID:    make(map[string]string),
	}
}

func (s *MemStore) CreateProject(_ context.Context, p *models.Project) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.slugToID[p.Slug]; exists {
		return ErrAlreadyExists
	}
	if _, exists := s.projects[p.ID]; exists {
		return ErrAlreadyExists
	}

	pCopy := *p
	if pCopy.CreatedAt.IsZero() {
		pCopy.CreatedAt = time.Now().UTC()
	}
	pCopy.UpdatedAt = pCopy.CreatedAt

	s.projects[p.ID] = &pCopy
	s.slugToID[p.Slug] = p.ID
	return nil
}

func (s *MemStore) GetProjectByID(_ context.Context, id string) (*models.Project, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	p, exists := s.projects[id]
	if !exists {
		return nil, ErrNotFound
	}
	pCopy := *p
	return &pCopy, nil
}

func (s *MemStore) GetProjectBySlug(_ context.Context, slug string) (*models.Project, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	id, exists := s.slugToID[slug]
	if !exists {
		return nil, ErrNotFound
	}
	pCopy := *s.projects[id]
	return &pCopy, nil
}

func (s *MemStore) ListProjects(_ context.Context) ([]*models.Project, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	list := make([]*models.Project, 0, len(s.projects))
	for _, p := range s.projects {
		pCopy := *p
		list = append(list, &pCopy)
	}
	return list, nil
}

func (s *MemStore) UpdateProject(_ context.Context, p *models.Project) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	existing, exists := s.projects[p.ID]
	if !exists {
		return ErrNotFound
	}

	pCopy := *p
	pCopy.CreatedAt = existing.CreatedAt
	pCopy.UpdatedAt = time.Now().UTC()

	s.projects[p.ID] = &pCopy
	return nil
}

func (s *MemStore) DeleteProject(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	p, exists := s.projects[id]
	if !exists {
		return ErrNotFound
	}

	delete(s.slugToID, p.Slug)
	delete(s.projects, id)
	delete(s.envVars, id)
	delete(s.databases, id)
	return nil
}

func (s *MemStore) CreateDeployment(_ context.Context, d *models.Deployment) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	dCopy := *d
	if dCopy.CreatedAt.IsZero() {
		dCopy.CreatedAt = time.Now().UTC()
	}
	s.deployments[d.ID] = &dCopy
	return nil
}

func (s *MemStore) GetDeploymentByID(_ context.Context, id string) (*models.Deployment, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	d, exists := s.deployments[id]
	if !exists {
		return nil, ErrNotFound
	}
	dCopy := *d
	return &dCopy, nil
}

func (s *MemStore) ListDeploymentsByProject(_ context.Context, projectID string) ([]*models.Deployment, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var list []*models.Deployment
	for _, d := range s.deployments {
		if d.ProjectID == projectID {
			dCopy := *d
			list = append(list, &dCopy)
		}
	}
	return list, nil
}

func (s *MemStore) UpdateDeploymentStatus(_ context.Context, id string, status models.DeploymentStatus, errMsg string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	d, exists := s.deployments[id]
	if !exists {
		return ErrNotFound
	}
	d.Status = status
	d.ErrorMessage = errMsg
	if status == models.StatusFailed {
		now := time.Now().UTC()
		d.CompletedAt = &now
	}
	return nil
}

func (s *MemStore) UpdateDeploymentSuccess(_ context.Context, id, functionARN, deployedURL string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	d, exists := s.deployments[id]
	if !exists {
		return ErrNotFound
	}
	d.Status = models.StatusReady
	d.FunctionARN = functionARN
	d.DeployedURL = deployedURL
	now := time.Now().UTC()
	d.CompletedAt = &now
	return nil
}

func (s *MemStore) SetEnvVar(_ context.Context, ev *models.EnvVar) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.envVars[ev.ProjectID]; !ok {
		s.envVars[ev.ProjectID] = make(map[string]*models.EnvVar)
	}
	evCopy := *ev
	s.envVars[ev.ProjectID][ev.Key] = &evCopy
	return nil
}

func (s *MemStore) GetEnvVarsByProject(_ context.Context, projectID string) ([]*models.EnvVar, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var list []*models.EnvVar
	if vars, ok := s.envVars[projectID]; ok {
		for _, ev := range vars {
			evCopy := *ev
			list = append(list, &evCopy)
		}
	}
	return list, nil
}

func (s *MemStore) DeleteEnvVar(_ context.Context, projectID, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if vars, ok := s.envVars[projectID]; ok {
		delete(vars, key)
	}
	return nil
}

func (s *MemStore) SaveDatabaseResource(_ context.Context, db *models.DatabaseResource) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	dbCopy := *db
	if dbCopy.CreatedAt.IsZero() {
		dbCopy.CreatedAt = time.Now().UTC()
	}
	s.databases[db.ProjectID] = &dbCopy
	return nil
}

func (s *MemStore) GetDatabaseResourceByProject(_ context.Context, projectID string) (*models.DatabaseResource, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	db, exists := s.databases[projectID]
	if !exists {
		return nil, ErrNotFound
	}
	dbCopy := *db
	return &dbCopy, nil
}

func (s *MemStore) DeleteDatabaseResource(_ context.Context, projectID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	delete(s.databases, projectID)
	return nil
}

func (s *MemStore) CreateDomainMapping(_ context.Context, dm *models.DomainMapping) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.hostToID[dm.Hostname]; exists {
		return ErrAlreadyExists
	}
	dmCopy := *dm
	s.domains[dm.ID] = &dmCopy
	s.hostToID[dm.Hostname] = dm.ID
	return nil
}

func (s *MemStore) GetDomainMappingByHostname(_ context.Context, hostname string) (*models.DomainMapping, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	id, exists := s.hostToID[hostname]
	if !exists {
		return nil, ErrNotFound
	}
	dmCopy := *s.domains[id]
	return &dmCopy, nil
}

func (s *MemStore) ListDomainMappingsByProject(_ context.Context, projectID string) ([]*models.DomainMapping, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var list []*models.DomainMapping
	for _, dm := range s.domains {
		if dm.ProjectID == projectID {
			dmCopy := *dm
			list = append(list, &dmCopy)
		}
	}
	return list, nil
}

func (s *MemStore) DeleteDomainMapping(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	dm, exists := s.domains[id]
	if !exists {
		return ErrNotFound
	}
	delete(s.hostToID, dm.Hostname)
	delete(s.domains, id)
	return nil
}

func (s *MemStore) Close() error {
	return nil
}
