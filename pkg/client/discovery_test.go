package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestCandidates(t *testing.T) {
	for input, want := range map[string][]string{
		"apps.example.com":              {"https://api.apps.example.com", "https://apps.example.com"},
		" apps.example.com/ ":           {"https://api.apps.example.com", "https://apps.example.com"},
		"api.apps.example.com":          {"https://api.apps.example.com"},
		"https://api.apps.example.com":  {"https://api.apps.example.com"},
		"https://api.apps.example.com/": {"https://api.apps.example.com"},
		"http://127.0.0.1:4000":         {"http://127.0.0.1:4000"},
		"localhost:4000":                {"http://localhost:4000"},
		"control.example.com:8443":      {"https://control.example.com:8443"},
		"HTTPS://API.Apps.Example.com":  {"https://api.apps.example.com"},
	} {
		got, err := Candidates(input)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("Candidates(%q) = %v, %v; want %v", input, got, err, want)
		}
	}
	for _, bad := range []string{"", "  ", "apps example.com", "ftp://apps.example.com", "https://", "https://apps.example.com/api", "apps.example.com/path"} {
		if got, err := Candidates(bad); err == nil {
			t.Errorf("Candidates(%q) = %v; want an error", bad, got)
		}
	}
}

func discoveryServer(t *testing.T, body string, status int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auth/browser/config" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestDiscoverFindsAnInstance(t *testing.T) {
	srv := discoveryServer(t, `{"sso_enabled":true,"login_path":"/auth/login"}`, http.StatusOK)
	got, err := Discover(context.Background(), nil, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if got.BaseURL != srv.URL || !got.SSOEnabled {
		t.Fatalf("Discover = %+v", got)
	}
}

func TestDiscoverTriesTheNextCandidate(t *testing.T) {
	notApp2it := discoveryServer(t, `<html>hello</html>`, http.StatusOK)
	app2it := discoveryServer(t, `{"sso_enabled":false,"login_path":"/auth/login"}`, http.StatusOK)
	got, err := discoverFrom(context.Background(), nil, []string{notApp2it.URL, app2it.URL})
	if err != nil {
		t.Fatal(err)
	}
	if got.BaseURL != app2it.URL || got.SSOEnabled {
		t.Fatalf("discoverFrom = %+v", got)
	}
}

func TestDiscoverRejectsOtherServers(t *testing.T) {
	for name, srv := range map[string]*httptest.Server{
		"html page":     discoveryServer(t, `<html>hello</html>`, http.StatusOK),
		"not found":     discoveryServer(t, `{}`, http.StatusNotFound),
		"other json":    discoveryServer(t, `{"status":"ok"}`, http.StatusOK),
		"server errors": discoveryServer(t, `{"sso_enabled":true,"login_path":"/auth/login"}`, http.StatusInternalServerError),
	} {
		_, err := Discover(context.Background(), nil, srv.URL)
		if err == nil || !strings.Contains(err.Error(), "doesn't look like an app2it install") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestResolveWithoutAnInstanceExplainsWhatToDo(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	t.Setenv("APP2IT_API_URL", "")
	t.Setenv("APPIT_API_URL", "")
	_, err := Resolve("")
	if !errors.Is(err, ErrNoInstance) || !strings.Contains(err.Error(), "app2it login <your platform domain>") {
		t.Fatalf("Resolve with nothing configured: %v", err)
	}
}
