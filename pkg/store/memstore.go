package store

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/appit-platform/appit/pkg/models"
)

// MemStore is a thread-safe, in-memory implementation of Store for testing and local dev.
// It follows the same contract as Postgres, which storetest verifies for both.
type MemStore struct {
	mu          sync.RWMutex
	users       map[string]*models.User
	emailToID   map[string]string
	tokens      map[string]*models.APIToken // id -> token
	hashToID    map[string]string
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
		users:       make(map[string]*models.User),
		emailToID:   make(map[string]string),
		tokens:      make(map[string]*models.APIToken),
		hashToID:    make(map[string]string),
		projects:    make(map[string]*models.Project),
		slugToID:    make(map[string]string),
		deployments: make(map[string]*models.Deployment),
		envVars:     make(map[string]map[string]*models.EnvVar),
		databases:   make(map[string]*models.DatabaseResource),
		domains:     make(map[string]*models.DomainMapping),
		hostToID:    make(map[string]string),
	}
}

// requireProject must be called with s.mu held.
func (s *MemStore) requireProject(id string) error {
	if _, ok := s.projects[id]; !ok {
		return ErrNotFound
	}
	return nil
}

func (s *MemStore) CreateUser(_ context.Context, u *models.User) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.users[u.ID]; exists {
		return ErrAlreadyExists
	}
	if _, exists := s.emailToID[u.Email]; exists {
		return ErrAlreadyExists
	}
	uCopy := *u
	uCopy.CreatedAt = timestamp(u.CreatedAt)
	s.users[u.ID] = &uCopy
	s.emailToID[u.Email] = u.ID
	return nil
}

func (s *MemStore) GetUserByID(_ context.Context, id string) (*models.User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	u, exists := s.users[id]
	if !exists {
		return nil, ErrNotFound
	}
	uCopy := *u
	return &uCopy, nil
}

func (s *MemStore) GetUserByEmail(_ context.Context, email string) (*models.User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	id, exists := s.emailToID[email]
	if !exists {
		return nil, ErrNotFound
	}
	uCopy := *s.users[id]
	return &uCopy, nil
}

func (s *MemStore) CountUsers(_ context.Context) (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.users), nil
}

func (s *MemStore) CreateAPIToken(_ context.Context, t *models.APIToken) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.users[t.UserID]; !exists {
		return ErrNotFound
	}
	if _, exists := s.tokens[t.ID]; exists {
		return ErrAlreadyExists
	}
	if _, exists := s.hashToID[t.TokenHash]; exists {
		return ErrAlreadyExists
	}
	tCopy := *t
	tCopy.CreatedAt = timestamp(t.CreatedAt)
	s.tokens[t.ID] = &tCopy
	s.hashToID[t.TokenHash] = t.ID
	return nil
}

func (s *MemStore) GetAPITokenByHash(_ context.Context, hash string) (*models.APIToken, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	id, exists := s.hashToID[hash]
	if !exists {
		return nil, ErrNotFound
	}
	tCopy := *s.tokens[id]
	return &tCopy, nil
}

// ListAPITokensByUser returns the user's tokens oldest first.
func (s *MemStore) ListAPITokensByUser(_ context.Context, userID string) ([]*models.APIToken, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var list []*models.APIToken
	for _, t := range s.tokens {
		if t.UserID == userID {
			tCopy := *t
			list = append(list, &tCopy)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if !list[i].CreatedAt.Equal(list[j].CreatedAt) {
			return list[i].CreatedAt.Before(list[j].CreatedAt)
		}
		return list[i].ID < list[j].ID
	})
	return list, nil
}

func (s *MemStore) TouchAPIToken(_ context.Context, id string, usedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	t, exists := s.tokens[id]
	if !exists {
		return ErrNotFound
	}
	used := timestamp(usedAt)
	t.LastUsedAt = &used
	return nil
}

func (s *MemStore) DeleteAPIToken(_ context.Context, userID, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	t, exists := s.tokens[id]
	if !exists || t.UserID != userID {
		return ErrNotFound
	}
	delete(s.hashToID, t.TokenHash)
	delete(s.tokens, id)
	return nil
}

func (s *MemStore) CreateProject(_ context.Context, p *models.Project) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if p.OwnerID != "" {
		if _, exists := s.users[p.OwnerID]; !exists {
			return ErrNotFound
		}
	}

	if _, exists := s.slugToID[p.Slug]; exists {
		return ErrAlreadyExists
	}
	if _, exists := s.projects[p.ID]; exists {
		return ErrAlreadyExists
	}

	pCopy := *p
	pCopy.CreatedAt = timestamp(p.CreatedAt)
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

// ListProjects returns projects oldest first.
func (s *MemStore) ListProjects(_ context.Context) ([]*models.Project, error) {
	return s.listProjects(func(*models.Project) bool { return true }), nil
}

// ListProjectsByOwner returns the owner's projects oldest first.
func (s *MemStore) ListProjectsByOwner(_ context.Context, ownerID string) ([]*models.Project, error) {
	return s.listProjects(func(p *models.Project) bool { return p.OwnerID == ownerID }), nil
}

func (s *MemStore) listProjects(keep func(*models.Project) bool) []*models.Project {
	s.mu.RLock()
	defer s.mu.RUnlock()

	list := make([]*models.Project, 0, len(s.projects))
	for _, p := range s.projects {
		if keep(p) {
			pCopy := *p
			list = append(list, &pCopy)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if !list[i].CreatedAt.Equal(list[j].CreatedAt) {
			return list[i].CreatedAt.Before(list[j].CreatedAt)
		}
		return list[i].ID < list[j].ID
	})
	return list
}

func (s *MemStore) UpdateProject(_ context.Context, p *models.Project) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	existing, exists := s.projects[p.ID]
	if !exists {
		return ErrNotFound
	}
	if p.OwnerID != "" {
		if _, exists := s.users[p.OwnerID]; !exists {
			return ErrNotFound
		}
	}
	if p.Slug != existing.Slug {
		if _, taken := s.slugToID[p.Slug]; taken {
			return ErrAlreadyExists
		}
		delete(s.slugToID, existing.Slug)
		s.slugToID[p.Slug] = p.ID
	}

	pCopy := *p
	pCopy.CreatedAt = existing.CreatedAt
	pCopy.UpdatedAt = now()

	s.projects[p.ID] = &pCopy
	return nil
}

// DeleteProject removes the project and everything that belongs to it.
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
	for depID, d := range s.deployments {
		if d.ProjectID == id {
			delete(s.deployments, depID)
		}
	}
	for dmID, dm := range s.domains {
		if dm.ProjectID == id {
			delete(s.hostToID, dm.Hostname)
			delete(s.domains, dmID)
		}
	}
	return nil
}

func (s *MemStore) CreateDeployment(_ context.Context, d *models.Deployment) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.requireProject(d.ProjectID); err != nil {
		return err
	}
	if _, exists := s.deployments[d.ID]; exists {
		return ErrAlreadyExists
	}
	dCopy := *d
	dCopy.CreatedAt = timestamp(d.CreatedAt)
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

// ListDeploymentsByProject returns the project's deployments newest first.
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
	sort.Slice(list, func(i, j int) bool {
		if !list[i].CreatedAt.Equal(list[j].CreatedAt) {
			return list[i].CreatedAt.After(list[j].CreatedAt)
		}
		return list[i].ID > list[j].ID
	})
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
	if status.Terminal() {
		t := now()
		d.CompletedAt = &t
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
	t := now()
	d.CompletedAt = &t
	return nil
}

func (s *MemStore) ClaimNextDeployment(_ context.Context) (*models.Deployment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Group active deployments by project.
	building := make(map[string]bool)
	queued := make(map[string][]*models.Deployment)
	for _, d := range s.deployments {
		switch d.Status {
		case models.StatusBuilding, models.StatusDeploying:
			building[d.ProjectID] = true
		case models.StatusQueued:
			queued[d.ProjectID] = append(queued[d.ProjectID], d)
		}
	}

	// Serve projects in order of their oldest waiting deployment.
	var projects []string
	for pid, ds := range queued {
		if building[pid] {
			continue
		}
		sort.Slice(ds, func(i, j int) bool { return deploymentBefore(ds[i], ds[j]) })
		projects = append(projects, pid)
	}
	sort.Slice(projects, func(i, j int) bool {
		return deploymentBefore(queued[projects[i]][0], queued[projects[j]][0])
	})
	if len(projects) == 0 {
		return nil, ErrNotFound
	}

	ds := queued[projects[0]]
	t := now()
	for i, d := range ds {
		if d.Trigger == models.TriggerPush && i < len(ds)-1 {
			d.Status = models.StatusSkipped
			d.ErrorMessage = "superseded by " + ds[len(ds)-1].ID
			d.CompletedAt = &t
			continue
		}
		d.Status = models.StatusBuilding
		d.StartedAt = &t
		dCopy := *d
		return &dCopy, nil
	}
	panic("unreachable: the newest queued deployment is never skipped")
}

// deploymentBefore orders deployments oldest first, ties broken by ID.
func deploymentBefore(a, b *models.Deployment) bool {
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.Before(b.CreatedAt)
	}
	return a.ID < b.ID
}

func (s *MemStore) FinishBuild(_ context.Context, id string, r models.BuildResult) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	d, exists := s.deployments[id]
	if !exists || d.Status != models.StatusBuilding {
		return ErrNotFound
	}
	d.Status = r.Status
	d.BuildLog = r.Log
	d.S3ArtifactKey = r.ArtifactKey
	d.ArtifactVersion = r.ArtifactVersion
	d.ErrorMessage = r.Error
	if r.Status.Terminal() {
		t := now()
		d.CompletedAt = &t
	}
	return nil
}

func (s *MemStore) FinishDeploy(_ context.Context, id string, o models.DeployOutcome) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	d, exists := s.deployments[id]
	if !exists || d.Status != models.StatusDeploying {
		return ErrNotFound
	}
	d.Status = o.Status
	d.FunctionARN = o.FunctionARN
	d.DeployedURL = o.URL
	d.BuildLog = o.Log
	d.ErrorMessage = o.Error
	t := now()
	d.CompletedAt = &t
	return nil
}

func (s *MemStore) FailStaleBuilds(_ context.Context, cutoff time.Time, errMsg string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	n := 0
	t := now()
	for _, d := range s.deployments {
		active := d.Status == models.StatusBuilding || d.Status == models.StatusDeploying
		if active && d.StartedAt != nil && d.StartedAt.Before(cutoff) {
			d.Status = models.StatusFailed
			d.ErrorMessage = errMsg
			d.CompletedAt = &t
			n++
		}
	}
	return n, nil
}

func (s *MemStore) SetEnvVar(_ context.Context, ev *models.EnvVar) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.requireProject(ev.ProjectID); err != nil {
		return err
	}
	if _, ok := s.envVars[ev.ProjectID]; !ok {
		s.envVars[ev.ProjectID] = make(map[string]*models.EnvVar)
	}
	evCopy := *ev
	s.envVars[ev.ProjectID][ev.Key] = &evCopy
	return nil
}

// GetEnvVarsByProject returns the project's variables sorted by key.
func (s *MemStore) GetEnvVarsByProject(_ context.Context, projectID string) ([]*models.EnvVar, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var list []*models.EnvVar
	for _, ev := range s.envVars[projectID] {
		evCopy := *ev
		list = append(list, &evCopy)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Key < list[j].Key })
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

	if err := s.requireProject(db.ProjectID); err != nil {
		return err
	}
	dbCopy := *db
	dbCopy.CreatedAt = timestamp(db.CreatedAt)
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

	if err := s.requireProject(dm.ProjectID); err != nil {
		return err
	}
	if _, exists := s.hostToID[dm.Hostname]; exists {
		return ErrAlreadyExists
	}
	if _, exists := s.domains[dm.ID]; exists {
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

// ListDomainMappingsByProject returns the project's domains sorted by hostname.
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
	sort.Slice(list, func(i, j int) bool { return list[i].Hostname < list[j].Hostname })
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
