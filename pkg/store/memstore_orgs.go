package store

import (
	"context"
	"sort"

	"github.com/appit-platform/appit/pkg/models"
)

// orgState holds MemStore's organizations; guarded by MemStore.mu.
type orgState struct {
	orgs    map[string]*models.Organization
	members map[string]map[string]string // org ID -> user ID -> role
	teams   map[string]*models.Team      // ID -> (MemberIDs = explicit members)
	grants  map[string]map[string]string // project ID -> team ID -> role
}

func (s *MemStore) org() *orgState {
	if s.orgData == nil {
		s.orgData = &orgState{
			orgs:    map[string]*models.Organization{models.DefaultOrgID: {ID: models.DefaultOrgID, Slug: "default", Name: "Default", CreatedAt: now()}},
			members: map[string]map[string]string{models.DefaultOrgID: {}},
			teams:   map[string]*models.Team{},
			grants:  map[string]map[string]string{},
		}
	}
	return s.orgData
}

func (s *MemStore) CreateOrg(_ context.Context, o *models.Organization, ev *models.AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, other := range s.org().orgs {
		if other.ID == o.ID || other.Slug == o.Slug {
			return ErrAlreadyExists
		}
	}
	if s.auditIDs[ev.ID] {
		return ErrAlreadyExists
	}
	c := *o
	c.CreatedAt = timestamp(o.CreatedAt)
	s.org().orgs[o.ID] = &c
	s.org().members[o.ID] = map[string]string{}
	return s.appendAudit(ev)
}

func (s *MemStore) GetOrgByID(_ context.Context, id string) (*models.Organization, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.org().orgs[id]
	if !ok {
		return nil, ErrNotFound
	}
	c := *o
	return &c, nil
}

func (s *MemStore) GetOrgBySlug(_ context.Context, slug string) (*models.Organization, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, o := range s.org().orgs {
		if o.Slug == slug {
			c := *o
			return &c, nil
		}
	}
	return nil, ErrNotFound
}

func (s *MemStore) ListOrgs(_ context.Context) ([]*models.Organization, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var list []*models.Organization
	for _, o := range s.org().orgs {
		c := *o
		list = append(list, &c)
	}
	sort.Slice(list, func(i, j int) bool {
		if !list[i].CreatedAt.Equal(list[j].CreatedAt) {
			return list[i].CreatedAt.Before(list[j].CreatedAt)
		}
		return list[i].ID < list[j].ID
	})
	return list, nil
}

func (s *MemStore) SetOrgMember(_ context.Context, orgID, userID, role string, ev *models.AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	members, ok := s.org().members[orgID]
	if !ok {
		return ErrNotFound
	}
	if _, err := s.liveUser(userID); err != nil {
		return err
	}
	if s.auditIDs[ev.ID] {
		return ErrAlreadyExists
	}
	members[userID] = role
	return s.appendAudit(ev)
}

func (s *MemStore) RemoveOrgMember(_ context.Context, orgID, userID string, ev *models.AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	members := s.org().members[orgID]
	if _, ok := members[userID]; !ok {
		return ErrNotFound
	}
	if s.auditIDs[ev.ID] {
		return ErrAlreadyExists
	}
	delete(members, userID)
	for _, t := range s.org().teams {
		if t.OrgID == orgID {
			t.MemberIDs = without(t.MemberIDs, userID)
		}
	}
	return s.appendAudit(ev)
}

func without(ids []string, id string) []string {
	var out []string
	for _, x := range ids {
		if x != id {
			out = append(out, x)
		}
	}
	return out
}

func (s *MemStore) memberships(match func(orgID, userID string) bool) []*models.OrgMembership {
	var list []*models.OrgMembership
	for orgID, members := range s.org().members {
		for userID, role := range members {
			u, ok := s.users[userID]
			if ok && u.DeletedAt == nil && match(orgID, userID) {
				list = append(list, &models.OrgMembership{OrgID: orgID, UserID: userID, Email: u.Email, Role: role})
			}
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].OrgID != list[j].OrgID {
			return list[i].OrgID < list[j].OrgID
		}
		return list[i].UserID < list[j].UserID
	})
	return list
}

func (s *MemStore) ListOrgMembers(_ context.Context, orgID string) ([]*models.OrgMembership, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.memberships(func(o, _ string) bool { return o == orgID }), nil
}

func (s *MemStore) ListUserOrgs(_ context.Context, userID string) ([]*models.OrgMembership, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.memberships(func(_, u string) bool { return u == userID }), nil
}

func (s *MemStore) CreateTeam(_ context.Context, t *models.Team, ev *models.AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.org().orgs[t.OrgID]; !ok {
		return ErrNotFound
	}
	for _, other := range s.org().teams {
		if other.ID == t.ID || (other.OrgID == t.OrgID && other.Slug == t.Slug) {
			return ErrAlreadyExists
		}
	}
	if s.auditIDs[ev.ID] {
		return ErrAlreadyExists
	}
	c := *t
	c.CreatedAt, c.MemberIDs, c.SCIMGroupID = timestamp(t.CreatedAt), nil, ""
	s.org().teams[t.ID] = &c
	return s.appendAudit(ev)
}

// effective copies a team with its effective members; s.mu must be held.
func (s *MemStore) effective(t *models.Team) *models.Team {
	c := *t
	if t.SCIMGroupID != "" {
		c.MemberIDs = nil
		if g, ok := s.scim().groups[t.SCIMGroupID]; ok {
			c.MemberIDs = append([]string(nil), g.MemberIDs...)
		}
	} else {
		c.MemberIDs = append([]string(nil), t.MemberIDs...)
	}
	sort.Strings(c.MemberIDs)
	return &c
}

func (s *MemStore) teamsWhere(match func(*models.Team) bool) []*models.Team {
	var list []*models.Team
	for _, t := range s.org().teams {
		if e := s.effective(t); match(e) {
			list = append(list, e)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Slug != list[j].Slug {
			return list[i].Slug < list[j].Slug
		}
		return list[i].ID < list[j].ID
	})
	return list
}

func (s *MemStore) GetTeam(_ context.Context, orgID, slug string) (*models.Team, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l := s.teamsWhere(func(t *models.Team) bool { return t.OrgID == orgID && t.Slug == slug }); len(l) > 0 {
		return l[0], nil
	}
	return nil, ErrNotFound
}

func (s *MemStore) GetTeamByID(_ context.Context, id string) (*models.Team, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t, ok := s.org().teams[id]; ok {
		return s.effective(t), nil
	}
	return nil, ErrNotFound
}

func (s *MemStore) ListTeams(_ context.Context, orgID string) ([]*models.Team, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.teamsWhere(func(t *models.Team) bool { return t.OrgID == orgID }), nil
}

func (s *MemStore) DeleteTeam(_ context.Context, id string, ev *models.AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.org().teams[id]; !ok {
		return ErrNotFound
	}
	if s.auditIDs[ev.ID] {
		return ErrAlreadyExists
	}
	delete(s.org().teams, id)
	for _, grants := range s.org().grants {
		delete(grants, id)
	}
	for project, grants := range s.appAuth().grants {
		kept := grants[:0:0]
		for _, g := range grants {
			if g.SubjectType != models.AppGrantTeam || g.SubjectID != id {
				kept = append(kept, g)
			}
		}
		s.appAuth().grants[project] = kept
	}
	return s.appendAudit(ev)
}

func (s *MemStore) SetTeamMember(_ context.Context, teamID, userID string, member bool, ev *models.AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.org().teams[teamID]
	if !ok {
		return ErrNotFound
	}
	has := false
	for _, id := range t.MemberIDs {
		has = has || id == userID
	}
	if member {
		if _, inOrg := s.org().members[t.OrgID][userID]; !inOrg {
			return ErrNotFound
		}
	} else if !has {
		return ErrNotFound
	}
	if s.auditIDs[ev.ID] {
		return ErrAlreadyExists
	}
	switch {
	case member && !has:
		t.MemberIDs = append(t.MemberIDs, userID)
	case !member:
		t.MemberIDs = without(t.MemberIDs, userID)
	}
	return s.appendAudit(ev)
}

func (s *MemStore) LinkTeam(_ context.Context, teamID, scimGroupID string, ev *models.AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.org().teams[teamID]
	if !ok {
		return ErrNotFound
	}
	if scimGroupID != "" {
		if _, ok := s.scim().groups[scimGroupID]; !ok {
			return ErrNotFound
		}
		for _, other := range s.org().teams {
			if other.ID != teamID && other.SCIMGroupID == scimGroupID {
				return ErrAlreadyExists
			}
		}
	}
	if s.auditIDs[ev.ID] {
		return ErrAlreadyExists
	}
	t.SCIMGroupID = scimGroupID
	return s.appendAudit(ev)
}

func (s *MemStore) ListUserTeams(_ context.Context, userID string) ([]*models.Team, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.teamsWhere(func(t *models.Team) bool {
		for _, id := range t.MemberIDs {
			if id == userID {
				return true
			}
		}
		return false
	}), nil
}

func (s *MemStore) SetProjectGrant(_ context.Context, projectID, teamID, role string, ev *models.AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	grants := s.org().grants[projectID]
	if role == "" {
		if _, ok := grants[teamID]; !ok {
			return ErrNotFound
		}
	} else {
		p, ok := s.projects[projectID]
		t, tok := s.org().teams[teamID]
		if !ok || !tok || t.OrgID != projectOrg(p) {
			return ErrNotFound
		}
	}
	if s.auditIDs[ev.ID] {
		return ErrAlreadyExists
	}
	if role == "" {
		delete(grants, teamID)
	} else {
		if grants == nil {
			grants = map[string]string{}
			s.org().grants[projectID] = grants
		}
		grants[teamID] = role
	}
	return s.appendAudit(ev)
}

func projectOrg(p *models.Project) string {
	if p.OrgID == "" {
		return models.DefaultOrgID
	}
	return p.OrgID
}

func (s *MemStore) ListProjectGrants(_ context.Context, projectID string) ([]*models.ProjectGrant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var list []*models.ProjectGrant
	for teamID, role := range s.org().grants[projectID] {
		list = append(list, &models.ProjectGrant{ProjectID: projectID, TeamID: teamID, Role: role})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].TeamID < list[j].TeamID })
	return list, nil
}
