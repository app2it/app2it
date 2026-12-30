package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/app2it/app2it/internal/ids"
	"github.com/app2it/app2it/pkg/appauth"
	"github.com/app2it/app2it/pkg/auth"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

type fixedSeals struct{ keys appauth.SealKeys }

func (f fixedSeals) AppAuthSealKeys(context.Context) (appauth.SealKeys, error) { return f.keys, nil }

type appAuthFixture struct {
	t       *testing.T
	st      *store.MemStore
	h       http.Handler
	seals   appauth.SealKeys
	ring    *appauth.KeyRing
	browser *BrowserSessions
	ada     *models.User
	cookie  *http.Cookie // ada's app2it browser session
}

const appDomain = "example.test"
const appAPI = "https://api.example.test"

func newAppAuthFixture(t *testing.T) *appAuthFixture { return newAppAuthFixtureWith(t, nil) }

func newAppAuthFixtureWith(t *testing.T, configure func(*AppAuthOptions)) *appAuthFixture {
	return newAppAuthFixtureWrapped(t, configure, nil)
}

// newAppAuthFixtureWrapped is newAppAuthFixtureWith with the handler's store
// wrapped; the fixture still seeds and reads the underlying MemStore.
func newAppAuthFixtureWrapped(t *testing.T, configure func(*AppAuthOptions), wrap func(*store.MemStore) store.Store) *appAuthFixture {
	t.Helper()
	ctx := context.Background()
	st := store.NewMemStore()
	ada, _, err := auth.CreateUser(ctx, st, "ada@example.test", "Ada", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateProject(ctx, &models.Project{ID: "prj_1", Slug: "lantern", DefaultBranch: "main"}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateProject(ctx, &models.Project{ID: "prj_2", Slug: "kite", DefaultBranch: "main"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetAppProtection(ctx, "prj_1", true, nil); err != nil {
		t.Fatal(err)
	}
	if err := st.SetAppGrant(ctx, &models.AppGrant{ProjectID: "prj_1", SubjectType: models.AppGrantUser, SubjectID: ada.ID, Role: "admin"}, true, nil); err != nil {
		t.Fatal(err)
	}
	browser, err := NewBrowserSessions(st, BrowserOptions{Enabled: true, PublicURL: appAPI})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	if err := browser.issue(w, httptest.NewRequest("GET", "/auth/callback", nil), ada); err != nil {
		t.Fatal(err)
	}
	var cookie *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == hostCookie(browserSessionCookie, true) {
			cookie = c
		}
	}
	ring := appauth.NewKeyRing(st)
	if err := ring.Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	seals := appauth.SealKeys{Current: strings.Repeat("e", 64)}
	opts := AppAuthOptions{Domain: appDomain, PublicURL: appAPI, Seals: fixedSeals{seals}, Keys: ring, Browser: browser, SSO: true}
	if configure != nil {
		configure(&opts)
	}
	var hs store.Store = st
	if wrap != nil {
		hs = wrap(st)
	}
	h := NewAppAuthHandler(hs, opts)
	return &appAuthFixture{t: t, st: st, h: h, seals: seals, ring: ring, browser: browser, ada: ada, cookie: cookie}
}

// edge sends a request as the edge would for host: with X-Forwarded-Host and
// a fresh X-App2it-Edge.
func (f *appAuthFixture) edge(method, host, target string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, nil)
	for _, c := range cookies {
		r.AddCookie(c)
	}
	return f.edgeRequest(r, host)
}

// edgeRequest serves a prepared request as the edge would for host.
func (f *appAuthFixture) edgeRequest(r *http.Request, host string) *httptest.ResponseRecorder {
	r.Header.Set("X-Forwarded-Host", host)
	r.Header.Set(appauth.EdgeHeader, appauth.EdgeAssertion(f.seals, host, time.Now()))
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}

func (f *appAuthFixture) api(method, target string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, nil)
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}

func cookieNamed(w *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func TestAppAuthRefusesRequestsWithoutTheEdge(t *testing.T) {
	f := newAppAuthFixture(t)
	r := httptest.NewRequest("GET", "/_app2it/start?next=/", nil)
	r.Header.Set("X-Forwarded-Host", "lantern.example.test")
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("no edge header: %d", w.Code)
	}
	r.Header.Set(appauth.EdgeHeader, appauth.EdgeAssertion(f.seals, "kite.example.test", time.Now()))
	w = httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("assertion for another host: %d", w.Code)
	}
	if w := f.edge("GET", "kite.example.test", "/_app2it/start?next=/"); w.Code != http.StatusNotFound {
		t.Fatalf("unprotected project: %d", w.Code)
	}
	if w := f.edge("GET", "nowhere.example.test", "/_app2it/start?next=/"); w.Code != http.StatusNotFound {
		t.Fatalf("unknown host: %d", w.Code)
	}
	if w := f.edge("GET", "lantern.other.test", "/_app2it/start?next=/"); w.Code != http.StatusNotFound {
		t.Fatalf("host outside the platform domain: %d", w.Code)
	}
}

func TestAppAuthJWKS(t *testing.T) {
	f := newAppAuthFixture(t)
	w := f.api("GET", "/.well-known/app2it/jwks.json")
	var set jose.JSONWebKeySet
	if err := json.Unmarshal(w.Body.Bytes(), &set); w.Code != 200 || err != nil || len(set.Keys) != 1 || !set.Keys[0].IsPublic() {
		t.Fatalf("jwks: %d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), `"d"`) {
		t.Fatal("the JWKS exposes a private key")
	}
	if cc := w.Header().Get("Cache-Control"); cc != "public, max-age=300" {
		t.Fatalf("cache-control = %q", cc)
	}
}

func TestAppAuthResolvesNextAndPreviewHosts(t *testing.T) {
	f := newAppAuthFixture(t)
	ctx := context.Background()
	if _, err := f.st.TouchPreview(ctx, "prj_1", "lantern", "feature/x", time.Now()); err != nil { // label lantern--feature-x
		t.Fatal(err)
	}
	for _, host := range []string{"lantern.example.test", "lantern--next.example.test", "lantern--feature-x.example.test"} {
		if w := f.edge("GET", host, "/_app2it/start?next=/"); w.Code != http.StatusFound {
			t.Errorf("%s: %d %s", host, w.Code, w.Body)
		}
	}
	if w := f.edge("GET", "lantern--nope.example.test", "/_app2it/start?next=/"); w.Code != http.StatusNotFound {
		t.Errorf("unknown preview: %d", w.Code)
	}
}

func TestAppAuthStart(t *testing.T) {
	f := newAppAuthFixture(t)
	w := f.edge("GET", "lantern.example.test", "/_app2it/start?next=%2Fcart%3Fx%3D1")
	if w.Code != http.StatusFound {
		t.Fatalf("start: %d %s", w.Code, w.Body)
	}
	loc, _ := url.Parse(w.Header().Get("Location"))
	if loc.Scheme+"://"+loc.Host != appAPI || loc.Path != "/auth/app/authorize" || loc.Query().Get("txn") == "" {
		t.Fatalf("location = %s", loc)
	}
	state := cookieNamed(w, appauth.StateCookieName)
	if state == nil || state.Value == "" || !state.Secure || !state.HttpOnly || state.Path != "/" || state.Domain != "" ||
		state.SameSite != http.SameSiteLaxMode || state.MaxAge != 600 {
		t.Fatalf("state cookie = %+v", state)
	}
	req, err := f.st.GetAppAuthRequest(context.Background(), loc.Query().Get("txn"))
	if err != nil || req.Host != "lantern.example.test" || req.Next != "/cart?x=1" || req.StateHash != hashSecret(state.Value) || req.ProjectID != "prj_1" {
		t.Fatalf("request = %+v, %v", req, err)
	}
	if strings.Contains(w.Header().Get("Location"), state.Value) {
		t.Fatal("the state value is in the redirect URL")
	}
	// A foreign or malformed next falls back to "/".
	for _, bad := range []string{"https%3A%2F%2Fevil.example", "%2F%2Fevil.example", "%2F%5Cevil"} {
		w := f.edge("GET", "lantern.example.test", "/_app2it/start?next="+bad)
		loc, _ := url.Parse(w.Header().Get("Location"))
		if req, err := f.st.GetAppAuthRequest(context.Background(), loc.Query().Get("txn")); err != nil || req.Next != "/" {
			t.Fatalf("next %s kept: %+v, %v", bad, req, err)
		}
	}
}

// startTxn runs /_app2it/start for host and returns the transaction ID and
// the state cookie.
func (f *appAuthFixture) startTxn(host, next string) (string, *http.Cookie) {
	w := f.edge("GET", host, "/_app2it/start?next="+url.QueryEscape(next))
	loc, _ := url.Parse(w.Header().Get("Location"))
	return loc.Query().Get("txn"), cookieNamed(w, appauth.StateCookieName)
}

func TestAppAuthAuthorize(t *testing.T) {
	f := newAppAuthFixture(t)
	txn, _ := f.startTxn("lantern.example.test", "/cart")

	// Without an app2it session, sign in first and come back.
	w := f.api("GET", "/auth/app/authorize?txn="+txn)
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/auth/login?return_to="+url.QueryEscape("/auth/app/authorize?txn="+txn) {
		t.Fatalf("no session: %d %s", w.Code, w.Header().Get("Location"))
	}

	w = f.api("GET", "/auth/app/authorize?txn="+txn, f.cookie)
	loc, _ := url.Parse(w.Header().Get("Location"))
	if w.Code != http.StatusFound || loc.Scheme != "https" || loc.Host != "lantern.example.test" || loc.Path != "/_app2it/callback" || loc.Query().Get("code") == "" {
		t.Fatalf("authorize: %d %s", w.Code, loc)
	}
	// The transaction is used up.
	if w := f.api("GET", "/auth/app/authorize?txn="+txn, f.cookie); w.Code != http.StatusBadRequest {
		t.Fatalf("reuse: %d", w.Code)
	}
	if w := f.api("GET", "/auth/app/authorize?txn=aar_unknown", f.cookie); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown txn: %d", w.Code)
	}
}

func TestAppAuthAuthorizeRefusesWithoutAccess(t *testing.T) {
	f := newAppAuthFixture(t)
	ctx := context.Background()
	if err := f.st.SetAppGrant(ctx, &models.AppGrant{ProjectID: "prj_1", SubjectType: models.AppGrantUser, SubjectID: f.ada.ID, Role: "admin"}, false, nil); err != nil {
		t.Fatal(err)
	}
	txn, _ := f.startTxn("lantern.example.test", "/")
	w := f.api("GET", "/auth/app/authorize?txn="+txn, f.cookie)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "lantern.example.test") || strings.Contains(w.Body.String(), "ada@") {
		t.Fatalf("refusal: %d %s", w.Code, w.Body)
	}
	events, _ := f.st.ListTargetAuditEvents(ctx, "project", "prj_1", 5)
	if len(events) == 0 || events[0].Action != models.AuditAppSignInDenied || events[0].ActorID == "" || events[0].ActorEmail != "" || events[0].Detail["host"] != "lantern.example.test" {
		t.Fatalf("denial audit: %+v", events)
	}
}

func TestAppAuthAuthorizeWithoutSSO(t *testing.T) {
	f := newAppAuthFixture(t)
	f.h = NewAppAuthHandler(f.st, AppAuthOptions{Domain: appDomain, PublicURL: appAPI, Seals: fixedSeals{f.seals}, Keys: f.ring, Browser: f.browser, SSO: false})
	txn, _ := f.startTxn("lantern.example.test", "/")
	if w := f.api("GET", "/auth/app/authorize?txn="+txn); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("no SSO: %d", w.Code)
	}
}

// signIn runs the whole flow for host and returns the callback response.
func (f *appAuthFixture) signIn(host, next string) *httptest.ResponseRecorder {
	txn, state := f.startTxn(host, next)
	w := f.api("GET", "/auth/app/authorize?txn="+txn, f.cookie)
	loc, _ := url.Parse(w.Header().Get("Location"))
	return f.edge("GET", host, "/_app2it/callback?code="+url.QueryEscape(loc.Query().Get("code")), state)
}

func TestAppAuthCallbackIssuesTheSealedToken(t *testing.T) {
	f := newAppAuthFixture(t)
	w := f.signIn("lantern.example.test", "/cart?x=1")
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/cart?x=1" {
		t.Fatalf("callback: %d %s %s", w.Code, w.Header().Get("Location"), w.Body)
	}
	c := cookieNamed(w, appauth.CookieName)
	if c == nil || !c.Secure || !c.HttpOnly || c.Path != "/" || c.Domain != "" || c.SameSite != http.SameSiteLaxMode || c.MaxAge <= 0 || c.MaxAge > 15*60 {
		t.Fatalf("auth cookie = %+v", c)
	}
	if s := cookieNamed(w, appauth.StateCookieName); s == nil || s.MaxAge >= 0 {
		t.Fatalf("state cookie not cleared: %+v", s)
	}
	jwt, ok := appauth.Unseal(f.seals, "lantern.example.test", c.Value)
	if !ok {
		t.Fatal("cookie is not sealed for the host")
	}
	set, _ := f.ring.JWKS(context.Background())
	claims, err := appauth.Verify(jwt, set, appauth.Expect{Issuer: appAPI, Audience: appauth.Audience("prj_1"), Host: "lantern.example.test"}, time.Now())
	if err != nil || claims.Subject != f.ada.ID || claims.Email != "ada@example.test" || claims.Name != "Ada" ||
		len(claims.Roles) != 1 || claims.Roles[0] != "admin" || claims.SessionID == "" || claims.ID == "" {
		t.Fatalf("claims = %+v, %v", claims, err)
	}
	events, _ := f.st.ListTargetAuditEvents(context.Background(), "project", "prj_1", 5)
	if len(events) != 1 || events[0].Action != models.AuditAppSignIn || events[0].ActorID != f.ada.ID {
		t.Fatalf("sign-in audit: %+v", events)
	}
	// A renewal in the same app2it session is not audited again.
	f.signIn("lantern.example.test", "/")
	if events, _ := f.st.ListTargetAuditEvents(context.Background(), "project", "prj_1", 5); len(events) != 1 {
		t.Fatalf("renewal was audited: %+v", events)
	}
	for _, secret := range []string{c.Value, jwt} {
		for _, e := range events {
			for _, v := range e.Detail {
				if strings.Contains(v, secret) {
					t.Fatal("a token reached the audit log")
				}
			}
		}
	}
}

type visitFailStore struct{ *store.MemStore }

func (visitFailStore) RecordAppVisit(context.Context, string, string, time.Time) error {
	return errors.New("visit write failed")
}

func TestAppAuthCallbackRecordsOneVisitPerPersonPerDay(t *testing.T) {
	f := newAppAuthFixture(t)
	ctx := context.Background()
	start := time.Now().UTC()
	check := func(when string) {
		t.Helper()
		counts, distinct, err := f.st.AppVisitCounts(ctx, "prj_1", start, time.Now().UTC())
		if err != nil || distinct != 1 || len(counts) == 0 {
			t.Fatalf("%s: visits = %+v %d %v, want one person", when, counts, distinct, err)
		}
		for _, c := range counts {
			if c.People != 1 {
				t.Fatalf("%s: day %v has %d people, want 1", when, c.Day, c.People)
			}
		}
	}
	if w := f.signIn("lantern.example.test", "/"); w.Code != http.StatusFound {
		t.Fatalf("callback: %d", w.Code)
	}
	check("first sign-in")
	if w := f.signIn("lantern.example.test", "/"); w.Code != http.StatusFound {
		t.Fatalf("second callback: %d", w.Code)
	}
	check("second sign-in")
}

func TestAppAuthCallbackSurvivesFailedVisitWrite(t *testing.T) {
	f := newAppAuthFixtureWrapped(t, nil, func(m *store.MemStore) store.Store { return visitFailStore{m} })
	start := time.Now().UTC()
	w := f.signIn("lantern.example.test", "/cart")
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/cart" {
		t.Fatalf("callback: %d %s", w.Code, w.Header().Get("Location"))
	}
	if c := cookieNamed(w, appauth.CookieName); c == nil || c.MaxAge <= 0 {
		t.Fatalf("auth cookie = %+v", c)
	}
	if _, distinct, err := f.st.AppVisitCounts(context.Background(), "prj_1", start, time.Now().UTC()); err != nil || distinct != 0 {
		t.Fatalf("visits = %d %v, want none", distinct, err)
	}
}

func TestAppAuthCallbackRejectsReplayAndMismatch(t *testing.T) {
	f := newAppAuthFixture(t)
	txn, state := f.startTxn("lantern.example.test", "/")
	w := f.api("GET", "/auth/app/authorize?txn="+txn, f.cookie)
	loc, _ := url.Parse(w.Header().Get("Location"))
	code := loc.Query().Get("code")
	callback := "/_app2it/callback?code=" + url.QueryEscape(code)

	// Login CSRF: no state cookie, or someone else's.
	if w := f.edge("GET", "lantern.example.test", callback); w.Code != http.StatusBadRequest {
		t.Fatalf("no state cookie: %d", w.Code)
	}
	// The failed attempt used the code up (single use), so start again.
	txn, state = f.startTxn("lantern.example.test", "/")
	w = f.api("GET", "/auth/app/authorize?txn="+txn, f.cookie)
	loc, _ = url.Parse(w.Header().Get("Location"))
	callback = "/_app2it/callback?code=" + url.QueryEscape(loc.Query().Get("code"))
	wrong := &http.Cookie{Name: appauth.StateCookieName, Value: "someone-else"}
	if w := f.edge("GET", "lantern.example.test", callback, wrong); w.Code != http.StatusBadRequest {
		t.Fatalf("wrong state: %d", w.Code)
	}

	// A code issued for one host does not work on another.
	txn, state = f.startTxn("lantern.example.test", "/")
	w = f.api("GET", "/auth/app/authorize?txn="+txn, f.cookie)
	loc, _ = url.Parse(w.Header().Get("Location"))
	callback = "/_app2it/callback?code=" + url.QueryEscape(loc.Query().Get("code"))
	if _, err := f.st.TouchPreview(context.Background(), "prj_1", "lantern", "b", time.Now()); err != nil { // label lantern--b
		t.Fatal(err)
	}
	if w := f.edge("GET", "lantern--b.example.test", callback, state); w.Code != http.StatusBadRequest {
		t.Fatalf("other host: %d", w.Code)
	}

	// Replay of a used code.
	txn, state = f.startTxn("lantern.example.test", "/")
	w = f.api("GET", "/auth/app/authorize?txn="+txn, f.cookie)
	loc, _ = url.Parse(w.Header().Get("Location"))
	callback = "/_app2it/callback?code=" + url.QueryEscape(loc.Query().Get("code"))
	if w := f.edge("GET", "lantern.example.test", callback, state); w.Code != http.StatusFound {
		t.Fatalf("first use: %d %s", w.Code, w.Body)
	}
	if w := f.edge("GET", "lantern.example.test", callback, state); w.Code != http.StatusBadRequest {
		t.Fatalf("replay: %d", w.Code)
	}
}

func TestAppAuthCallbackRechecksAccess(t *testing.T) {
	f := newAppAuthFixture(t)
	ctx := context.Background()
	txn, state := f.startTxn("lantern.example.test", "/")
	w := f.api("GET", "/auth/app/authorize?txn="+txn, f.cookie)
	loc, _ := url.Parse(w.Header().Get("Location"))
	// Access is removed between authorize and callback.
	if err := f.st.SetAppGrant(ctx, &models.AppGrant{ProjectID: "prj_1", SubjectType: models.AppGrantUser, SubjectID: f.ada.ID, Role: "admin"}, false, nil); err != nil {
		t.Fatal(err)
	}
	w = f.edge("GET", "lantern.example.test", "/_app2it/callback?code="+url.QueryEscape(loc.Query().Get("code")), state)
	if w.Code != http.StatusForbidden || cookieNamed(w, appauth.CookieName) != nil {
		t.Fatalf("callback after removal: %d", w.Code)
	}
}

func TestAppAuthLogout(t *testing.T) {
	f := newAppAuthFixture(t)
	signedIn := cookieNamed(f.signIn("lantern.example.test", "/"), appauth.CookieName)
	post := func(origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/_app2it/logout", nil)
		r.Header.Set("X-Forwarded-Host", "lantern.example.test")
		r.Header.Set(appauth.EdgeHeader, appauth.EdgeAssertion(f.seals, "lantern.example.test", time.Now()))
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		r.AddCookie(signedIn)
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, r)
		return w
	}
	for _, origin := range []string{"", "https://evil.example", "https://kite.example.test"} {
		if w := post(origin); w.Code != http.StatusForbidden || cookieNamed(w, appauth.CookieName) != nil {
			t.Fatalf("origin %q: %d", origin, w.Code)
		}
	}
	w := post("https://lantern.example.test")
	if c := cookieNamed(w, appauth.CookieName); w.Code != http.StatusOK || c == nil || c.MaxAge >= 0 {
		t.Fatalf("logout: %d %+v", w.Code, c)
	}
	if !strings.Contains(w.Body.String(), "lantern.example.test") {
		t.Fatalf("logout page: %s", w.Body)
	}
	events, _ := f.st.ListTargetAuditEvents(context.Background(), "project", "prj_1", 5)
	if len(events) == 0 || events[0].Action != models.AuditAppLogout || events[0].ActorID != f.ada.ID {
		t.Fatalf("logout audit: %+v", events)
	}
	if w := f.edge("GET", "lantern.example.test", "/_app2it/logout"); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET logout: %d", w.Code)
	}
}

func TestAppAuthTestHooks(t *testing.T) {
	f := newAppAuthFixtureWith(t, func(o *AppAuthOptions) {
		o.AppOrigin = func(host string) string { return "http://" + host + ":4191" }
		o.TokenLifetime = time.Minute
	})
	host := "lantern." + appDomain
	txn, state := f.startTxn(host, "/")
	w := f.api("GET", "/auth/app/authorize?txn="+txn, f.cookie)
	loc := w.Header().Get("Location")
	if w.Code != http.StatusFound || !strings.HasPrefix(loc, "http://"+host+":4191/_app2it/callback?code=") {
		t.Fatalf("authorize: %d %s", w.Code, loc)
	}
	cb := f.edge("GET", host, strings.TrimPrefix(loc, "http://"+host+":4191"), state)
	auth := cookieNamed(cb, appauth.CookieName)
	if auth == nil {
		t.Fatalf("callback: %d %s", cb.Code, cb.Body)
	}
	jwt, ok := appauth.Unseal(f.seals, host, auth.Value)
	if !ok {
		t.Fatal("cookie not sealed for host")
	}
	set, _ := f.ring.JWKS(context.Background())
	claims, err := appauth.Verify(jwt, set, appauth.Expect{Issuer: appAPI, Audience: appauth.Audience("prj_1"), Host: host}, time.Now())
	if err != nil || claims.Expiry-claims.IssuedAt != 60 {
		t.Fatalf("lifetime: %+v, %v", claims, err)
	}
	// Logout accepts the configured origin and refuses https://<host>.
	for origin, want := range map[string]int{"http://" + host + ":4191": http.StatusOK, "https://" + host: http.StatusForbidden} {
		req := httptest.NewRequest("POST", "/_app2it/logout", nil)
		req.Header.Set("Origin", origin)
		req.AddCookie(auth)
		if code := f.edgeRequest(req, host).Code; code != want {
			t.Errorf("logout with Origin %s: %d, want %d", origin, code, want)
		}
	}
}

// TestAppAuthTokenLifetimeCap: a TokenLifetime above appauth.TokenLifetime is
// clamped to it; the option may only shorten tokens.
func TestAppAuthTokenLifetimeCap(t *testing.T) {
	f := newAppAuthFixtureWith(t, func(o *AppAuthOptions) { o.TokenLifetime = 2 * time.Hour })
	host := "lantern." + appDomain
	txn, state := f.startTxn(host, "/")
	w := f.api("GET", "/auth/app/authorize?txn="+txn, f.cookie)
	loc := w.Header().Get("Location")
	prefix := "https://" + host
	if w.Code != http.StatusFound || !strings.HasPrefix(loc, prefix+"/_app2it/callback?code=") {
		t.Fatalf("authorize: %d %s", w.Code, loc)
	}
	auth := cookieNamed(f.edge("GET", host, strings.TrimPrefix(loc, prefix), state), appauth.CookieName)
	if auth == nil {
		t.Fatal("callback set no cookie")
	}
	jwt, _ := appauth.Unseal(f.seals, host, auth.Value)
	set, _ := f.ring.JWKS(context.Background())
	claims, err := appauth.Verify(jwt, set, appauth.Expect{Issuer: appAPI, Audience: appauth.Audience("prj_1"), Host: host}, time.Now())
	if err != nil || claims.Expiry-claims.IssuedAt != int64(appauth.TokenLifetime/time.Second) {
		t.Fatalf("lifetime: %+v, %v", claims, err)
	}
}

// An app nobody has shared opens only for its owner: running the platform or
// the organization isn't access to the app.
func TestUnsharedAppOpensOnlyForItsOwner(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemStore()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ev := func() *models.AuditEvent { return &models.AuditEvent{ID: ids.New("aud")} }
	user := func(name string, admin bool) *models.User {
		t.Helper()
		u, _, err := auth.CreateUser(ctx, st, name+"@example.test", name, admin)
		must(err)
		return u
	}
	owner, platformAdmin, orgOwner, teammate := user("owner", false), user("root", true), user("boss", false), user("mate", false)
	must(st.CreateOrg(ctx, &models.Organization{ID: "org_1", Slug: "pay", Name: "Pay"}, ev()))
	must(st.SetOrgMember(ctx, "org_1", orgOwner.ID, models.OrgRoleOwner, ev()))
	must(st.SetOrgMember(ctx, "org_1", teammate.ID, models.OrgRoleMember, ev()))
	must(st.CreateTeam(ctx, &models.Team{ID: "team_1", OrgID: "org_1", Slug: "devs", Name: "Devs"}, ev()))
	must(st.SetTeamMember(ctx, "team_1", teammate.ID, true, ev()))
	owned := &models.Project{ID: "prj_1", Slug: "owned", OrgID: "org_1", OwnerID: owner.ID}
	orphan := &models.Project{ID: "prj_2", Slug: "orphan", OrgID: "org_1"}
	must(st.CreateProject(ctx, owned))
	must(st.CreateProject(ctx, orphan))

	opens := func(p *models.Project) string {
		t.Helper()
		var who []string
		for _, u := range []*models.User{owner, platformAdmin, orgOwner, teammate} {
			role, err := appRole(ctx, st, u, p)
			must(err)
			roles, err := appauth.Roles(ctx, st, u, p, role)
			must(err)
			if len(roles) > 0 {
				who = append(who, u.Name)
			}
		}
		return strings.Join(who, " ")
	}
	if got := opens(owned); got != "owner" {
		t.Errorf("unshared app opens for %q", got)
	}
	if got := opens(orphan); got != "boss" {
		t.Errorf("app with no owner opens for %q, want its organization's owner", got)
	}
	must(st.SetProjectGrant(ctx, "prj_1", "team_1", "viewer", ev()))
	must(st.SetAppGrant(ctx, &models.AppGrant{ProjectID: "prj_1", SubjectType: models.AppGrantUser, SubjectID: platformAdmin.ID, Role: "user"}, true, nil))
	if got := opens(owned); got != "owner root mate" {
		t.Errorf("shared app opens for %q", got)
	}
}
