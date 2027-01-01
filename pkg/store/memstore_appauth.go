package store

import (
	"context"
	"sort"
	"time"

	"github.com/app2it/app2it/pkg/models"
)

// appAuthState holds MemStore's app2it-managed authentication records; it is
// guarded by MemStore.mu.
type appAuthState struct {
	protected map[string]bool                   // project ID ->
	grants    map[string][]*models.AppGrant     // project ID ->
	requests  map[string]*models.AppAuthRequest // ID ->
	signins   map[string]bool                   // session ID + "|" + host ->
	keys      []*models.AppAuthKey              // oldest first
}

func (s *MemStore) appAuth() *appAuthState {
	if s.appAuthData == nil {
		s.appAuthData = &appAuthState{protected: map[string]bool{}, grants: map[string][]*models.AppGrant{},
			requests: map[string]*models.AppAuthRequest{}, signins: map[string]bool{}}
	}
	return s.appAuthData
}

// liveProject returns an undeleted project; s.mu must be held.
func (s *MemStore) liveProject(id string) (*models.Project, bool) {
	p, ok := s.projects[id]
	return p, ok && p.DeletedAt == nil
}

func sortAppGrants(grants []*models.AppGrant) {
	sort.Slice(grants, func(i, j int) bool {
		a, b := grants[i], grants[j]
		if a.SubjectType != b.SubjectType {
			return a.SubjectType < b.SubjectType
		}
		if a.SubjectID != b.SubjectID {
			return a.SubjectID < b.SubjectID
		}
		return a.Role < b.Role
	})
}

func (s *MemStore) GetAppAuthPolicy(_ context.Context, projectID string) (*models.AppAuthPolicy, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.projects[projectID]; !ok {
		return nil, ErrNotFound
	}
	p := &models.AppAuthPolicy{ProjectID: projectID, Protected: s.appAuth().protected[projectID], Grants: []*models.AppGrant{}}
	for _, g := range s.appAuth().grants[projectID] {
		c := *g
		p.Grants = append(p.Grants, &c)
	}
	sortAppGrants(p.Grants)
	return p, nil
}

// SetProjectPublic records or revokes a project's sign-in exemption.
func (s *MemStore) SetProjectPublic(_ context.Context, projectID string, allowed bool, reason string, ev *models.AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.liveProject(projectID)
	if !ok {
		return ErrNotFound
	}
	if ev != nil && s.auditIDs[ev.ID] {
		return ErrAlreadyExists
	}
	p.PublicAllowed, p.PublicReason, p.PublicRequest = allowed, reason, ""
	if ev != nil {
		return s.appendAudit(ev)
	}
	return nil
}

// SetMaintenance puts a project in or out of maintenance.
func (s *MemStore) SetMaintenance(_ context.Context, projectID string, o *models.Outage, ev *models.AuditEvent) error {
	return s.setOutage(projectID, ev, func(p *models.Project) error { p.Maintenance = copyOutage(o); return nil })
}

// SetDisabled disables or enables a project.
func (s *MemStore) SetDisabled(_ context.Context, projectID string, o *models.Outage, byAdmin bool, ev *models.AuditEvent) error {
	return s.setOutage(projectID, ev, func(p *models.Project) error {
		if p.Disabled != nil && p.Disabled.ByAdmin && !byAdmin {
			return ErrDisabledByAdmin
		}
		p.Disabled = copyOutage(o)
		return nil
	})
}

func copyOutage(o *models.Outage) *models.Outage {
	if o == nil {
		return nil
	}
	c := *o
	return &c
}

func (s *MemStore) setOutage(projectID string, ev *models.AuditEvent, set func(*models.Project) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.liveProject(projectID)
	if !ok {
		return ErrNotFound
	}
	if ev != nil && s.auditIDs[ev.ID] {
		return ErrAlreadyExists
	}
	if err := set(p); err != nil {
		return err
	}
	if ev != nil {
		return s.appendAudit(ev)
	}
	return nil
}

// SetPublicRequest records that the owner asks to make the app public.
func (s *MemStore) SetPublicRequest(_ context.Context, projectID, reason string, ev *models.AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.liveProject(projectID)
	if !ok {
		return ErrNotFound
	}
	if ev != nil && s.auditIDs[ev.ID] {
		return ErrAlreadyExists
	}
	p.PublicRequest = reason
	if ev != nil {
		return s.appendAudit(ev)
	}
	return nil
}

func (s *MemStore) SetAppProtection(_ context.Context, projectID string, protected bool, ev *models.AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.liveProject(projectID)
	if !ok {
		return ErrNotFound
	}
	if ev != nil && s.auditIDs[ev.ID] {
		return ErrAlreadyExists
	}
	if protected {
		s.appAuth().protected[projectID] = true
		p.PublicRequest = ""
	} else {
		delete(s.appAuth().protected, projectID)
	}
	if ev != nil {
		return s.appendAudit(ev)
	}
	return nil
}

func (s *MemStore) ListAppProtectedProjects(context.Context) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := []string{}
	for id := range s.appAuth().protected {
		if _, ok := s.liveProject(id); ok {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids, nil
}

func (s *MemStore) SetAppGrant(_ context.Context, g *models.AppGrant, add bool, ev *models.AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.liveProject(g.ProjectID)
	if !ok {
		return ErrNotFound
	}
	if ev != nil && s.auditIDs[ev.ID] {
		return ErrAlreadyExists
	}
	list := s.appAuth().grants[g.ProjectID]
	at := -1
	for i, existing := range list {
		if existing.SubjectType == g.SubjectType && existing.SubjectID == g.SubjectID && existing.Role == g.Role {
			at = i
		}
	}
	if !add {
		if at < 0 {
			return ErrNotFound
		}
		s.appAuth().grants[g.ProjectID] = append(list[:at:at], list[at+1:]...)
	} else {
		switch g.SubjectType {
		case models.AppGrantTeam:
			if t, ok := s.org().teams[g.SubjectID]; !ok || t.OrgID != p.OrgID {
				return ErrNotFound
			}
		case models.AppGrantUser:
			if u, ok := s.users[g.SubjectID]; !ok || u.DeletedAt != nil {
				return ErrNotFound
			}
		default:
			return ErrNotFound
		}
		if at >= 0 {
			return ErrAlreadyExists
		}
		c := *g
		c.CreatedAt = timestamp(g.CreatedAt)
		s.appAuth().grants[g.ProjectID] = append(list, &c)
	}
	if ev != nil {
		return s.appendAudit(ev)
	}
	return nil
}

func (s *MemStore) CreateAppAuthRequest(_ context.Context, r *models.AppAuthRequest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := time.Now()
	for id, old := range s.appAuth().requests {
		if !t.Before(old.ExpiresAt) {
			delete(s.appAuth().requests, id)
		}
	}
	if _, ok := s.projects[r.ProjectID]; !ok {
		return ErrNotFound
	}
	if _, ok := s.appAuth().requests[r.ID]; ok {
		return ErrAlreadyExists
	}
	c := *r
	c.CreatedAt, c.ExpiresAt = timestamp(r.CreatedAt), timestamp(r.ExpiresAt)
	s.appAuth().requests[r.ID] = &c
	return nil
}

func (s *MemStore) GetAppAuthRequest(_ context.Context, id string) (*models.AppAuthRequest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.appAuth().requests[id]
	if !ok || r.UserID != "" || !time.Now().Before(r.ExpiresAt) {
		return nil, ErrNotFound
	}
	c := *r
	return &c, nil
}

func (s *MemStore) AuthorizeAppAuthRequest(_ context.Context, a *models.AppAuthRequest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.appAuth().requests[a.ID]
	if !ok || r.UserID != "" || !time.Now().Before(r.ExpiresAt) {
		return ErrNotFound
	}
	for _, other := range s.appAuth().requests {
		if other.CodeHash != "" && other.CodeHash == a.CodeHash {
			return ErrAlreadyExists
		}
	}
	r.UserID, r.SessionID, r.CodeHash = a.UserID, a.SessionID, a.CodeHash
	r.SessionExpiresAt, r.CodeExpiresAt = timestamp(a.SessionExpiresAt), timestamp(a.CodeExpiresAt)
	return nil
}

func (s *MemStore) TakeAppAuthCode(_ context.Context, codeHash string) (*models.AppAuthRequest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, r := range s.appAuth().requests {
		if codeHash != "" && r.CodeHash == codeHash {
			delete(s.appAuth().requests, id)
			if !time.Now().Before(r.CodeExpiresAt) {
				return nil, ErrNotFound
			}
			c := *r
			return &c, nil
		}
	}
	return nil, ErrNotFound
}

func (s *MemStore) MarkAppSignIn(_ context.Context, sessionID, host string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	found := false
	for _, sess := range s.sso().sessions {
		if sess.ID == sessionID {
			found = true
		}
	}
	if !found {
		return false, ErrNotFound
	}
	key := sessionID + "|" + host
	first := !s.appAuth().signins[key]
	s.appAuth().signins[key] = true
	return first, nil
}

func (s *MemStore) CreateAppAuthKey(_ context.Context, k *models.AppAuthKey) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.appAuth().keys {
		if existing.ID == k.ID {
			return ErrAlreadyExists
		}
	}
	c := *k
	c.CreatedAt, c.ActiveFrom = timestamp(k.CreatedAt), timestamp(k.ActiveFrom)
	s.appAuth().keys = append(s.appAuth().keys, &c)
	return nil
}

func (s *MemStore) ListAppAuthKeys(_ context.Context) ([]*models.AppAuthKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*models.AppAuthKey, 0, len(s.appAuth().keys))
	for _, k := range s.appAuth().keys {
		c := *k
		out = append(out, &c)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (s *MemStore) DeleteAppAuthKey(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, k := range s.appAuth().keys {
		if k.ID == id {
			s.appAuth().keys = append(s.appAuth().keys[:i:i], s.appAuth().keys[i+1:]...)
			return nil
		}
	}
	return ErrNotFound
}
