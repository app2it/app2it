package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/auth"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

func TestBrowserSessionLifecycle(t *testing.T) {
	st := store.NewMemStore()
	u, token, err := auth.CreateUser(context.Background(), st, "owner@example.test", "Owner", false)
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewBrowserSessions(st, BrowserOptions{Enabled: true, PublicURL: "https://api.example.test"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	b.now = func() time.Time { return now }
	w := httptest.NewRecorder()
	if err := b.issue(w, httptest.NewRequest("GET", "/auth/callback", nil), u); err != nil {
		t.Fatal(err)
	}
	var cookie *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == hostCookie(browserSessionCookie, true) {
			cookie = c
		}
	}
	if cookie == nil || cookie.Path != "/" || !cookie.Secure || !cookie.HttpOnly || cookie.Domain != "" {
		t.Fatalf("cookie: %+v", cookie)
	}
	request := func(method, path, origin, csrf string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		r.AddCookie(cookie)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if csrf != "" {
			r.Header.Set("X-App2it-CSRF", csrf)
		}
		out := httptest.NewRecorder()
		b.Handler().ServeHTTP(out, r)
		return out
	}
	resp := request("GET", "/auth/browser/session", "", "")
	if resp.Code != 200 {
		t.Fatalf("bootstrap: %d %s", resp.Code, resp.Body)
	}
	var bootstrap BrowserSessionInfo
	if err := json.Unmarshal(resp.Body.Bytes(), &bootstrap); err != nil {
		t.Fatal(err)
	}
	if bootstrap.User.ID != u.ID || bootstrap.CSRFToken == "" || len(bootstrap.Organizations) != 1 {
		t.Fatalf("bootstrap: %+v", bootstrap)
	}
	if strings.Contains(resp.Body.String(), cookie.Value) {
		t.Fatal("session secret leaked")
	}
	for _, origin := range []string{"", "https://evil.example.test"} {
		if got := request("POST", "/auth/browser/activity", origin, bootstrap.CSRFToken); got.Code != 403 {
			t.Fatalf("origin %q: %d", origin, got.Code)
		}
	}
	if got := request("POST", "/auth/browser/activity", "https://api.example.test", "wrong"); got.Code != 403 {
		t.Fatalf("bad csrf: %d", got.Code)
	}
	now = now.Add(59 * time.Minute)
	if got := request("GET", "/auth/browser/session", "", ""); got.Code != 200 {
		t.Fatalf("before idle: %d", got.Code)
	}
	if got := request("POST", "/auth/browser/activity", "https://api.example.test", bootstrap.CSRFToken); got.Code != 200 {
		t.Fatalf("activity: %d %s", got.Code, got.Body)
	}
	now = now.Add(59 * time.Minute)
	if got := request("GET", "/auth/browser/session", "", ""); got.Code != 200 {
		t.Fatalf("touch did not extend idle: %d", got.Code)
	}
	if got := request("POST", "/auth/logout", "https://api.example.test", bootstrap.CSRFToken); got.Code != 204 {
		t.Fatalf("logout: %d %s", got.Code, got.Body)
	}
	if got := request("GET", "/auth/browser/session", "", ""); got.Code != 401 {
		t.Fatalf("revoked: %d", got.Code)
	}
	if _, _, err := auth.Authenticate(context.Background(), st, token); err != nil {
		t.Fatalf("logout revoked CLI token: %v", err)
	}
}

func TestBrowserAuthenticationParity(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	b, err := NewBrowserSessions(f.st, BrowserOptions{Enabled: true, PublicURL: "https://api.example.test"})
	if err != nil {
		t.Fatal(err)
	}
	// The fixture's owner token is resolved just as a normal CLI token would be.
	u, _, err := auth.Authenticate(context.Background(), f.st, f.owner)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	if err := b.issue(w, httptest.NewRequest("GET", "/auth/callback", nil), u); err != nil {
		t.Fatal(err)
	}
	var cookie *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == hostCookie(browserSessionCookie, true) {
			cookie = c
		}
	}
	h := NewHandler(f.st, &fakeResolver{}, "", WithBrowserSessions(b))
	for _, tc := range []struct {
		method, path, bearer, csrf string
		status                     int
	}{
		{"GET", "/api/me", "", "", 200},
		{"GET", "/api/projects/demo", "", "", 200},
		{"GET", "/api/admin/users", "", "", 403},
		{"GET", "/api/me", f.owner, "", 400},
		{"GET", "/api/me", "invalid", "", 400},
		{"PATCH", "/api/projects/demo", "", "", 403},
		{"PATCH", "/api/projects/demo", "", csrfToken(cookie.Value), 200},
	} {
		r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{"manual_deploy":true}`))
		r.AddCookie(cookie)
		r.Header.Set("Origin", "https://api.example.test")
		if tc.bearer != "" {
			r.Header.Set("Authorization", "Bearer "+tc.bearer)
		}
		if tc.csrf != "" {
			r.Header.Set("X-App2it-CSRF", tc.csrf)
		}
		out := httptest.NewRecorder()
		h.ServeHTTP(out, r)
		if out.Code != tc.status {
			t.Errorf("%s %s: %d want %d: %s", tc.method, tc.path, out.Code, tc.status, out.Body)
		}
	}
	// Duplicated cookies never choose one of multiple identities.
	r := httptest.NewRequest("GET", "/auth/browser/session", nil)
	r.AddCookie(cookie)
	r.AddCookie(cookie)
	out := httptest.NewRecorder()
	b.Handler().ServeHTTP(out, r)
	if out.Code != 401 {
		t.Fatalf("duplicate cookie: %d", out.Code)
	}
}

func TestBrowserSessionDeadlinesAndDisabledSSO(t *testing.T) {
	st := store.NewMemStore()
	u, _, _ := auth.CreateUser(context.Background(), st, "a@example.test", "A", false)
	b, err := NewBrowserSessions(st, BrowserOptions{Enabled: true, PublicURL: "https://api.example.test", IdleTimeout: time.Hour, MaxLifetime: 2 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	b.now = func() time.Time { return now }
	w := httptest.NewRecorder()
	if err := b.issue(w, httptest.NewRequest("GET", "/", nil), u); err != nil {
		t.Fatal(err)
	}
	var cookie *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == hostCookie(browserSessionCookie, true) {
			cookie = c
		}
	}
	request := func(handler http.Handler) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/auth/browser/session", nil)
		r.AddCookie(cookie)
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, r)
		return out
	}
	now = now.Add(time.Hour)
	if out := request(b.Handler()); out.Code != 401 {
		t.Fatalf("idle equality: %d", out.Code)
	}
	disabled, _ := NewBrowserSessions(st, BrowserOptions{})
	if out := request(disabled.Handler()); out.Code != 401 {
		t.Fatalf("SSO off: %d", out.Code)
	}
	r := httptest.NewRequest("GET", "/auth/browser/config", nil)
	out := httptest.NewRecorder()
	disabled.Handler().ServeHTTP(out, r)
	if out.Code != 200 || !strings.Contains(out.Body.String(), `"sso_enabled":false`) {
		t.Fatalf("config: %d %s", out.Code, out.Body)
	}
	if err := st.CreateUser(context.Background(), &models.User{ID: "svc", Email: "ci@example.test", IsService: true}); err != nil {
		t.Fatal(err)
	}
	if err := b.issue(httptest.NewRecorder(), r, &models.User{ID: "svc", IsService: true}); err == nil {
		t.Fatal("issued browser session for service account")
	}
	if err := st.SetUserDisabled(context.Background(), u.ID, true, &models.AuditEvent{ID: "aud_disable", Action: models.AuditUserDisable, ActorEmail: "fixture", Source: "test"}); err != nil {
		t.Fatal(err)
	}
	now = time.Now().UTC()
	b.now = func() time.Time { return now }
	if out := request(b.Handler()); out.Code != http.StatusForbidden || !strings.Contains(out.Body.String(), "disabled") {
		t.Fatalf("disabled account: %d %s", out.Code, out.Body)
	}
}

func TestBrowserSafeReturn(t *testing.T) {
	for _, target := range []string{"/console/", "/console/projects/demo?filter=a%26b", "/auth/device?user_code=ABCD"} {
		if got := safeReturn(target); got != target {
			t.Errorf("safeReturn(%q) = %q", target, got)
		}
	}
	for _, target := range []string{"https://evil.test/console/", "//evil.test/console/", "/console/../evil", "/console/%2e%2e/evil", "/console/%252e%252e/evil", "/console/%5cevil", "/console/%0d%0aevil", "/console/#fragment", "/api/projects"} {
		if got := safeReturn(target); got != "/auth/done" {
			t.Errorf("unsafe return %q accepted as %q", target, got)
		}
	}
}

func TestBrowserSessionsPlainHTTPOnlyOnLoopback(t *testing.T) {
	st := store.NewMemStore()
	for origin, ok := range map[string]bool{
		"https://api.example.test":         true,
		"http://localhost:4173":            true,
		"http://127.0.0.1:4173":            true,
		"http://[::1]:4173":                true,
		"http://api.app2it.localhost:4190": true,
		"http://api.example.test":          false,
		"http://localhost.example.test":    false,
		"http://10.0.0.1:4173":             false,
	} {
		_, err := NewBrowserSessions(st, BrowserOptions{Enabled: true, PublicURL: origin})
		if (err == nil) != ok {
			t.Errorf("%s: err=%v, want ok=%t", origin, err, ok)
		}
	}
}
