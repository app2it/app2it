package api

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/app2it/app2it/internal/ids"
	"github.com/app2it/app2it/pkg/auth"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

const browserSessionCookie = "app2it_browser_session"

// hostCookie is the name of a console cookie. Hosted apps share the console's
// parent domain and can set cookies for it, but browsers accept a __Host- name
// only from the host itself. The prefix needs HTTPS.
func hostCookie(name string, secure bool) string {
	if secure {
		return "__Host-" + name
	}
	return name
}

func (b *BrowserSessions) cookieName() string { return hostCookie(browserSessionCookie, b.secure) }

// BrowserOptions configure SSO browser sessions independently of CLI tokens.
type BrowserOptions struct {
	Enabled     bool
	PublicURL   string
	IdleTimeout time.Duration
	MaxLifetime time.Duration
}

// BrowserSessions authenticates same-origin browser calls to the public API.
// It stores opaque session secrets only as hashes and never renews on reads.
type BrowserSessions struct {
	store  store.Store
	opts   BrowserOptions
	now    func() time.Time
	secure bool
	// Recheck quiet streams independently of log traffic.
	streamInterval time.Duration
}

// NewBrowserSessions validates policy and the exact public browser origin.
// Plain HTTP is permitted only for loopback development and tests.
func NewBrowserSessions(st store.Store, opts BrowserOptions) (*BrowserSessions, error) {
	if opts.IdleTimeout == 0 {
		opts.IdleTimeout = time.Hour
	}
	if opts.MaxLifetime == 0 {
		opts.MaxLifetime = 24 * time.Hour
	}
	if opts.IdleTimeout <= 0 || opts.MaxLifetime <= 0 || opts.IdleTimeout > opts.MaxLifetime || opts.MaxLifetime > 7*24*time.Hour {
		return nil, errors.New("browser session policy requires 0 < idle <= maximum <= 168h")
	}
	opts.PublicURL = strings.TrimRight(opts.PublicURL, "/")
	u, err := url.Parse(opts.PublicURL)
	if opts.Enabled {
		if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			return nil, errors.New("browser sessions require an absolute public origin")
		}
		if u.Scheme != "https" {
			if u.Scheme != "http" || !loopbackHost(u.Hostname()) {
				return nil, errors.New("browser sessions require HTTPS outside loopback development")
			}
		}
	}
	return &BrowserSessions{store: st, opts: opts, now: time.Now, secure: u != nil && u.Scheme == "https", streamInterval: 15 * time.Second}, nil
}

// loopbackHost reports whether host is a loopback IP, localhost, or a
// *.localhost name (RFC 6761), which browsers resolve to loopback. The
// sign-in browser tests serve api.app2it.localhost.
func loopbackHost(host string) bool {
	host = strings.ToLower(host)
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// WithBrowserSessions enables cookie authentication alongside bearer-only CLI calls.
func WithBrowserSessions(b *BrowserSessions) Option { return func(o *options) { o.browser = b } }

func (b *BrowserSessions) issue(w http.ResponseWriter, r *http.Request, u *models.User) error {
	if !b.opts.Enabled || !u.Active() || u.IsService {
		return auth.ErrInvalidToken
	}
	now := b.now().UTC().Truncate(time.Microsecond)
	secret := randomToken()
	s := &models.Session{ID: ids.New("ses"), UserID: u.ID, TokenHash: hashSecret(secret), CreatedAt: now, ExpiresAt: now.Add(b.opts.MaxLifetime), LastActivityAt: &now}
	if err := b.store.CreateSession(r.Context(), s); err != nil {
		return fmt.Errorf("create browser session: %w", err)
	}
	http.SetCookie(w, &http.Cookie{Name: "app2it_session", Path: "/auth", Value: "", MaxAge: -1, HttpOnly: true, Secure: b.secure, SameSite: http.SameSiteLaxMode})
	http.SetCookie(w, &http.Cookie{Name: b.cookieName(), Path: "/", Value: secret, MaxAge: int(b.opts.MaxLifetime.Seconds()), HttpOnly: true, Secure: b.secure, SameSite: http.SameSiteLaxMode})
	return nil
}

func (b *BrowserSessions) hasCookie(r *http.Request) bool {
	for _, c := range r.Cookies() {
		if b != nil && c.Name == b.cookieName() {
			return true
		}
	}
	return false
}

func (b *BrowserSessions) active(ctx context.Context, hash string) (*models.User, *models.Session, error) {
	s, err := b.store.GetActiveSession(ctx, hash, b.now(), b.opts.IdleTimeout)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil, auth.ErrInvalidToken
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read browser session: %w", err)
	}
	u, err := b.store.GetUserByID(ctx, s.UserID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil, auth.ErrInvalidToken
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read browser user: %w", err)
	}
	if !u.Active() {
		return nil, nil, auth.ErrUserDisabled
	}
	if u.IsService {
		return nil, nil, auth.ErrInvalidToken
	}
	return u, s, nil
}

func (b *BrowserSessions) resolve(r *http.Request) (*models.User, *models.Session, string, error) {
	if b == nil || !b.opts.Enabled || len(r.Header.Values("Authorization")) != 0 {
		return nil, nil, "", auth.ErrInvalidToken
	}
	var secret string
	count := 0
	for _, c := range r.Cookies() {
		if c.Name == b.cookieName() {
			secret = c.Value
			count++
		}
	}
	if count != 1 || secret == "" || len(secret) > 128 {
		return nil, nil, "", auth.ErrInvalidToken
	}
	u, s, err := b.active(r.Context(), hashSecret(secret))
	return u, s, secret, err
}

func (b *BrowserSessions) validOrigin(r *http.Request) bool {
	origins := r.Header.Values("Origin")
	return len(origins) == 1 && origins[0] == b.opts.PublicURL
}

func (b *BrowserSessions) validCSRF(r *http.Request, secret string) bool {
	values := r.Header.Values("X-App2it-CSRF")
	return b.validOrigin(r) && len(values) == 1 && subtle.ConstantTimeCompare([]byte(values[0]), []byte(csrfToken(secret))) == 1
}

type browserContextKey struct{}
type browserIdentity struct {
	sessions *BrowserSessions
	hash     string
}

// browserAuthorized is also used on long-lived streams, where middleware ran
// before logout, account disablement or a team grant change.
func browserAuthorized(r *http.Request, project *models.Project) bool {
	identity, ok := r.Context().Value(browserContextKey{}).(browserIdentity)
	if !ok {
		return true
	}
	u, _, err := identity.sessions.active(r.Context(), identity.hash)
	if err != nil {
		return false
	}
	current, err := identity.sessions.store.GetProjectBySlug(r.Context(), project.Slug)
	if err != nil || current.ID != project.ID {
		return false
	}
	role, err := projectRole(r.Context(), identity.sessions.store, u, current)
	return err == nil && role >= models.RoleViewer
}
