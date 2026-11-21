package store

import (
	"context"
	"fmt"
	"time"

	"github.com/app2it/app2it/pkg/models"
)

// ssoState holds MemStore's single sign-on records; it is guarded by
// MemStore.mu.
type ssoState struct {
	logins   map[string]*models.LoginRequest        // state hash ->
	sessions map[string]*models.Session             // token hash ->
	devices  map[string]*models.DeviceAuthorization // id ->
}

func (s *MemStore) sso() *ssoState {
	if s.ssoData == nil {
		s.ssoData = &ssoState{logins: map[string]*models.LoginRequest{}, sessions: map[string]*models.Session{},
			devices: map[string]*models.DeviceAuthorization{}}
	}
	return s.ssoData
}

func (s *MemStore) SetUserSSOSubject(_ context.Context, userID, subject string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[userID]
	if !ok {
		return ErrNotFound
	}
	for _, other := range s.users {
		if other.ID != userID && other.SSOSubject == subject {
			return ErrAlreadyExists
		}
	}
	u.SSOSubject = subject
	return nil
}

func (s *MemStore) LinkUserSSOSubject(_ context.Context, userID, subject string, ev *models.AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, err := s.liveUser(userID)
	if err != nil {
		return err
	}
	for _, other := range s.users {
		if other.ID != userID && other.SSOSubject == subject {
			return ErrAlreadyExists
		}
	}
	if s.auditIDs[ev.ID] {
		return ErrAlreadyExists
	}
	u.SSOSubject = subject
	return s.appendAudit(ev)
}

func (s *MemStore) GetUserBySSOSubject(_ context.Context, subject string) (*models.User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, u := range s.users {
		if subject != "" && u.SSOSubject == subject {
			uCopy := *u
			return &uCopy, nil
		}
	}
	return nil, ErrNotFound
}

func (s *MemStore) CreateLoginRequest(_ context.Context, r *models.LoginRequest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.sso().logins[r.StateHash]; ok {
		return ErrAlreadyExists
	}
	c := *r
	c.CreatedAt, c.ExpiresAt = timestamp(r.CreatedAt), timestamp(r.ExpiresAt)
	s.sso().logins[r.StateHash] = &c
	return nil
}

func (s *MemStore) TakeLoginRequest(_ context.Context, stateHash string) (*models.LoginRequest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.sso().logins[stateHash]
	if !ok || !time.Now().Before(r.ExpiresAt) {
		return nil, ErrNotFound
	}
	delete(s.sso().logins, stateHash)
	c := *r
	return &c, nil
}

func (s *MemStore) CreateSession(_ context.Context, sess *models.Session) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.users[sess.UserID]; !ok {
		return ErrNotFound
	}
	if _, ok := s.sso().sessions[sess.TokenHash]; ok {
		return ErrAlreadyExists
	}
	c := copySession(sess)
	c.CreatedAt, c.ExpiresAt = timestamp(sess.CreatedAt), timestamp(sess.ExpiresAt)
	s.sso().sessions[sess.TokenHash] = c
	return nil
}

func (s *MemStore) GetSessionByHash(_ context.Context, tokenHash string) (*models.Session, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.ssoData == nil {
		return nil, ErrNotFound
	}
	sess, ok := s.ssoData.sessions[tokenHash]
	if !ok || !time.Now().Before(sess.ExpiresAt) {
		return nil, ErrNotFound
	}
	return copySession(sess), nil
}

// copySession prevents callers from mutating the stored activity timestamp.
func copySession(sess *models.Session) *models.Session {
	c := *sess
	if sess.LastActivityAt != nil {
		at := sess.LastActivityAt.UTC().Truncate(time.Microsecond)
		c.LastActivityAt = &at
	}
	return &c
}

func activeSession(sess *models.Session, now time.Time, idle time.Duration) bool {
	// Match PostgreSQL interval precision, including fractional idle durations.
	idle = idle.Truncate(time.Microsecond)
	return sess != nil && sess.LastActivityAt != nil && now.Before(sess.ExpiresAt) && now.Before(sess.LastActivityAt.Add(idle))
}

func (s *MemStore) GetActiveSession(_ context.Context, tokenHash string, now time.Time, idle time.Duration) (*models.Session, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	now = now.UTC().Truncate(time.Microsecond)
	if s.ssoData == nil || !activeSession(s.ssoData.sessions[tokenHash], now, idle) {
		return nil, ErrNotFound
	}
	return copySession(s.ssoData.sessions[tokenHash]), nil
}

func (s *MemStore) TouchActiveSession(_ context.Context, tokenHash string, now time.Time, idle time.Duration) (*models.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now = now.UTC().Truncate(time.Microsecond)
	if s.ssoData == nil || !activeSession(s.ssoData.sessions[tokenHash], now, idle) {
		return nil, ErrNotFound
	}
	sess := s.ssoData.sessions[tokenHash]
	if now.After(*sess.LastActivityAt) {
		sess.LastActivityAt = &now
	}
	return copySession(sess), nil
}

// ExpireUserSessions forces the caller's browser sessions to fail one
// deadline. mode "idle" moves last activity before the idle window and
// leaves the absolute deadline unchanged. mode "absolute" moves the
// absolute deadline into the past. The loopback console acceptance server
// uses this so tests can revoke a session without waiting out the policy.
func (s *MemStore) ExpireUserSessions(userID, mode string, now time.Time, idle time.Duration) (int, error) {
	if mode != "idle" && mode != "absolute" {
		return 0, fmt.Errorf("unknown session expiry mode %q", mode)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.users[userID]; !ok {
		return 0, ErrNotFound
	}
	now = now.UTC().Truncate(time.Microsecond)
	idle = idle.Truncate(time.Microsecond)
	n := 0
	for _, sess := range s.sso().sessions {
		if sess.UserID != userID {
			continue
		}
		switch mode {
		case "idle":
			past := now.Add(-idle).Add(-time.Microsecond)
			sess.LastActivityAt = &past
		case "absolute":
			sess.ExpiresAt = now.Add(-time.Microsecond)
		}
		n++
	}
	return n, nil
}

func (s *MemStore) DeleteSession(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for hash, sess := range s.sso().sessions {
		if sess.ID == id {
			delete(s.sso().sessions, hash)
			return nil
		}
	}
	return ErrNotFound
}

func (s *MemStore) CreateDeviceAuthorization(_ context.Context, d *models.DeviceAuthorization) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, other := range s.sso().devices {
		if other.ID == d.ID || other.UserCode == d.UserCode || other.DeviceCodeHash == d.DeviceCodeHash {
			return ErrAlreadyExists
		}
	}
	c := *d
	c.CreatedAt, c.ExpiresAt = timestamp(d.CreatedAt), timestamp(d.ExpiresAt)
	s.sso().devices[d.ID] = &c
	return nil
}

// liveDevice finds an unexpired authorization; s.mu must be held.
func (s *MemStore) liveDevice(match func(*models.DeviceAuthorization) bool) *models.DeviceAuthorization {
	for _, d := range s.sso().devices {
		if match(d) && time.Now().Before(d.ExpiresAt) {
			return d
		}
	}
	return nil
}

func (s *MemStore) GetDeviceAuthorizationByUserCode(_ context.Context, userCode string) (*models.DeviceAuthorization, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.liveDevice(func(d *models.DeviceAuthorization) bool { return d.UserCode == userCode })
	if d == nil {
		return nil, ErrNotFound
	}
	c := *d
	return &c, nil
}

func (s *MemStore) ResolveDeviceAuthorization(_ context.Context, id, userID string, approve bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.liveDevice(func(d *models.DeviceAuthorization) bool { return d.ID == id && d.Status == models.DevicePending })
	if d == nil {
		return ErrNotFound
	}
	d.Status, d.UserID = models.DeviceDenied, userID
	if approve {
		d.Status = models.DeviceApproved
	}
	return nil
}

func (s *MemStore) ClaimDeviceToken(_ context.Context, deviceCodeHash string) (*models.DeviceAuthorization, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.liveDevice(func(d *models.DeviceAuthorization) bool { return d.DeviceCodeHash == deviceCodeHash })
	if d == nil || d.TokenIssued {
		return nil, ErrNotFound
	}
	if d.Status == models.DeviceApproved {
		d.TokenIssued = true
	}
	c := *d
	return &c, nil
}
