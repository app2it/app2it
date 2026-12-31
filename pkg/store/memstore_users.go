package store

import (
	"context"
	"sort"
	"strconv"

	"github.com/app2it/app2it/pkg/models"
)

func (s *MemStore) ListUsers(_ context.Context, includeDeleted bool) ([]*models.User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var list []*models.User
	for _, u := range s.users {
		if u.DeletedAt == nil || includeDeleted {
			uCopy := *u
			list = append(list, &uCopy)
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

// liveUser returns the undeleted user id; s.mu must be held.
func (s *MemStore) liveUser(id string) (*models.User, error) {
	u, ok := s.users[id]
	if !ok || u.DeletedAt != nil {
		return nil, ErrNotFound
	}
	return u, nil
}

// appendAudit seals and stores ev; s.mu must be held for writing. Callers
// check everything that can fail before calling it, so a change and its
// event are recorded together.
func (s *MemStore) appendAudit(ev *models.AuditEvent) error {
	if s.auditIDs[ev.ID] {
		return ErrAlreadyExists
	}
	var seq int64
	var prev string
	if n := len(s.audit); n > 0 {
		seq, prev = s.audit[n-1].Seq, s.audit[n-1].Hash
	}
	models.SealAuditEvent(ev, seq, prev, now())
	s.audit = append(s.audit, copyEvent(ev))
	s.auditIDs[ev.ID] = true
	return nil
}

// setDetail sets one detail entry of an audit event before it is sealed.
func setDetail(ev *models.AuditEvent, key, value string) {
	if ev.Detail == nil {
		ev.Detail = map[string]string{}
	}
	ev.Detail[key] = value
}

func copyEvent(e *models.AuditEvent) *models.AuditEvent {
	c := *e
	if e.Detail != nil {
		c.Detail = make(map[string]string, len(e.Detail))
		for k, v := range e.Detail {
			c.Detail[k] = v
		}
	}
	return &c
}

func (s *MemStore) SetUserDisabled(_ context.Context, id string, disabled bool, ev *models.AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, err := s.liveUser(id)
	if err != nil {
		return err
	}
	if s.auditIDs[ev.ID] {
		return ErrAlreadyExists
	}
	switch {
	case !disabled:
		u.DisabledAt = nil
	case u.DisabledAt == nil:
		at := now()
		u.DisabledAt = &at
	}
	return s.appendAudit(ev)
}

func (s *MemStore) SoftDeleteUser(_ context.Context, id, reason string, ev *models.AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, err := s.liveUser(id)
	if err != nil {
		return err
	}
	if s.auditIDs[ev.ID] {
		return ErrAlreadyExists
	}
	at := now()
	u.DeletedAt, u.DeletedBy, u.DeleteReason = &at, ev.ActorID, reason
	s.revokeTokens(id)
	s.leaveGroups(id)
	for orgID, members := range s.org().members {
		delete(members, id)
		for _, t := range s.org().teams {
			if t.OrgID == orgID {
				t.MemberIDs = without(t.MemberIDs, id)
			}
		}
	}
	return s.appendAudit(ev)
}

func (s *MemStore) EraseUser(_ context.Context, id string, ev *models.AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[id]
	if !ok || u.DeletedAt == nil || u.ErasedAt != nil {
		return ErrNotFound
	}
	if s.auditIDs[ev.ID] {
		return ErrAlreadyExists
	}
	at := now()
	delete(s.emailToID, u.Email)
	s.emailToID[models.ErasedEmail(id)] = id
	u.Email, u.Name, u.SSOSubject, u.DeleteReason, u.ErasedAt = models.ErasedEmail(id), "", "", "", &at
	delete(s.scim().profiles, id)
	for _, members := range s.quota().members {
		delete(members, id)
	}
	for hash, sess := range s.sso().sessions {
		if sess.UserID == id {
			delete(s.sso().sessions, hash)
		}
	}
	for dev, d := range s.sso().devices {
		if d.UserID == id {
			delete(s.sso().devices, dev)
		}
	}
	for project, grants := range s.appAuth().grants {
		kept := grants[:0:0]
		for _, g := range grants {
			if g.SubjectType != "user" || g.SubjectID != id {
				kept = append(kept, g)
			}
		}
		s.appAuth().grants[project] = kept
	}
	return s.appendAudit(ev)
}

// revokeTokens deletes all of userID's tokens; s.mu must be held.
func (s *MemStore) revokeTokens(userID string) int {
	n := 0
	for id, t := range s.tokens {
		if t.UserID == userID {
			delete(s.hashToID, t.TokenHash)
			delete(s.tokens, id)
			n++
		}
	}
	return n
}

func (s *MemStore) ReplaceUserTokens(_ context.Context, userID string, replacement *models.APIToken, ev *models.AuditEvent) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.liveUser(userID); err != nil {
		return 0, err
	}
	if s.auditIDs[ev.ID] {
		return 0, ErrAlreadyExists
	}
	if replacement != nil {
		if replacement.UserID != userID {
			return 0, ErrNotFound
		}
		// The replacement may not clash with any token that survives.
		if t, ok := s.tokens[replacement.ID]; ok && t.UserID != userID {
			return 0, ErrAlreadyExists
		}
		if id, ok := s.hashToID[replacement.TokenHash]; ok && s.tokens[id].UserID != userID {
			return 0, ErrAlreadyExists
		}
	}
	n := s.revokeTokens(userID)
	setDetail(ev, "revoked", strconv.Itoa(n))
	if replacement != nil {
		tCopy := *replacement
		tCopy.CreatedAt = timestamp(replacement.CreatedAt)
		tCopy.ExpiresAt = truncPtr(replacement.ExpiresAt)
		s.tokens[tCopy.ID] = &tCopy
		s.hashToID[tCopy.TokenHash] = tCopy.ID
	}
	return n, s.appendAudit(ev)
}

func (s *MemStore) TransferProject(_ context.Context, projectID, newOwnerID string, ev *models.AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.liveUser(newOwnerID); err != nil {
		return err
	}
	p, ok := s.projects[projectID]
	if !ok {
		return ErrNotFound
	}
	if s.auditIDs[ev.ID] {
		return ErrAlreadyExists
	}
	if p.OwnerID != newOwnerID {
		if err := s.admitProject(projectOrg(p), newOwnerID, projectID, p.Kind, false); err != nil {
			return err
		}
	}
	p.OwnerID = newOwnerID
	p.UpdatedAt = now()
	return s.appendAudit(ev)
}

func (s *MemStore) AppendAuditEvent(_ context.Context, ev *models.AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.appendAudit(ev)
}

func (s *MemStore) ListTargetAuditEvents(_ context.Context, targetType, targetID string, limit int) ([]*models.AuditEvent, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var list []*models.AuditEvent
	for i := len(s.audit) - 1; i >= 0 && len(list) < limit; i-- {
		if e := s.audit[i]; e.TargetType == targetType && e.TargetID == targetID {
			list = append(list, copyEvent(e))
		}
	}
	return list, nil
}

func (s *MemStore) LatestAuditEvents(_ context.Context, limit int) ([]*models.AuditEvent, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var list []*models.AuditEvent
	for _, e := range s.audit[max(0, len(s.audit)-limit):] {
		list = append(list, copyEvent(e))
	}
	return list, nil
}

func (s *MemStore) ListAuditEvents(_ context.Context, afterSeq int64, limit int) ([]*models.AuditEvent, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var list []*models.AuditEvent
	for _, e := range s.audit {
		if e.Seq > afterSeq && len(list) < limit {
			list = append(list, copyEvent(e))
		}
	}
	return list, nil
}
