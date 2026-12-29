package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/app2it/app2it/pkg/auth"

	"github.com/app2it/app2it/pkg/health"
)

type stubMonitor struct {
	obs       []health.Observation
	ready     bool
	refreshes int
}

func (s *stubMonitor) Snapshot() []health.Observation { return s.obs }
func (s *stubMonitor) Ready() bool                    { return s.ready }
func (s *stubMonitor) Refresh(context.Context)        { s.refreshes++ }

func TestAdminStatusIncludesComponents(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	mon := &stubMonitor{obs: []health.Observation{{Component: "database", Name: "Metadata database", State: health.Healthy}}, ready: false}
	h := NewHandler(f.st, &fakeResolver{}, "http://git.test", WithHealth(mon))

	rec := do(withToken(h, f.adminToken), http.MethodGet, "/api/admin/status", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	var got platformStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Ready || len(got.Components) != 1 || got.Components[0].Component != "database" {
		t.Fatalf("status = %+v", got)
	}

	rec = do(withToken(h, f.adminToken), http.MethodPost, "/api/admin/status/refresh", "")
	if rec.Code != http.StatusOK || mon.refreshes != 1 {
		t.Fatalf("refresh = %d (%d refreshes): %s", rec.Code, mon.refreshes, rec.Body)
	}
	mon.obs = []health.Observation{{Component: "git", State: health.Degraded}}
	mon.ready = true
	rec = do(withToken(h, f.adminToken), http.MethodGet, "/api/admin/status", "")
	got = platformStatus{}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Ready {
		t.Fatalf("degraded component must not be ready: %v %s", err, rec.Body)
	}
	if rec = do(withToken(h, f.owner), http.MethodPost, "/api/admin/status/refresh", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin refresh = %d, want 403", rec.Code)
	}
	if mon.refreshes != 1 {
		t.Fatal("a refused refresh must not run checks")
	}
}

func TestAdminStatusWithoutMonitor(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	rec := do(withToken(f.h, f.adminToken), http.MethodGet, "/api/admin/status", "")
	if !strings.Contains(rec.Body.String(), `"components":[]`) || !strings.Contains(rec.Body.String(), `"ready":false`) {
		t.Fatalf("body = %s", rec.Body)
	}
}

func TestReadyz(t *testing.T) {
	mon := &stubMonitor{obs: []health.Observation{{Component: "git", Name: "Git server", State: health.Degraded, Reason: "refused"}}}
	h := NewReadyzHandler(mon)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable || strings.TrimSpace(rec.Body.String()) != `{"status":"degraded"}` || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("degraded = %d %q %q", rec.Code, rec.Body, rec.Header().Get("Cache-Control"))
	}
	mon.ready = true
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"status":"ok"}` {
		t.Fatalf("ok = %d %q", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	NewReadyzHandler(nil).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("no monitor = %d, want 503", rec.Code)
	}
}

type countingCheck struct{ runs int }

func (c *countingCheck) ID() string   { return "database" }
func (c *countingCheck) Name() string { return "Metadata database" }
func (c *countingCheck) Run(context.Context) (map[string]string, error) {
	c.runs++
	return nil, nil
}

func TestRefreshIsRateLimitedAndCSRFChecked(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	chk := &countingCheck{}
	mon := health.NewMonitor([]health.Check{chk})
	b, err := NewBrowserSessions(f.st, BrowserOptions{Enabled: true, PublicURL: "https://api.example.test"})
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(f.st, &fakeResolver{}, "http://git.test", WithHealth(mon), WithBrowserSessions(b))

	for i := 0; i < 2; i++ {
		rec := do(withToken(h, f.adminToken), http.MethodPost, "/api/admin/status/refresh", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("refresh %d = %d: %s", i, rec.Code, rec.Body)
		}
		var got platformStatus
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if len(got.Components) != 1 || got.Components[0].State != health.Healthy || !got.Ready {
			t.Fatalf("status = %+v", got)
		}
	}
	if chk.runs != 1 {
		t.Fatalf("check ran %d times for two refreshes, want 1", chk.runs)
	}

	admin, _, err := auth.Authenticate(context.Background(), f.st, f.adminToken)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	if err := b.issue(w, httptest.NewRequest("GET", "/auth/callback", nil), admin); err != nil {
		t.Fatal(err)
	}
	var cookie *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == hostCookie(browserSessionCookie, true) {
			cookie = c
		}
	}
	r := httptest.NewRequest(http.MethodPost, "/api/admin/status/refresh", nil)
	r.AddCookie(cookie)
	r.Header.Set("Origin", "https://api.example.test")
	out := httptest.NewRecorder()
	h.ServeHTTP(out, r)
	if out.Code != http.StatusForbidden || chk.runs != 1 {
		t.Fatalf("cookie refresh without CSRF = %d (%d runs)", out.Code, chk.runs)
	}
}
