package store

import (
	"context"
	"sort"

	"github.com/app2it/app2it/pkg/models"
)

// quotaState holds quota settings.
type quotaState struct {
	defaults models.QuotaValues
	orgs     map[string]*models.OrgQuota // org ID -> settings
	members  map[string]map[string]int   // org ID -> user ID -> owned-project limit
	releases map[string]string           // project ID -> deployment holding the release lease
}

func (s *MemStore) quota() *quotaState {
	if s.quotaData == nil {
		s.quotaData = &quotaState{
			defaults: models.DefaultQuotas,
			orgs:     map[string]*models.OrgQuota{},
			members:  map[string]map[string]int{},
			releases: map[string]string{},
		}
	}
	return s.quotaData
}

func (s *MemStore) GetQuotaDefaults(_ context.Context) (models.QuotaValues, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.quota().defaults, nil
}

func (s *MemStore) SetQuotaDefaults(_ context.Context, v models.QuotaValues, ev *models.AuditEvent) error {
	if err := v.Check(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.auditIDs[ev.ID] {
		return ErrAlreadyExists
	}
	s.quota().defaults = v
	return s.appendAudit(ev)
}

func (s *MemStore) GetOrgQuota(_ context.Context, orgID string) (*models.OrgQuota, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, ok := s.org().orgs[orgID]; !ok {
		return nil, ErrNotFound
	}
	return s.orgQuota(orgID), nil
}

// orgQuota returns a copy of the organization's settings (empty when none).
func (s *MemStore) orgQuota(orgID string) *models.OrgQuota {
	if q, ok := s.quota().orgs[orgID]; ok {
		c := *q
		return &c
	}
	return &models.OrgQuota{OrgID: orgID}
}

func (s *MemStore) SetOrgQuota(_ context.Context, q *models.OrgQuota, ev *models.AuditEvent) error {
	if err := q.Ceilings.Check(); err != nil {
		return err
	}
	if err := q.Limits.Check(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.org().orgs[q.OrgID]; !ok {
		return ErrNotFound
	}
	if s.auditIDs[ev.ID] {
		return ErrAlreadyExists
	}
	c := *q
	c.Ceilings, c.Limits = copyOverrides(q.Ceilings), copyOverrides(q.Limits)
	c.UpdatedAt = now()
	s.quota().orgs[q.OrgID] = &c
	return s.appendAudit(ev)
}

func copyOverrides(o models.QuotaOverrides) models.QuotaOverrides {
	var c models.QuotaOverrides
	for _, k := range models.QuotaKinds {
		if v := o.Get(k); v != nil {
			n := *v
			c.Set(k, &n)
		}
	}
	return c
}

func (s *MemStore) ListMemberQuotas(_ context.Context, orgID string) ([]*models.MemberQuota, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, ok := s.org().orgs[orgID]; !ok {
		return nil, ErrNotFound
	}
	var out []*models.MemberQuota
	for userID, n := range s.quota().members[orgID] {
		m := &models.MemberQuota{OrgID: orgID, UserID: userID, Projects: n}
		if u, ok := s.users[userID]; ok {
			m.Email = u.Email
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Email < out[j].Email })
	return out, nil
}

func (s *MemStore) SetMemberQuota(_ context.Context, orgID, userID string, projects *int, ev *models.AuditEvent) error {
	if projects != nil {
		if err := models.QuotaUserProjects.CheckValue(*projects); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.org().orgs[orgID]; !ok {
		return ErrNotFound
	}
	if _, err := s.liveUser(userID); err != nil {
		return err
	}
	if s.auditIDs[ev.ID] {
		return ErrAlreadyExists
	}
	members := s.quota().members
	if projects == nil {
		delete(members[orgID], userID)
	} else {
		if members[orgID] == nil {
			members[orgID] = map[string]int{}
		}
		members[orgID][userID] = *projects
	}
	return s.appendAudit(ev)
}

func (s *MemStore) GetQuotaUsage(_ context.Context, orgID string) (*models.QuotaUsage, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, ok := s.org().orgs[orgID]; !ok {
		return nil, ErrNotFound
	}
	u := &models.QuotaUsage{OwnedByUser: map[string]int{}, BuildsByProject: map[string]int{}}
	for _, p := range s.projects {
		if p.DeletedAt != nil || projectOrg(p) != orgID || p.IsPage() {
			continue
		}
		u.Projects++
		if p.OwnerID != "" {
			u.OwnedByUser[p.OwnerID]++
		}
	}
	for _, d := range s.deployments {
		if p, ok := s.projects[d.ProjectID]; ok && projectOrg(p) == orgID && active(d) {
			u.ActiveBuilds++
			u.BuildsByProject[d.ProjectID]++
		}
	}
	return u, nil
}

func active(d *models.Deployment) bool {
	return d.Status == models.StatusBuilding || d.Status == models.StatusDeploying
}

// admitProject returns a *models.QuotaError when one more project owned by
// ownerID would exceed the organization's or the owner's limit. Pages and
// other projects are counted apart. exclude is a
// project already counted (a transfer's own project). Callers hold s.mu.
func (s *MemStore) admitProject(orgID, ownerID, exclude string, kind models.ProjectKind, countOrg bool) error {
	q, defaults := s.orgQuota(orgID), s.quota().defaults
	page := kind == models.KindPage
	var inOrg, owned int
	for _, p := range s.projects {
		if p.DeletedAt != nil || projectOrg(p) != orgID || p.ID == exclude || p.IsPage() != page {
			continue
		}
		inOrg++
		if ownerID != "" && p.OwnerID == ownerID {
			owned++
		}
	}
	scope := ownerID
	if u, ok := s.users[ownerID]; ok {
		scope = u.Email
	}
	if page {
		if limit := q.Effective(defaults, models.QuotaUserPages); ownerID != "" && !models.AtMost(owned, limit) {
			return &models.QuotaError{Kind: models.QuotaUserPages, Limit: limit, Used: owned, Scope: scope}
		}
		return nil
	}
	slug := s.org().orgs[orgID].Slug
	if limit := q.Effective(defaults, models.QuotaOrgProjects); countOrg && !models.AtMost(inOrg, limit) {
		return &models.QuotaError{Kind: models.QuotaOrgProjects, Limit: limit, Used: inOrg, Scope: slug}
	}
	if ownerID == "" {
		return nil
	}
	var member *models.MemberQuota
	if n, ok := s.quota().members[orgID][ownerID]; ok {
		member = &models.MemberQuota{Projects: n}
	}
	if limit := q.UserEffective(defaults, member); !models.AtMost(owned, limit) {
		return &models.QuotaError{Kind: models.QuotaUserProjects, Limit: limit, Used: owned, Scope: scope}
	}
	return nil
}

func (s *MemStore) AcquireRelease(_ context.Context, deploymentID string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.deployments[deploymentID]
	if !ok || d.Status != models.StatusDeploying {
		return false, ErrNotFound
	}
	releases := s.quota().releases
	holder := releases[d.ProjectID]
	if holder != "" && holder != deploymentID {
		if h, ok := s.deployments[holder]; ok && h.Status == models.StatusDeploying {
			return false, nil
		}
	}
	releases[d.ProjectID] = deploymentID
	return true, nil
}
