package store

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/app2it/app2it/pkg/models"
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
	envVars     map[string]map[string]*models.EnvVar   // projectID -> key -> EnvVar
	databases   map[string]*models.DatabaseResource    // projectID -> DatabaseResource
	previewDBs  map[[2]string]*models.DatabaseResource // projectID, branch
	audit       []*models.AuditEvent                   // ascending Seq
	ssoData     *ssoState
	scimData    *scimState
	orgData     *orgState
	quotaData   *quotaState
	appAuthData *appAuthState
	auditIDs    map[string]bool
	previews    map[string]map[string]*models.Preview // projectID -> branch -> Preview
	jobs        map[string]map[string]models.Job      // projectID -> name -> Job
	jobRuns     []*models.JobRun
	taskRuns    []*models.TaskRun
	appVisits   map[visitKey]struct{}
	liveChecks  map[string]*models.LiveCheck // projectID -> LiveCheck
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
		previewDBs:  make(map[[2]string]*models.DatabaseResource),
		auditIDs:    make(map[string]bool),
		previews:    make(map[string]map[string]*models.Preview),
		jobs:        make(map[string]map[string]models.Job),
		liveChecks:  make(map[string]*models.LiveCheck),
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
	if !u.IsService {
		s.org().members[models.DefaultOrgID][u.ID] = models.OrgRoleMember
	}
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

	if u, exists := s.users[t.UserID]; !exists || u.DeletedAt != nil {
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
	tCopy.ExpiresAt = truncPtr(t.ExpiresAt)
	tCopy.ScopeProjects = append([]string(nil), t.ScopeProjects...)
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
	return s.listTokens(func(t *models.APIToken) bool { return t.UserID == userID })
}

// ListAPITokens returns everyone's tokens oldest first.
func (s *MemStore) ListAPITokens(context.Context) ([]*models.APIToken, error) {
	return s.listTokens(func(*models.APIToken) bool { return true })
}

func (s *MemStore) listTokens(match func(*models.APIToken) bool) ([]*models.APIToken, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var list []*models.APIToken
	for _, t := range s.tokens {
		if match(t) {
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
	for _, old := range s.projects {
		if old.DeletedAt != nil && old.CleanedAt == nil && old.DeletedSlug == p.Slug {
			return ErrNameInCleanup
		}
	}

	pCopy := *p
	pCopy.OrgID = projectOrg(p)
	if _, ok := s.org().orgs[pCopy.OrgID]; !ok {
		return ErrNotFound
	}
	if err := s.admitProject(pCopy.OrgID, p.OwnerID, "", p.Kind, true); err != nil {
		return err
	}
	if pCopy.Kind == "" {
		pCopy.Kind = models.KindApp
	}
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

	p, ok := s.liveProject(s.slugToID[slug])
	if !ok {
		return nil, ErrNotFound
	}
	pCopy := *p
	return &pCopy, nil
}

// ListProjects returns projects oldest first.
func (s *MemStore) ListProjects(_ context.Context) ([]*models.Project, error) {
	return s.listProjects(func(p *models.Project) bool { return p.DeletedAt == nil }), nil
}

// ListProjectsByOwner returns the owner's projects oldest first.
func (s *MemStore) ListProjectsByOwner(_ context.Context, ownerID string) ([]*models.Project, error) {
	return s.listProjects(func(p *models.Project) bool { return p.OwnerID == ownerID && p.DeletedAt == nil }), nil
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
	s.deletePreviewDBs(id)
	delete(s.previews, id)
	delete(s.jobs, id)
	delete(s.liveChecks, id)
	s.deleteAppVisits(id)
	kept := s.jobRuns[:0]
	for _, r := range s.jobRuns {
		if r.ProjectID != id {
			kept = append(kept, r)
		}
	}
	s.jobRuns = kept
	s.taskRuns = slices.DeleteFunc(s.taskRuns, func(r *models.TaskRun) bool { return r.ProjectID == id })
	for depID, d := range s.deployments {
		if d.ProjectID == id {
			delete(s.deployments, depID)
		}
	}
	return nil
}

func (s *MemStore) CreateDeployment(_ context.Context, d *models.Deployment) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	p, ok := s.liveProject(d.ProjectID)
	if !ok {
		return ErrNotFound
	}
	if p.Disabled != nil {
		return ErrDisabled
	}
	if _, exists := s.deployments[d.ID]; exists {
		return ErrAlreadyExists
	}
	dCopy := *d
	dCopy.CreatedAt = timestamp(d.CreatedAt)
	s.deployments[d.ID] = &dCopy
	return nil
}

func (s *MemStore) QueueRollback(_ context.Context, d *models.Deployment, ev *models.AuditEvent) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	p, ok := s.liveProject(d.ProjectID)
	if !ok {
		return false, ErrNotFound
	}
	if p.Disabled != nil {
		return false, ErrDisabled
	}
	if _, exists := s.deployments[d.ID]; exists {
		return false, ErrAlreadyExists
	}
	if s.auditIDs[ev.ID] {
		return false, ErrAlreadyExists
	}
	paused := !p.ManualDeploy
	if paused {
		p.ManualDeploy = true
		p.UpdatedAt = now()
	}
	dCopy := *d
	dCopy.CreatedAt = timestamp(d.CreatedAt)
	s.deployments[d.ID] = &dCopy
	setDetail(ev, "auto_deploy_paused", strconv.FormatBool(paused))
	return paused, s.appendAudit(ev)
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

	// Active builds per project, lane and organization.
	perProject := map[string]int{}
	perOrg := map[string]int{}
	busyLanes := map[string]map[string]bool{}
	queued := make(map[string][]*models.Deployment)
	for _, d := range s.deployments {
		switch {
		case active(d):
			perProject[d.ProjectID]++
			if p, ok := s.projects[d.ProjectID]; ok {
				perOrg[projectOrg(p)]++
			}
			if busyLanes[d.ProjectID] == nil {
				busyLanes[d.ProjectID] = map[string]bool{}
			}
			busyLanes[d.ProjectID][models.DeploymentLane(d)] = true
		case d.Status == models.StatusQueued:
			queued[d.ProjectID] = append(queued[d.ProjectID], d)
		}
	}

	// Serve projects in order of their oldest waiting deployment.
	var projects []string
	for pid, ds := range queued {
		sort.Slice(ds, func(i, j int) bool { return deploymentBefore(ds[i], ds[j]) })
		projects = append(projects, pid)
	}
	sort.Slice(projects, func(i, j int) bool {
		return deploymentBefore(queued[projects[i]][0], queued[projects[j]][0])
	})

	defaults := s.quota().defaults
	t := now()
	for _, pid := range projects {
		orgID := models.DefaultOrgID
		if p, ok := s.projects[pid]; ok {
			orgID = projectOrg(p)
		}
		q := s.orgQuota(orgID)
		if !models.AtMost(perProject[pid], q.Effective(defaults, models.QuotaProjectBuilds)) ||
			!models.AtMost(perOrg[orgID], q.Effective(defaults, models.QuotaOrgBuilds)) {
			continue // waits for capacity; other projects and organizations may run
		}
		ds := queued[pid]
		for i, d := range ds {
			if newer := supersededBy(ds, i); newer != "" {
				d.Status = models.StatusSkipped
				d.ErrorMessage = "superseded by " + newer
				d.CompletedAt = &t
				continue
			}
			if busyLanes[pid][models.DeploymentLane(d)] {
				continue
			}
			d.Status = models.StatusBuilding
			d.StartedAt = &t
			dCopy := *d
			return &dCopy, nil
		}
	}
	return nil, ErrNotFound
}

// supersededBy returns the newest queued deployment of the same branch that
// replaces queued[i] (oldest first), or "" when it must run. Only pushes are
// replaced: an explicit deploy, rollback or promote always runs.
func supersededBy(queued []*models.Deployment, i int) string {
	if queued[i].Trigger != models.TriggerPush {
		return ""
	}
	newer := ""
	for _, d := range queued[i+1:] {
		if d.Branch == queued[i].Branch {
			newer = d.ID
		}
	}
	return newer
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
	d.Entry = r.Entry
	d.Runtime = r.Runtime
	d.Jobs = append([]models.Job(nil), r.Jobs...)
	d.DeclaredTasks = append([]models.Task(nil), r.Tasks...)
	d.Checks = append([]models.CheckResult(nil), r.Checks...)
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
	d.RevisionID = o.RevisionID
	d.ColdResponseMS, d.WarmResponseMS = o.ColdResponseMS, o.WarmResponseMS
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
	if evCopy.Target == "" {
		evCopy.Target = models.EnvForBoth
	}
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

func (s *MemStore) Close() error {
	return nil
}

func (s *MemStore) ReconcileDeploymentURLs(_ context.Context, projectID, url string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, deployment := range s.deployments {
		if deployment.ProjectID == projectID && deployment.Status == models.StatusReady && deployment.FunctionARN != "" {
			deployment.DeployedURL = url
		}
	}
	return nil
}

func (s *MemStore) TouchPreview(_ context.Context, projectID, slug, branch string, at time.Time) (*models.Preview, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.projects[projectID]; !ok {
		return nil, ErrNotFound
	}
	if p, ok := s.previews[projectID][branch]; ok {
		p.LastPushAt, p.RemoveRequested = timestamp(at), false
		c := *p
		return &c, nil
	}
	label := models.PreviewLabel(slug, branch, false)
	if s.labelTaken(label) {
		label = models.PreviewLabel(slug, branch, true)
	}
	p := &models.Preview{ProjectID: projectID, Branch: branch, Label: label, Endpoint: models.PreviewEndpoint(branch),
		LastPushAt: timestamp(at), CreatedAt: timestamp(at)}
	if s.previews[projectID] == nil {
		s.previews[projectID] = map[string]*models.Preview{}
	}
	s.previews[projectID][branch] = p
	c := *p
	return &c, nil
}

func (s *MemStore) labelTaken(label string) bool {
	if _, ok := s.slugToID[label]; ok {
		return true
	}
	for _, branches := range s.previews {
		for _, p := range branches {
			if p.Label == label {
				return true
			}
		}
	}
	return false
}

func (s *MemStore) GetPreview(_ context.Context, projectID, branch string) (*models.Preview, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.previews[projectID][branch]
	if !ok {
		return nil, ErrNotFound
	}
	c := *p
	return &c, nil
}

func (s *MemStore) ListPreviews(_ context.Context, projectID string) ([]*models.Preview, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return sortedPreviews(s.previews[projectID], func(*models.Preview) bool { return true }), nil
}

func sortedPreviews(branches map[string]*models.Preview, keep func(*models.Preview) bool) []*models.Preview {
	var out []*models.Preview
	for _, p := range branches {
		if keep(p) {
			c := *p
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Branch < out[j].Branch })
	return out
}

func (s *MemStore) SetPreviewDeployment(_ context.Context, projectID, branch, deploymentID, commitSHA, url, database string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.previews[projectID][branch]
	if !ok {
		return ErrNotFound
	}
	p.DeploymentID, p.CommitSHA, p.URL, p.Database = deploymentID, commitSHA, url, database
	return nil
}

func (s *MemStore) RequestPreviewRemoval(_ context.Context, projectID, branch string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.previews[projectID][branch]
	if !ok {
		return ErrNotFound
	}
	p.RemoveRequested = true
	return nil
}

func (s *MemStore) ListExpiredPreviews(_ context.Context, idleBefore time.Time) ([]*models.Preview, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var ids []string
	for id := range s.previews {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var out []*models.Preview
	for _, id := range ids {
		out = append(out, sortedPreviews(s.previews[id], func(p *models.Preview) bool {
			return p.RemoveRequested || p.LastPushAt.Before(idleBefore)
		})...)
	}
	return out, nil
}

func (s *MemStore) DeletePreview(_ context.Context, projectID, branch string, idleBefore time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.previews[projectID][branch]
	if !ok || !p.RemoveRequested && !p.LastPushAt.Before(idleBefore) {
		return ErrNotFound
	}
	delete(s.previews[projectID], branch)
	return nil
}

func (s *MemStore) SetJobs(_ context.Context, projectID string, jobs []models.Job) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.projects[projectID]; !ok {
		return ErrNotFound
	}
	old := s.jobs[projectID]
	next := make(map[string]models.Job, len(jobs))
	for _, j := range jobs {
		j.ProjectID, j.NextRun = projectID, timestamp(j.NextRun)
		if prev, ok := old[j.Name]; ok && prev.Schedule == j.Schedule {
			j.NextRun = prev.NextRun
		}
		next[j.Name] = j
	}
	s.jobs[projectID] = next
	return nil
}

func (s *MemStore) ListJobs(_ context.Context, projectID string) ([]models.Job, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []models.Job
	for _, j := range s.jobs[projectID] {
		out = append(out, j)
	}
	sort.Slice(out, func(i, k int) bool { return out[i].Name < out[k].Name })
	return out, nil
}

func (s *MemStore) ListDueJobs(_ context.Context, now time.Time) ([]models.Job, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []models.Job
	for _, byName := range s.jobs {
		for _, j := range byName {
			if !j.NextRun.After(now) {
				out = append(out, j)
			}
		}
	}
	sort.Slice(out, func(i, k int) bool {
		if !out[i].NextRun.Equal(out[k].NextRun) {
			return out[i].NextRun.Before(out[k].NextRun)
		}
		return out[i].ProjectID+"/"+out[i].Name < out[k].ProjectID+"/"+out[k].Name
	})
	return out, nil
}

func (s *MemStore) ClaimJob(_ context.Context, projectID, name string, due, next time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[projectID][name]
	if !ok || !j.NextRun.Equal(due) {
		return false, nil
	}
	j.NextRun = timestamp(next)
	s.jobs[projectID][name] = j
	return true, nil
}

func (s *MemStore) CreateJobRun(_ context.Context, r *models.JobRun) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.projects[r.ProjectID]; !ok {
		return ErrNotFound
	}
	for _, existing := range s.jobRuns {
		if existing.ID == r.ID {
			return ErrAlreadyExists
		}
	}
	c := *r
	c.StartedAt = timestamp(r.StartedAt)
	s.jobRuns = append(s.jobRuns, &c)
	return nil
}

func (s *MemStore) FinishJobRun(_ context.Context, id string, finished time.Time, status int, errMsg string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.jobRuns {
		if r.ID == id && r.FinishedAt == nil {
			f := timestamp(finished)
			r.FinishedAt, r.HTTPStatus, r.Error = &f, status, errMsg
			return nil
		}
	}
	return ErrNotFound
}

func (s *MemStore) InterruptJobRuns(_ context.Context, at time.Time, errMsg string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, r := range s.jobRuns {
		if f := timestamp(at); r.FinishedAt == nil && r.StartedAt.Before(f) {
			r.FinishedAt, r.Error = &f, errMsg
			n++
		}
	}
	return n, nil
}

func (s *MemStore) CreateTaskRun(_ context.Context, r *models.TaskRun) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.projects[r.ProjectID]; !ok {
		return ErrNotFound
	}
	if slices.ContainsFunc(s.taskRuns, func(e *models.TaskRun) bool { return e.ID == r.ID }) {
		return ErrAlreadyExists
	}
	c := *r
	c.StartedAt = timestamp(r.StartedAt)
	s.taskRuns = append(s.taskRuns, &c)
	return nil
}

func (s *MemStore) FinishTaskRun(_ context.Context, id string, finished time.Time, status int, errMsg, output string, dropped int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.taskRuns {
		if r.ID == id && r.FinishedAt == nil {
			f := timestamp(finished)
			r.FinishedAt, r.HTTPStatus, r.Error, r.Output, r.OutputDropped = &f, status, errMsg, output, dropped
			return nil
		}
	}
	return ErrNotFound
}

func (s *MemStore) SaveTaskOutput(_ context.Context, id, output string, dropped int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.taskRuns {
		if r.ID == id && r.FinishedAt == nil {
			r.Output, r.OutputDropped = output, dropped
			return nil
		}
	}
	return ErrNotFound
}

func (s *MemStore) ListManualTaskRuns(_ context.Context, projectID, task string, limit int) ([]*models.TaskRun, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*models.TaskRun
	for _, r := range s.taskRuns {
		if r.ProjectID == projectID && r.Trigger == models.TaskTriggerManual && (task == "" || r.Task == task) {
			c := *r
			out = append(out, &c)
		}
	}
	slices.SortFunc(out, func(a, b *models.TaskRun) int {
		return cmp.Or(b.StartedAt.Compare(a.StartedAt), cmp.Compare(b.ID, a.ID))
	})
	return out[:min(limit, len(out))], nil
}

func (s *MemStore) GetTaskRun(_ context.Context, projectID, id string) (*models.TaskRun, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, r := range s.taskRuns {
		if r.ProjectID == projectID && r.ID == id {
			c := *r
			return &c, nil
		}
	}
	return nil, ErrNotFound
}

func (s *MemStore) InterruptTaskRuns(_ context.Context, at time.Time, errMsg string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, r := range s.taskRuns {
		if f := timestamp(at); r.FinishedAt == nil && r.StartedAt.Before(f) {
			r.FinishedAt, r.Error = &f, errMsg
			n++
		}
	}
	return n, nil
}

func (s *MemStore) ListTaskRuns(_ context.Context, projectID string, deploymentIDs []string) ([]*models.TaskRun, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*models.TaskRun
	for _, r := range s.taskRuns {
		if r.ProjectID == projectID && slices.Contains(deploymentIDs, r.DeploymentID) && r.Trigger == models.TaskTriggerDeploy {
			c := *r
			out = append(out, &c)
		}
	}
	slices.SortFunc(out, func(a, b *models.TaskRun) int {
		return cmp.Or(a.StartedAt.Compare(b.StartedAt), cmp.Compare(a.ID, b.ID))
	})
	return out, nil
}

func (s *MemStore) ListJobRuns(_ context.Context, projectID, job string, limit int) ([]*models.JobRun, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*models.JobRun
	for _, r := range s.jobRuns {
		if r.ProjectID == projectID && (job == "" || r.Job == job) {
			c := *r
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, k int) bool {
		if !out[i].StartedAt.Equal(out[k].StartedAt) {
			return out[i].StartedAt.After(out[k].StartedAt)
		}
		return out[i].ID > out[k].ID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *MemStore) SoftDeleteProject(_ context.Context, id, deletedBy, reason string, byAdmin bool, ev *models.AuditEvent) (*models.Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.projects[id]
	if !ok || p.DeletedAt != nil {
		return nil, ErrNotFound
	}
	if p.Disabled != nil && p.Disabled.ByAdmin && !byAdmin {
		return nil, ErrDisabledByAdmin
	}
	if _, has := s.databases[id]; has {
		return nil, ErrHasDatabase
	}
	if ev != nil && s.auditIDs[ev.ID] {
		return nil, ErrAlreadyExists
	}
	t := now()
	tomb := models.TombstoneSlug(p.Slug, p.ID)
	delete(s.slugToID, p.Slug)
	s.slugToID[tomb] = id
	p.DeletedSlug, p.Slug, p.DeletedAt, p.DeletedBy, p.DeleteReason, p.GitHubRepo, p.UpdatedAt = p.Slug, tomb, &t, deletedBy, reason, "", t
	for _, d := range s.deployments {
		if d.ProjectID == id && d.Status == models.StatusQueued {
			d.Status, d.ErrorMessage, d.CompletedAt = models.StatusFailed, "project deleted", &t
		}
	}
	delete(s.jobs, id) // its jobs stop at once, not after teardown
	c := *p
	if ev == nil {
		return &c, nil
	}
	setDetail(ev, "slug", p.DeletedSlug)
	return &c, s.appendAudit(ev)
}

func (s *MemStore) ListDeletedProjects(_ context.Context) ([]*models.Project, error) {
	list := s.listProjects(func(p *models.Project) bool { return p.DeletedAt != nil && p.CleanedAt == nil })
	sort.SliceStable(list, func(i, j int) bool { return list[i].DeletedAt.Before(*list[j].DeletedAt) })
	return list, nil
}

func (s *MemStore) ListAllDeletedProjects(_ context.Context) ([]*models.Project, error) {
	list := s.listProjects(func(p *models.Project) bool { return p.DeletedAt != nil })
	sort.SliceStable(list, func(i, j int) bool { return list[i].DeletedAt.After(*list[j].DeletedAt) })
	return list, nil
}

func (s *MemStore) PurgeProjectData(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.projects[id]
	if !ok {
		return ErrNotFound
	}
	if p.DeletedAt == nil {
		return errors.New("refusing to purge a project that is not deleted")
	}
	delete(s.envVars, id)
	delete(s.previews, id)
	s.deletePreviewDBs(id)
	delete(s.jobs, id)
	delete(s.liveChecks, id)
	if s.orgData != nil {
		delete(s.orgData.grants, id)
	}
	auth := s.appAuth()
	delete(auth.protected, id)
	delete(auth.grants, id)
	for reqID, r := range auth.requests {
		if r.ProjectID == id {
			delete(auth.requests, reqID)
		}
	}
	t := now()
	p.CleanedAt = &t
	return nil
}
