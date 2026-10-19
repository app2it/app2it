package sso

import (
	"context"
	"sync"
	"time"
)

// retryAfter spaces out discovery attempts while the provider is unreachable.
const retryAfter = 10 * time.Second

// Lazy discovers the provider on first use and retries after a failure, so
// an identity provider that is down while the control plane starts only
// delays sign-ins instead of disabling them until the next restart.
type Lazy struct {
	cfg     Config
	mu      sync.Mutex
	p       *Provider
	lastErr error
	lastTry time.Time
}

// NewLazy returns a provider that is discovered when first needed.
func NewLazy(cfg Config) *Lazy { return &Lazy{cfg: cfg} }

func (l *Lazy) get(ctx context.Context) (*Provider, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.p != nil {
		return l.p, nil
	}
	if l.lastErr != nil && time.Since(l.lastTry) < retryAfter {
		return nil, l.lastErr
	}
	l.lastTry = time.Now()
	l.p, l.lastErr = New(ctx, l.cfg)
	return l.p, l.lastErr
}

// AuthURL is Provider.AuthURL, after discovery.
func (l *Lazy) AuthURL(ctx context.Context, state, nonce, verifier string) (string, error) {
	p, err := l.get(ctx)
	if err != nil {
		return "", err
	}
	return p.AuthURL(state, nonce, verifier), nil
}

// Exchange is Provider.Exchange, after discovery.
func (l *Lazy) Exchange(ctx context.Context, code, verifier, nonce string) (*Identity, error) {
	p, err := l.get(ctx)
	if err != nil {
		return nil, err
	}
	return p.Exchange(ctx, code, verifier, nonce)
}
