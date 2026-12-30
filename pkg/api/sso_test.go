package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/auth"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/sso"
	"github.com/app2it/app2it/pkg/store"
)

// fakeIdP stands in for the identity provider: the authorization URL
// carries the state, and the "code" it returns is that state. Exchange
// checks the verifier and nonce recorded for it, like a real provider.
type fakeIdP struct {
	pending map[string][2]string // state -> nonce, verifier
	next    *sso.Identity        // who signs in next
}

func (f *fakeIdP) AuthURL(_ context.Context, state, nonce, verifier string) (string, error) {
	f.pending[state] = [2]string{nonce, verifier}
	return "https://idp.test/authorize?state=" + url.QueryEscape(state), nil
}

func (f *fakeIdP) Exchange(_ context.Context, code, verifier, nonce string) (*sso.Identity, error) {
	got, ok := f.pending[code]
	delete(f.pending, code)
	if !ok || got[0] != nonce || got[1] != verifier {
		return nil, errors.New("invalid grant")
	}
	return f.next, nil
}

// browser follows app2it's redirects with a cookie jar, and plays the IdP
// by sending its authorization redirects straight back to the callback.
type browser struct {
	t       *testing.T
	h       http.Handler
	cookies []*http.Cookie
}

func (b *browser) do(method, target string, form url.Values) *httptest.ResponseRecorder {
	b.t.Helper()
	for range 10 {
		var req *http.Request
		if form != nil {
			req = httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Origin", "https://api.example.test")
		} else {
			req = httptest.NewRequest(method, target, nil)
		}
		for _, c := range b.cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		b.h.ServeHTTP(rec, req)
		b.cookies = append(b.cookies, rec.Result().Cookies()...)
		if rec.Code != http.StatusFound {
			return rec
		}
		loc, _ := url.Parse(rec.Header().Get("Location"))
		if loc.Host == "idp.test" {
			target = "/auth/callback?state=" + url.QueryEscape(loc.Query().Get("state")) + "&code=" + url.QueryEscape(loc.Query().Get("state"))
		} else if loc.Host != "" {
			return rec // leaving app2it
		} else {
			target = loc.RequestURI()
		}
		method, form = http.MethodGet, nil
	}
	b.t.Fatal("redirect loop")
	return nil
}

type ssoFixture struct {
	t       *testing.T
	st      *store.MemStore
	idp     *fakeIdP
	h       http.Handler
	api     http.Handler
	ada     *models.User
	admTok  string
	browser *browser
}

func newSSOFixture(t *testing.T) *ssoFixture {
	t.Helper()
	st := store.NewMemStore()
	ada, _, err := auth.CreateUser(context.Background(), st, "ada@example.com", "Ada", false)
	if err != nil {
		t.Fatal(err)
	}
	_, admTok, _ := auth.CreateUser(context.Background(), st, "admin@example.com", "Admin", true)
	idp := &fakeIdP{pending: map[string][2]string{}, next: &sso.Identity{Subject: "sub-ada", Email: "Ada@Example.com", EmailVerified: true}}
	h := NewSSOHandler(st, idp, SSOOptions{PublicURL: "https://api.example.test"})
	noEmailsLogged(t, st)
	return &ssoFixture{t: t, st: st, idp: idp, h: h, api: NewHandler(st, &fakeResolver{}, ""), ada: ada, admTok: admTok, browser: &browser{t: t, h: h}}
}

func (f *ssoFixture) postJSON(path string, body any) *httptest.ResponseRecorder {
	data, _ := json.Marshal(body)
	return do(f.h, http.MethodPost, path, string(data))
}

var csrfField = regexp.MustCompile(`name="csrf" value="([0-9a-f]+)"`)

// approve signs in through the browser and answers the device page.
func (f *ssoFixture) approve(userCode, decision string) *httptest.ResponseRecorder {
	f.t.Helper()
	page := f.browser.do(http.MethodGet, "/auth/device?user_code="+url.QueryEscape(userCode), nil)
	m := csrfField.FindStringSubmatch(page.Body.String())
	if page.Code != http.StatusOK || m == nil || !strings.Contains(page.Body.String(), normalizeUserCode(userCode)) {
		f.t.Fatalf("device page: %d\n%s", page.Code, page.Body)
	}
	return f.browser.do(http.MethodPost, "/auth/device/approve", url.Values{"user_code": {userCode}, "csrf": {m[1]}, "decision": {decision}})
}

func TestSSODisabled(t *testing.T) {
	h := NewSSOHandler(store.NewMemStore(), nil, SSOOptions{})
	for _, path := range []string{"/auth/login", "/auth/device"} {
		if rec := do(h, http.MethodGet, path, ""); rec.Code != http.StatusNotFound {
			t.Errorf("%s with SSO off: %d", path, rec.Code)
		}
	}
}

func TestDeviceFlow(t *testing.T) {
	f := newSSOFixture(t)
	start := decode[models.DeviceStartResponse](t, f.postJSON("/auth/device", models.DeviceStartRequest{ClientName: "app2it CLI on laptop"}), http.StatusOK)
	if !regexp.MustCompile(`^[BCDFGHJKLMNPQRSTVWXZ]{4}-[BCDFGHJKLMNPQRSTVWXZ]{4}$`).MatchString(start.UserCode) ||
		start.VerificationURIComplete != "https://api.example.test/auth/device?user_code="+start.UserCode || start.Interval != 5 {
		t.Fatalf("start = %+v", start)
	}
	poll := func() (int, models.DeviceTokenResponse) {
		rec := f.postJSON("/auth/device/token", models.DeviceTokenRequest{DeviceCode: start.DeviceCode})
		var res models.DeviceTokenResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		return rec.Code, res
	}
	if code, res := poll(); code != http.StatusBadRequest || res.Error != "authorization_pending" {
		t.Fatalf("poll before approval: %d %+v", code, res)
	}

	// Without a session, the device page sends the browser through sign-in
	// and back; the session cookie is httpOnly and limited to /auth.
	if rec := f.approve(strings.ToLower(strings.ReplaceAll(start.UserCode, "-", " ")), "approve"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Approved") {
		t.Fatalf("approve: %d\n%s", rec.Code, rec.Body)
	}
	for _, c := range f.browser.cookies {
		if c.Name == hostCookie(browserSessionCookie, true) && (!c.HttpOnly || !c.Secure || c.Path != "/" || c.SameSite != http.SameSiteLaxMode) {
			t.Errorf("session cookie attributes: %+v", c)
		}
	}

	code, res := poll()
	if code != http.StatusOK || res.Token == "" || res.Email != "ada@example.com" {
		t.Fatalf("poll after approval: %d %+v", code, res)
	}
	if ttl := time.Until(res.ExpiresAt); ttl < 11*time.Hour || ttl > 12*time.Hour+time.Minute {
		t.Errorf("token lifetime %v, want 12h", ttl)
	}
	if rec := do(withToken(f.api, res.Token), http.MethodGet, "/api/me", ""); rec.Code != http.StatusOK {
		t.Fatalf("SSO token rejected by the API: %d", rec.Code)
	}
	tokens, _ := f.st.ListAPITokensByUser(context.Background(), f.ada.ID)
	if len(tokens) != 2 || tokens[1].Name != "sso:app2it CLI on laptop" || tokens[1].ExpiresAt == nil {
		t.Fatalf("tokens = %+v", tokens)
	}
	// The token is issued once.
	if code, res := poll(); code != http.StatusBadRequest || res.Error != "expired_token" {
		t.Fatalf("second poll: %d %+v", code, res)
	}
	if u, _ := f.st.GetUserByID(context.Background(), f.ada.ID); u.SSOSubject != "sub-ada" {
		t.Errorf("first sign-in did not link the subject: %+v", u)
	}
	if got := auditActions(t, withToken(f.api, f.admTok)); strings.Join(got, ",") != "user.signin,device.approve" {
		t.Errorf("audit = %v", got)
	}
}

func TestDeviceFlowDenied(t *testing.T) {
	f := newSSOFixture(t)
	start := decode[models.DeviceStartResponse](t, f.postJSON("/auth/device", models.DeviceStartRequest{}), http.StatusOK)
	f.approve(start.UserCode, "deny")
	rec := f.postJSON("/auth/device/token", models.DeviceTokenRequest{DeviceCode: start.DeviceCode})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "access_denied") {
		t.Fatalf("denied poll: %d %s", rec.Code, rec.Body)
	}
}

func TestDeviceApprovalNeedsSessionAndCSRF(t *testing.T) {
	f := newSSOFixture(t)
	start := decode[models.DeviceStartResponse](t, f.postJSON("/auth/device", models.DeviceStartRequest{}), http.StatusOK)
	form := url.Values{"user_code": {start.UserCode}, "decision": {"approve"}}
	if rec := (&browser{t: t, h: f.h}).do(http.MethodPost, "/auth/device/approve", form); rec.Code != http.StatusUnauthorized {
		t.Fatalf("approve without a session: %d", rec.Code)
	}
	f.browser.do(http.MethodGet, "/auth/login", nil) // signed in, no form token
	form.Set("csrf", "forged")
	if rec := f.browser.do(http.MethodPost, "/auth/device/approve", form); rec.Code != http.StatusForbidden {
		t.Fatalf("approve with a forged CSRF token: %d", rec.Code)
	}
	if rec := f.postJSON("/auth/device/token", models.DeviceTokenRequest{DeviceCode: start.DeviceCode}); !strings.Contains(rec.Body.String(), "authorization_pending") {
		t.Fatalf("refused approvals changed the authorization: %s", rec.Body)
	}
	// The pages cannot be framed.
	rec := f.browser.do(http.MethodGet, "/auth/device?user_code="+start.UserCode, nil)
	if rec.Header().Get("X-Frame-Options") != "DENY" || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Errorf("framing headers: %v", rec.Header())
	}
	// With no-referrer, browsers post the approval form with "Origin: null",
	// and the approval is refused.
	if got := rec.Header().Get("Referrer-Policy"); got != "same-origin" {
		t.Errorf("Referrer-Policy = %q", got)
	}
}

func TestSignInMatching(t *testing.T) {
	cases := []struct {
		name   string
		id     sso.Identity
		before func(*ssoFixture)
		want   int
	}{
		{"verified email links", sso.Identity{Subject: "sub-ada", Email: "ada@example.com", EmailVerified: true}, nil, http.StatusOK},
		{"unverified email", sso.Identity{Subject: "sub-ada", Email: "ada@example.com"}, nil, http.StatusForbidden},
		{"no app2it account", sso.Identity{Subject: "sub-eve", Email: "eve@example.com", EmailVerified: true}, nil, http.StatusForbidden},
		{"linked subject, changed email", sso.Identity{Subject: "sub-ada", Email: "ada.l@example.com"}, func(f *ssoFixture) {
			_ = f.st.SetUserSSOSubject(context.Background(), f.ada.ID, "sub-ada")
		}, http.StatusOK},
		{"email linked to another subject", sso.Identity{Subject: "sub-other", Email: "ada@example.com", EmailVerified: true}, func(f *ssoFixture) {
			_ = f.st.SetUserSSOSubject(context.Background(), f.ada.ID, "sub-ada")
		}, http.StatusForbidden},
		{"SCIM externalId links without a verified email", sso.Identity{Subject: "00u-ada", Email: "ada@example.com"}, func(f *ssoFixture) {
			_ = f.st.SetSCIMProfile(context.Background(), &models.SCIMProfile{UserID: f.ada.ID, UserName: "ada", ExternalID: "00u-ada"})
		}, http.StatusOK},
		{"SCIM externalId, account linked to another subject", sso.Identity{Subject: "00u-ada", Email: "ada@example.com"}, func(f *ssoFixture) {
			_ = f.st.SetSCIMProfile(context.Background(), &models.SCIMProfile{UserID: f.ada.ID, UserName: "ada", ExternalID: "00u-ada"})
			_ = f.st.SetUserSSOSubject(context.Background(), f.ada.ID, "sub-ada")
		}, http.StatusForbidden},
		{"SCIM externalId of a disabled user", sso.Identity{Subject: "00u-ada", Email: "ada@example.com"}, func(f *ssoFixture) {
			_ = f.st.SetSCIMProfile(context.Background(), &models.SCIMProfile{UserID: f.ada.ID, UserName: "ada", ExternalID: "00u-ada"})
			_ = f.st.SetUserDisabled(context.Background(), f.ada.ID, true, &models.AuditEvent{ID: "aud_d", Action: models.AuditUserDisable})
		}, http.StatusForbidden},
		{"SCIM externalId matching two accounts", sso.Identity{Subject: "00u-ada", Email: "ada@example.com", EmailVerified: true}, func(f *ssoFixture) {
			ctx := context.Background()
			_ = f.st.SetSCIMProfile(ctx, &models.SCIMProfile{UserID: f.ada.ID, UserName: "ada", ExternalID: "00u-ada"})
			adm, _ := f.st.GetUserByEmail(ctx, "admin@example.com")
			_ = f.st.SetSCIMProfile(ctx, &models.SCIMProfile{UserID: adm.ID, UserName: "admin", ExternalID: "00u-ada"})
		}, http.StatusForbidden},
		{"SCIM externalId that doesn't match falls back to verified email", sso.Identity{Subject: "sub-ada", Email: "ada@example.com", EmailVerified: true}, func(f *ssoFixture) {
			_ = f.st.SetSCIMProfile(context.Background(), &models.SCIMProfile{UserID: f.ada.ID, UserName: "ada", ExternalID: "something-else"})
		}, http.StatusOK},
		{"disabled user", sso.Identity{Subject: "sub-ada", Email: "ada@example.com", EmailVerified: true}, func(f *ssoFixture) {
			_ = f.st.SetUserDisabled(context.Background(), f.ada.ID, true, &models.AuditEvent{ID: "aud_d", Action: models.AuditUserDisable})
		}, http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newSSOFixture(t)
			if tc.before != nil {
				tc.before(f)
			}
			id := tc.id
			f.idp.next = &id
			rec := f.browser.do(http.MethodGet, "/auth/login", nil)
			if rec.Code != tc.want {
				t.Fatalf("status %d, want %d\n%s", rec.Code, tc.want, rec.Body)
			}
			if tc.want == http.StatusOK && !strings.Contains(rec.Body.String(), "signed in to app2it as ada@example.com") {
				t.Errorf("done page:\n%s", rec.Body)
			}
			events, _ := f.st.ListAuditEvents(context.Background(), 0, 100)
			last := events[len(events)-1]
			if tc.want == http.StatusForbidden && (last.Action != models.AuditSignInRefused || last.Detail["subject"] != tc.id.Subject || last.Detail["reason"] == "" || last.TargetType != "identity" || last.TargetID != tc.id.Subject) {
				t.Errorf("last audit event = %+v, want a refused sign-in", last)
			}
			if tc.want == http.StatusOK && last.Action != models.AuditSignIn {
				t.Errorf("last audit event = %+v, want a sign-in", last)
			}
			if u, _ := f.st.GetUserByID(context.Background(), f.ada.ID); tc.want == http.StatusOK && u.SSOSubject != tc.id.Subject {
				t.Errorf("linked subject = %q, want %q", u.SSOSubject, tc.id.Subject)
			}
		})
	}
}

func TestSignInRejectsReplayAndForeignRedirects(t *testing.T) {
	f := newSSOFixture(t)
	// return_to may only point under /auth/.
	for _, evil := range []string{"https://evil.example/x", "//evil.example/x", "/api/projects"} {
		rec := httptest.NewRecorder()
		f.h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/auth/login?return_to="+url.QueryEscape(evil), nil))
		state := mustState(t, rec)
		req, _ := f.st.TakeLoginRequest(context.Background(), hashSecret(state))
		if req == nil || req.ReturnTo != "/auth/done" {
			t.Errorf("return_to %q stored as %+v", evil, req)
		}
	}
	// A callback works once.
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/auth/login", nil))
	state := mustState(t, rec)
	cb := "/auth/callback?state=" + url.QueryEscape(state) + "&code=" + url.QueryEscape(state)
	for _, want := range []int{http.StatusFound, http.StatusBadRequest} {
		req := httptest.NewRequest(http.MethodGet, cb, nil)
		for _, c := range rec.Result().Cookies() {
			req.AddCookie(c)
		}
		out := httptest.NewRecorder()
		f.h.ServeHTTP(out, req)
		if out.Code != want {
			t.Fatalf("callback: %d, want %d (it works once)", out.Code, want)
		}
	}
}

func mustState(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	loc, err := url.Parse(rec.Header().Get("Location"))
	if rec.Code != http.StatusFound || err != nil || loc.Query().Get("state") == "" {
		t.Fatalf("login: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	return loc.Query().Get("state")
}

func TestNormalizeUserCode(t *testing.T) {
	for in, want := range map[string]string{"bcdf-ghjk": "BCDF-GHJK", "BCDF GHJK": "BCDF-GHJK", "BCDFGHJK": "BCDF-GHJK", "BCD": "", "AEIO-UBCD": ""} {
		if got := normalizeUserCode(in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
	seen := map[string]bool{}
	for range 200 {
		c := newUserCode()
		if normalizeUserCode(c) != c {
			t.Fatalf("generated code %q does not normalize to itself", c)
		}
		seen[c] = true
	}
	if len(seen) < 199 {
		t.Errorf("user codes repeat: %d unique of 200", len(seen))
	}
}
