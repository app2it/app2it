package store

import (
	"context"
	"sort"
	"strings"

	"github.com/app2it/app2it/pkg/models"
)

// scimState holds MemStore's provisioning records; guarded by MemStore.mu.
type scimState struct {
	profiles map[string]*models.SCIMProfile // user ID ->
	groups   map[string]*models.SCIMGroup   // ID ->
	settings map[string]string
	tokens   []*models.SCIMToken // oldest first
}

func (s *MemStore) scim() *scimState {
	if s.scimData == nil {
		s.scimData = &scimState{profiles: map[string]*models.SCIMProfile{}, groups: map[string]*models.SCIMGroup{}, settings: map[string]string{}}
	}
	return s.scimData
}

func (s *MemStore) SetSCIMProfile(_ context.Context, p *models.SCIMProfile) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.liveUser(p.UserID); err != nil {
		return err
	}
	for id, other := range s.scim().profiles {
		if id != p.UserID && strings.EqualFold(other.UserName, p.UserName) {
			return ErrAlreadyExists
		}
	}
	c := *p
	s.scim().profiles[p.UserID] = &c
	return nil
}

func (s *MemStore) GetSCIMProfile(_ context.Context, userID string) (*models.SCIMProfile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.scim().profiles[userID]
	if !ok {
		return nil, ErrNotFound
	}
	c := *p
	return &c, nil
}

func (s *MemStore) GetSCIMProfileByUserName(_ context.Context, userName string) (*models.SCIMProfile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.scim().profiles {
		if strings.EqualFold(p.UserName, userName) {
			c := *p
			return &c, nil
		}
	}
	return nil, ErrNotFound
}

func (s *MemStore) ListSCIMProfilesByExternalID(_ context.Context, externalID string) ([]*models.SCIMProfile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*models.SCIMProfile
	if externalID == "" {
		return out, nil
	}
	for id, p := range s.scim().profiles {
		if _, err := s.liveUser(id); err == nil && p.ExternalID == externalID {
			c := *p
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UserID < out[j].UserID })
	return out, nil
}

func (s *MemStore) UpdateUserIdentity(_ context.Context, userID, email, name string, ev *models.AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, err := s.liveUser(userID)
	if err != nil {
		return err
	}
	if other, ok := s.emailToID[email]; ok && other != userID {
		return ErrAlreadyExists
	}
	if s.auditIDs[ev.ID] {
		return ErrAlreadyExists
	}
	delete(s.emailToID, u.Email)
	u.Email, u.Name = email, name
	s.emailToID[email] = userID
	return s.appendAudit(ev)
}

// checkGroup validates a group's name and members; s.mu must be held.
func (s *MemStore) checkGroup(g *models.SCIMGroup) ([]string, error) {
	for id, other := range s.scim().groups {
		if id != g.ID && other.DisplayName == g.DisplayName {
			return nil, ErrAlreadyExists
		}
	}
	members := dedupe(g.MemberIDs)
	for _, id := range members {
		if _, err := s.liveUser(id); err != nil {
			return nil, err
		}
	}
	return members, nil
}

func copyGroup(g *models.SCIMGroup) *models.SCIMGroup {
	c := *g
	c.MemberIDs = append([]string(nil), g.MemberIDs...)
	return &c
}

func (s *MemStore) CreateSCIMGroup(_ context.Context, g *models.SCIMGroup) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.scim().groups[g.ID]; ok {
		return ErrAlreadyExists
	}
	members, err := s.checkGroup(g)
	if err != nil {
		return err
	}
	c := copyGroup(g)
	c.MemberIDs = members
	c.CreatedAt, c.UpdatedAt = timestamp(g.CreatedAt), timestamp(g.UpdatedAt)
	s.scim().groups[g.ID] = c
	return nil
}

func (s *MemStore) UpdateSCIMGroup(_ context.Context, g *models.SCIMGroup) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.scim().groups[g.ID]
	if !ok {
		return ErrNotFound
	}
	members, err := s.checkGroup(g)
	if err != nil {
		return err
	}
	cur.DisplayName, cur.ExternalID, cur.MemberIDs, cur.UpdatedAt = g.DisplayName, g.ExternalID, members, now()
	return nil
}

func (s *MemStore) DeleteSCIMGroup(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.scim().groups[id]; !ok {
		return ErrNotFound
	}
	delete(s.scim().groups, id)
	return nil
}

func (s *MemStore) GetSCIMGroup(_ context.Context, id string) (*models.SCIMGroup, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.scim().groups[id]
	if !ok {
		return nil, ErrNotFound
	}
	return copyGroup(g), nil
}

func (s *MemStore) ListSCIMGroups(_ context.Context) ([]*models.SCIMGroup, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var list []*models.SCIMGroup
	for _, g := range s.scim().groups {
		list = append(list, copyGroup(g))
	}
	sort.Slice(list, func(i, j int) bool {
		if !list[i].CreatedAt.Equal(list[j].CreatedAt) {
			return list[i].CreatedAt.Before(list[j].CreatedAt)
		}
		return list[i].ID < list[j].ID
	})
	return list, nil
}

// leaveGroups removes a user from every group; s.mu must be held.
func (s *MemStore) leaveGroups(userID string) {
	if s.scimData == nil {
		return
	}
	for _, g := range s.scimData.groups {
		kept := g.MemberIDs[:0]
		for _, id := range g.MemberIDs {
			if id != userID {
				kept = append(kept, id)
			}
		}
		g.MemberIDs = kept
	}
}

func (s *MemStore) GetSetting(_ context.Context, key string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.scim().settings[key]
	if !ok {
		return "", ErrNotFound
	}
	return v, nil
}

func (s *MemStore) SetSetting(_ context.Context, key, value string, ev *models.AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ev != nil && s.auditIDs[ev.ID] {
		return ErrAlreadyExists
	}
	if value == "" {
		delete(s.scim().settings, key)
	} else {
		s.scim().settings[key] = value
	}
	if ev == nil {
		return nil
	}
	return s.appendAudit(ev)
}
