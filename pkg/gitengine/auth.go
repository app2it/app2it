package gitengine

import (
	"context"
	"crypto/sha256"
	"errors"
	"sync"
	"time"
)

var (
	// ErrUnauthenticated means the request carried no valid token.
	ErrUnauthenticated = errors.New("authentication required")
	// ErrNoAccess means the project does not exist or the user may not access
	// it. Both are reported to git clients as "repository not found".
	ErrNoAccess = errors.New("repository not found")
	// ErrReadOnly means the user may read the repository but not push to it
	// (a viewer; DECISIONS.md D36).
	ErrReadOnly = errors.New("your role on this project does not allow pushing")
)

// Identity is the user an authorized git request belongs to.
type Identity struct {
	UserID string
	Email  string
}

// Authorizer decides whether token may perform action (models.GitRead or
// models.GitWrite) on the repository for slug.
type Authorizer interface {
	Authorize(ctx context.Context, token, slug, action string) (*Identity, error)
}

// CachingAuthorizer remembers successful authorizations for TTL, so a single
// git operation (several HTTP requests) and bursts of fetches cost one
// control plane call. Failures are never cached, so a fixed token or a newly
// created project works immediately; a revoked token keeps working for at
// most TTL.
type CachingAuthorizer struct {
	Next Authorizer
	TTL  time.Duration

	mu      sync.Mutex
	entries map[[32]byte]cacheEntry
}

type cacheEntry struct {
	id      *Identity
	expires time.Time
}

// maxCacheEntries bounds memory; expired entries are pruned when it is reached.
const maxCacheEntries = 10000

// Authorize returns a cached result or asks Next.
func (c *CachingAuthorizer) Authorize(ctx context.Context, token, slug, action string) (*Identity, error) {
	key := sha256.Sum256([]byte(token + "\x00" + slug + "\x00" + action))
	now := time.Now()

	c.mu.Lock()
	if e, ok := c.entries[key]; ok && now.Before(e.expires) {
		c.mu.Unlock()
		return e.id, nil
	}
	c.mu.Unlock()

	id, err := c.Next.Authorize(ctx, token, slug, action)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[[32]byte]cacheEntry)
	}
	if len(c.entries) >= maxCacheEntries {
		for k, e := range c.entries {
			if !now.Before(e.expires) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= maxCacheEntries {
			c.entries = make(map[[32]byte]cacheEntry)
		}
	}
	c.entries[key] = cacheEntry{id: id, expires: now.Add(c.TTL)}
	return id, nil
}
