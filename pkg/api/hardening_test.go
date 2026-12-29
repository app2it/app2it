package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/app2it/app2it/pkg/models"
)

// A hosted app shares the console's parent domain, so it can set cookies that
// browsers also send to the console. They must not affect a console session.
func TestConsoleIgnoresCookiesFromApps(t *testing.T) {
	f := newSSOFixture(t)
	if rec := f.browser.do(http.MethodGet, "/auth/login", nil); rec.Code != http.StatusOK {
		t.Fatalf("sign-in: %d", rec.Code)
	}
	r := httptest.NewRequest(http.MethodGet, "/auth/done", nil)
	r.AddCookie(&http.Cookie{Name: "app2it_browser_session", Value: "planted"})
	for _, c := range f.browser.cookies {
		if c.MaxAge >= 0 {
			r.AddCookie(c)
		}
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("a planted cookie signed the person out: %d", w.Code)
	}
}

// A sign-in finishes only in the browser that started it.
func TestSignInBelongsToItsBrowser(t *testing.T) {
	f := newSSOFixture(t)
	start := do(f.h, http.MethodGet, "/auth/login", "")
	loc, _ := url.Parse(start.Header().Get("Location"))
	state := url.QueryEscape(loc.Query().Get("state"))
	callback := "/auth/callback?state=" + state + "&code=" + state
	other := do(f.h, http.MethodGet, callback, "")
	if other.Code != http.StatusBadRequest || len(other.Result().Cookies()) != 0 {
		t.Fatalf("another browser finished the sign-in: %d %v", other.Code, other.Result().Cookies())
	}
	// It didn't use up the sign-in.
	r := httptest.NewRequest(http.MethodGet, callback, nil)
	for _, c := range start.Result().Cookies() {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	if w.Code != http.StatusFound {
		t.Fatalf("the browser that started: %d %s", w.Code, w.Body)
	}
}

func TestScopedTokenCannotChangeAppSignIn(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	res := decode[models.CreateTokenResponse](t, do(withToken(f.h, f.owner), http.MethodPost, "/api/tokens",
		`{"name":"ci","projects":["demo"]}`), http.StatusCreated)
	ci := withToken(f.h, res.Token)
	for _, c := range []struct{ method, path string }{
		{http.MethodPut, "/api/projects/demo/app-auth"},
		{http.MethodPost, "/api/projects/demo/app-auth/grants"},
		{http.MethodDelete, "/api/projects/demo/app-auth/grants"},
	} {
		if rec := do(ci, c.method, c.path, `{}`); rec.Code != http.StatusForbidden {
			t.Errorf("%s %s: %d %s", c.method, c.path, rec.Code, rec.Body)
		}
	}
}
