package api

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/app2it/app2it/internal/ids"
	"github.com/app2it/app2it/pkg/appauth"
	"github.com/app2it/app2it/pkg/auth"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

// Appit-managed authentication (DECISIONS.md D86;
// docs/design/app2it-managed-authentication.md, "MA1 design").

// AppAuthOptions configure the managed-authentication endpoints.
type AppAuthOptions struct {
	Domain    string                // platform wildcard domain, e.g. "apps.example.com"
	PublicURL string                // the control plane's origin, "https://api.<domain>"
	Seals     appauth.SealKeySource // nil when routing is not configured
	Keys      *appauth.KeyRing
	Browser   *BrowserSessions
	SSO       bool // single sign-on is configured
	// AppOrigin is an app host's origin; "https://<host>" when nil. The
	// browser tests serve app hosts over http on a loopback port.
	AppOrigin func(host string) string
	// TokenLifetime is the identity token lifetime; appauth.TokenLifetime
	// when zero, and never longer. The browser tests shorten it.
	TokenLifetime time.Duration
}

const (
	appAuthRequestTTL = 10 * time.Minute
	appAuthCodeTTL    = 60 * time.Second
)

type appAuthHandler struct {
	store store.Store
	opts  AppAuthOptions
	now   func() time.Time
}

// NewAppAuthHandler serves /_app2it/ on app hosts (through the edge),
// /auth/app/authorize on the API host, and the JWKS.
func NewAppAuthHandler(st store.Store, opts AppAuthOptions) http.Handler {
	opts.PublicURL = strings.TrimSuffix(opts.PublicURL, "/")
	if opts.AppOrigin == nil {
		opts.AppOrigin = func(host string) string { return "https://" + host }
	}
	if opts.TokenLifetime <= 0 || opts.TokenLifetime > appauth.TokenLifetime {
		opts.TokenLifetime = appauth.TokenLifetime
	}
	h := &appAuthHandler{store: st, opts: opts, now: time.Now}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/app2it/jwks.json", h.jwks)
	mux.HandleFunc("GET /_app2it/start", h.start)
	mux.HandleFunc("GET /_app2it/callback", h.callback)
	mux.HandleFunc("POST /_app2it/logout", h.logout)
	// The earlier paths, for edge functions and SDK copies from before the rename.
	mux.HandleFunc("GET /.well-known/appit/jwks.json", h.jwks)
	mux.HandleFunc("GET /_appit/start", h.start)
	mux.HandleFunc("GET /_appit/callback", h.callback)
	mux.HandleFunc("POST /_appit/logout", h.logout)
	mux.HandleFunc("GET /auth/app/authorize", h.authorize)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/app2it/jwks.json" && r.URL.Path != "/.well-known/appit/jwks.json" {
			w.Header().Set("Cache-Control", "no-store")
		}
		mux.ServeHTTP(w, r)
	})
}

func (h *appAuthHandler) jwks(w http.ResponseWriter, r *http.Request) {
	if h.opts.Keys == nil {
		writeJSON(w, http.StatusNotFound, apiError{"appit-managed authentication is not configured"})
		return
	}
	set, err := h.opts.Keys.JWKS(r.Context())
	if err != nil {
		internalError(w, "app auth jwks", err)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=300")
	writeJSON(w, http.StatusOK, set)
}

// edgeRequest checks that r came through the edge for its X-Forwarded-Host
// and returns that host and the seal keys. It writes the refusal itself.
func (h *appAuthHandler) edgeRequest(w http.ResponseWriter, r *http.Request) (string, appauth.SealKeys, bool) {
	if h.opts.Seals == nil || h.opts.Keys == nil {
		page(w, http.StatusServiceUnavailable, "Sign-in unavailable", "Sign-in is temporarily unavailable. Try again shortly.", nil)
		return "", appauth.SealKeys{}, false
	}
	hosts := r.Header.Values("X-Forwarded-Host")
	assertions := r.Header.Values(appauth.EdgeHeader)
	if len(assertions) == 0 {
		// An edge function from before the rename, until it's redeployed.
		assertions = r.Header.Values(appauth.EarlierEdgeHeader)
	}
	keys, err := h.opts.Seals.AppAuthSealKeys(r.Context())
	if err != nil {
		log.Printf("[appauth] seal keys: %v", err)
		page(w, http.StatusServiceUnavailable, "Sign-in unavailable", "Sign-in is temporarily unavailable. Try again shortly.", nil)
		return "", appauth.SealKeys{}, false
	}
	if len(hosts) != 1 || len(assertions) != 1 || !appauth.VerifyEdgeAssertion(keys, hosts[0], assertions[0], h.now()) {
		page(w, http.StatusForbidden, "Forbidden", "This request did not come through app2it.", nil)
		return "", appauth.SealKeys{}, false
	}
	return strings.ToLower(hosts[0]), keys, true
}

// protectedProject resolves an app host to its protected project: the live
// host "<slug>", "<slug>--next", or a current preview label.
func (h *appAuthHandler) protectedProject(ctx context.Context, host string) (*models.Project, error) {
	label, ok := strings.CutSuffix(host, "."+h.opts.Domain)
	if !ok || label == "" || strings.Contains(label, ".") {
		return nil, store.ErrNotFound
	}
	var project *models.Project
	if p, err := h.store.GetProjectBySlug(ctx, label); err == nil {
		project = p
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if slug, ok := strings.CutSuffix(label, "--next"); project == nil && ok {
		if p, err := h.store.GetProjectBySlug(ctx, slug); err == nil {
			project = p
		} else if !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
	}
	for i := strings.Index(label, "--"); project == nil && i > 0; {
		if p, err := h.store.GetProjectBySlug(ctx, label[:i]); err == nil {
			previews, err := h.store.ListPreviews(ctx, p.ID)
			if err != nil {
				return nil, err
			}
			for _, pv := range previews {
				if pv.Label == label {
					project = p
				}
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		next := strings.Index(label[i+2:], "--")
		if next < 0 {
			break
		}
		i += 2 + next
	}
	if project == nil || project.DeletedAt != nil {
		return nil, store.ErrNotFound
	}
	policy, err := h.store.GetAppAuthPolicy(ctx, project.ID)
	if err != nil {
		return nil, err
	}
	if !policy.Protected {
		return nil, store.ErrNotFound
	}
	return project, nil
}

// hostProject combines edgeRequest and protectedProject for /_app2it/ routes.
func (h *appAuthHandler) hostProject(w http.ResponseWriter, r *http.Request) (string, appauth.SealKeys, *models.Project, bool) {
	host, keys, ok := h.edgeRequest(w, r)
	if !ok {
		return "", keys, nil, false
	}
	p, err := h.protectedProject(r.Context(), host)
	if errors.Is(err, store.ErrNotFound) {
		page(w, http.StatusNotFound, "Not found", "This app does not use app2it sign-in.", nil)
		return "", keys, nil, false
	}
	if err != nil {
		log.Printf("[appauth] resolve %s: %v", host, err)
		page(w, http.StatusInternalServerError, "Sign-in failed", "Something went wrong. Try again.", nil)
		return "", keys, nil, false
	}
	return host, keys, p, true
}

func (h *appAuthHandler) start(w http.ResponseWriter, r *http.Request) {
	host, _, p, ok := h.hostProject(w, r)
	if !ok {
		return
	}
	next := r.URL.Query().Get("next")
	if !appauth.ValidNext(next) {
		next = "/"
	}
	state := randomToken()
	now := h.now().UTC()
	req := &models.AppAuthRequest{ID: ids.New("aar"), ProjectID: p.ID, Host: host, Next: next,
		StateHash: hashSecret(state), CreatedAt: now, ExpiresAt: now.Add(appAuthRequestTTL)}
	if err := h.store.CreateAppAuthRequest(r.Context(), req); err != nil {
		log.Printf("[appauth] create request for %s: %v", host, err)
		page(w, http.StatusInternalServerError, "Sign-in failed", "Something went wrong. Try again.", nil)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: appauth.StateCookieName, Value: state, Path: "/", MaxAge: int(appAuthRequestTTL.Seconds()),
		Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, h.opts.PublicURL+"/auth/app/authorize?txn="+url.QueryEscape(req.ID), http.StatusFound)
}

func (h *appAuthHandler) authorize(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	txn := r.URL.Query().Get("txn")
	req, err := h.store.GetAppAuthRequest(ctx, txn)
	if err != nil {
		page(w, http.StatusBadRequest, "Sign-in expired", "This sign-in expired or was already used. Go back to the app and try again.", nil)
		return
	}
	user, sess, secret, err := h.opts.Browser.resolve(r)
	if errors.Is(err, auth.ErrUserDisabled) {
		page(w, http.StatusForbidden, "No access", "Your app2it account is disabled. Ask your platform admin.", nil)
		return
	}
	if err != nil {
		if !h.opts.SSO {
			page(w, http.StatusServiceUnavailable, "Sign-in unavailable", "Single sign-on is not configured on this platform.", nil)
			return
		}
		http.Redirect(w, r, "/auth/login?return_to="+url.QueryEscape("/auth/app/authorize?txn="+txn), http.StatusFound)
		return
	}
	// Using an app is activity for the app2it session's idle timer (D86).
	if _, err := h.store.TouchActiveSession(ctx, hashSecret(secret), h.opts.Browser.now(), h.opts.Browser.opts.IdleTimeout); err != nil {
		http.Redirect(w, r, "/auth/login?return_to="+url.QueryEscape("/auth/app/authorize?txn="+txn), http.StatusFound)
		return
	}
	p, err := h.store.GetProjectByID(ctx, req.ProjectID)
	if err != nil {
		page(w, http.StatusBadRequest, "Sign-in expired", "This app is no longer available.", nil)
		return
	}
	roles, ok := h.access(w, r, user, p, req.Host)
	if !ok || len(roles) == 0 {
		return
	}
	code := randomToken()
	now := h.now().UTC()
	err = h.store.AuthorizeAppAuthRequest(ctx, &models.AppAuthRequest{ID: req.ID, UserID: user.ID, SessionID: sess.ID,
		SessionExpiresAt: sess.ExpiresAt, CodeHash: hashSecret(code), CodeExpiresAt: now.Add(appAuthCodeTTL)})
	if err != nil {
		page(w, http.StatusBadRequest, "Sign-in expired", "This sign-in expired or was already used. Go back to the app and try again.", nil)
		return
	}
	http.Redirect(w, r, h.opts.AppOrigin(req.Host)+"/_app2it/callback?code="+url.QueryEscape(code), http.StatusFound)
}

// access returns user's app roles on protected project p. With no access it
// records the refusal, shows the refusal page and returns no roles.
func (h *appAuthHandler) access(w http.ResponseWriter, r *http.Request, user *models.User, p *models.Project, host string) ([]string, bool) {
	ctx := r.Context()
	policy, err := h.store.GetAppAuthPolicy(ctx, p.ID)
	if err != nil || !policy.Protected || p.DeletedAt != nil {
		page(w, http.StatusNotFound, "Not found", "This app does not use app2it sign-in.", nil)
		return nil, false
	}
	management, err := projectRole(ctx, h.store, user, p)
	if err != nil {
		log.Printf("[appauth] role of %s on %s: %v", user.Email, p.Slug, err)
		page(w, http.StatusInternalServerError, "Sign-in failed", "Something went wrong. Try again.", nil)
		return nil, false
	}
	roles, err := appauth.Roles(ctx, h.store, user, p, management)
	if err != nil {
		log.Printf("[appauth] access of %s to %s: %v", user.Email, p.Slug, err)
		page(w, http.StatusInternalServerError, "Sign-in failed", "Something went wrong. Try again.", nil)
		return nil, false
	}
	if len(roles) == 0 {
		recordAction(h.store, &models.AuditEvent{ID: ids.New("aud"), ActorID: user.ID, ActorEmail: user.Email, Source: clientIP(r),
			Action: models.AuditAppSignInDenied, TargetType: "project", TargetID: p.ID, Detail: map[string]string{"host": host}})
		page(w, http.StatusForbidden, "No access", "You don't have access to "+host+". Ask the app's owner for access.", nil)
		return nil, true
	}
	return roles, true
}

func (h *appAuthHandler) callback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	host, keys, ok := h.edgeRequest(w, r)
	if !ok {
		return
	}
	expired := func() {
		page(w, http.StatusBadRequest, "Sign-in expired", "This sign-in could not be completed. Go back to the app and try again.", nil)
	}
	code := r.URL.Query().Get("code")
	if code == "" {
		expired()
		return
	}
	req, err := h.store.TakeAppAuthCode(ctx, hashSecret(code))
	if err != nil {
		expired()
		return
	}
	state, err := r.Cookie(appauth.StateCookieName)
	if err != nil || req.Host != host || hashSecret(state.Value) != req.StateHash {
		expired()
		return
	}
	user, err := h.store.GetUserByID(ctx, req.UserID)
	if err != nil {
		expired()
		return
	}
	p, err := h.store.GetProjectByID(ctx, req.ProjectID)
	if err != nil {
		expired()
		return
	}
	roles, ok := h.access(w, r, user, p, host)
	if !ok || len(roles) == 0 {
		return
	}
	now := h.now().UTC()
	exp := now.Add(h.opts.TokenLifetime)
	if req.SessionExpiresAt.Before(exp) {
		exp = req.SessionExpiresAt
	}
	if !exp.After(now) {
		expired()
		return
	}
	signer, err := h.opts.Keys.Signer(ctx)
	if err != nil {
		log.Printf("[appauth] signer: %v", err)
		page(w, http.StatusServiceUnavailable, "Sign-in unavailable", "Sign-in is temporarily unavailable. Try again shortly.", nil)
		return
	}
	token, err := signer.Mint(appauth.Claims{Issuer: h.opts.PublicURL, Audience: appauth.Audience(p.ID), Host: host,
		Subject: user.ID, Email: user.Email, Name: user.Name, Roles: roles, IssuedAt: now.Unix(), Expiry: exp.Unix(),
		ID: ids.New("apt"), SessionID: req.SessionID, Version: appauth.TokenVersion})
	if err != nil {
		log.Printf("[appauth] mint: %v", err)
		page(w, http.StatusInternalServerError, "Sign-in failed", "Something went wrong. Try again.", nil)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: appauth.CookieName, Value: appauth.Seal(keys, host, token), Path: "/",
		MaxAge: int(exp.Sub(now).Seconds()), Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	http.SetCookie(w, &http.Cookie{Name: appauth.StateCookieName, Value: "", Path: "/", MaxAge: -1, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	// Usage analytics counts people per day (D91); never block sign-in on it.
	if err := h.store.RecordAppVisit(ctx, p.ID, user.ID, now); err != nil {
		log.Printf("[appauth] record visit: %v", err)
	}
	if first, err := h.store.MarkAppSignIn(ctx, req.SessionID, host); err != nil {
		log.Printf("[appauth] mark sign-in: %v", err)
	} else if first {
		recordAction(h.store, &models.AuditEvent{ID: ids.New("aud"), ActorID: user.ID, ActorEmail: user.Email, Source: clientIP(r),
			Action: models.AuditAppSignIn, TargetType: "project", TargetID: p.ID, Detail: map[string]string{"host": host}})
	}
	http.Redirect(w, r, req.Next, http.StatusFound)
}

func (h *appAuthHandler) logout(w http.ResponseWriter, r *http.Request) {
	host, keys, p, ok := h.hostProject(w, r)
	if !ok {
		return
	}
	if origins := r.Header.Values("Origin"); len(origins) != 1 || origins[0] != h.opts.AppOrigin(host) {
		page(w, http.StatusForbidden, "Forbidden", "Sign out from the app's own page.", nil)
		return
	}
	if c, err := r.Cookie(appauth.CookieName); err == nil {
		if token, ok := appauth.Unseal(keys, host, c.Value); ok {
			set, err := h.opts.Keys.JWKS(r.Context())
			if err == nil {
				if claims, err := appauth.Verify(token, set, appauth.Expect{Issuer: h.opts.PublicURL, Audience: appauth.Audience(p.ID), Host: host}, h.now()); err == nil {
					recordAction(h.store, &models.AuditEvent{ID: ids.New("aud"), ActorID: claims.Subject, ActorEmail: claims.Email, Source: clientIP(r),
						Action: models.AuditAppLogout, TargetType: "project", TargetID: p.ID, Detail: map[string]string{"host": host}})
				}
			}
		}
	}
	http.SetCookie(w, &http.Cookie{Name: appauth.CookieName, Value: "", Path: "/", MaxAge: -1, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	page(w, http.StatusOK, "Signed out", "You are signed out of "+host+". To sign out of app2it everywhere, sign out in the app2it console at "+h.opts.PublicURL+"/console/.", nil)
}
