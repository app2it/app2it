package store

import (
	"context"
	"time"

	"github.com/appit-platform/appit/pkg/models"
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
	c := *sess
	c.CreatedAt, c.ExpiresAt = timestamp(sess.CreatedAt), timestamp(sess.ExpiresAt)
	s.sso().sessions[sess.TokenHash] = &c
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
	c := *sess
	return &c, nil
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
