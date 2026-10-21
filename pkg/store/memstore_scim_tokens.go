package store

import (
	"context"
	"time"

	"github.com/appit-platform/appit/pkg/models"
)

// scimTokenTouch is how stale a token's last use may get before
// AuthenticateSCIM records a new one.
const scimTokenTouch = time.Minute

func (s *MemStore) CreateSCIMToken(_ context.Context, t *models.SCIMToken, overlapUntil time.Time, ev *models.AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.auditIDs[ev.ID] {
		return ErrAlreadyExists
	}
	now := now()
	for _, k := range s.scim().tokens {
		if k.Active(now) && (k.ExpiresAt == nil || k.ExpiresAt.After(overlapUntil)) {
			until := overlapUntil
			k.ExpiresAt = &until
		}
	}
	c := *t
	c.CreatedAt = timestamp(t.CreatedAt)
	s.scim().tokens = append(s.scim().tokens, &c)
	return s.appendAudit(ev)
}

func (s *MemStore) RevokeSCIMTokens(_ context.Context, ev *models.AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.auditIDs[ev.ID] {
		return ErrAlreadyExists
	}
	now := now()
	for _, k := range s.scim().tokens {
		if k.Active(now) {
			t := now
			k.RevokedAt = &t
		}
	}
	return s.appendAudit(ev)
}

func (s *MemStore) AuthenticateSCIM(_ context.Context, hash string, at time.Time) (*models.SCIMToken, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, k := range s.scim().tokens {
		if k.Hash == hash && k.Active(at) {
			if k.LastUsedAt == nil || at.Sub(*k.LastUsedAt) >= scimTokenTouch {
				t := at.UTC()
				k.LastUsedAt = &t
			}
			c := *k
			return &c, nil
		}
	}
	return nil, ErrNotFound
}

func (s *MemStore) ListSCIMTokens(_ context.Context) ([]*models.SCIMToken, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	tokens := s.scim().tokens
	out := make([]*models.SCIMToken, 0, len(tokens))
	for i := len(tokens) - 1; i >= 0; i-- {
		c := *tokens[i]
		out = append(out, &c)
	}
	return out, nil
}
