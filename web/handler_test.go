package web

import (
	"io/fs"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestConsoleHandler(t *testing.T) {
	files := fstest.MapFS{
		"index.html":         {Data: []byte("<!doctype html><title>app2it</title>")},
		"assets/app-demo.js": {Data: []byte("console.log('app2it')")},
		"favicon.svg":        {Data: []byte("<svg/>")},
	}
	h, err := newHandler(files)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path string
		code         int
		kind, cache  string
	}{
		{"GET", "/console", 308, "", "no-store"},
		{"GET", "/console/", 200, "text/html", "no-store"},
		{"GET", "/console/projects/storefront", 200, "text/html", "no-store"},
		{"HEAD", "/console/projects", 200, "text/html", "no-store"},
		{"GET", "/console/assets/app-demo.js", 200, "javascript", "immutable"},
		{"GET", "/console/assets/missing.js", 404, "", "no-store"},
		{"GET", "/console/missing.svg", 404, "", "no-store"},
		{"GET", "/console/favicon.svg", 200, "image/svg+xml", "no-cache"},
		{"POST", "/console/projects", 405, "", "no-store"},
		{"GET", "/api/missing", 404, "", "no-store"},
		{"GET", "/auth/missing", 404, "", "no-store"},
		{"GET", "/console/../index.html", 404, "", "no-store"},
		{"GET", "/console/%2e%2e/index.html", 404, "", "no-store"},
		{"GET", "/console/projects%2fdemo", 404, "", "no-store"},
		{"GET", "/console/%255csecret", 404, "", "no-store"},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
			if w.Code != tc.code {
				t.Fatalf("status %d: %s", w.Code, w.Body)
			}
			if !strings.Contains(w.Header().Get("Content-Type"), tc.kind) {
				t.Errorf("content type: %s", w.Header().Get("Content-Type"))
			}
			if !strings.Contains(w.Header().Get("Cache-Control"), tc.cache) {
				t.Errorf("cache: %s", w.Header().Get("Cache-Control"))
			}
			if tc.method == "HEAD" && w.Body.Len() != 0 {
				t.Error("HEAD returned a body")
			}
			if tc.code != 200 && strings.Contains(w.Body.String(), "<!doctype") {
				t.Error("error returned app shell")
			}
			if tc.code == 308 && w.Header().Get("Location") != "/console/" {
				t.Error("wrong redirect")
			}
			csp := w.Header().Get("Content-Security-Policy")
			if !strings.Contains(csp, "frame-ancestors 'none'") || strings.Contains(csp, "unsafe-") {
				t.Errorf("CSP: %q", csp)
			}
		})
	}
}

func TestConsoleRequiresRealBundle(t *testing.T) {
	for _, files := range []fs.FS{fstest.MapFS{}, fstest.MapFS{"index.html": {Data: nil}}} {
		if _, err := newHandler(files); err == nil {
			t.Fatal("missing/empty bundle accepted")
		}
	}
}
