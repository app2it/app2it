package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/api"
	"github.com/app2it/app2it/pkg/auth"
	"github.com/app2it/app2it/pkg/checks"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/pages"
	"github.com/app2it/app2it/pkg/store"
)

func TestPageName(t *testing.T) {
	for file, want := range map[string]string{
		"/x/Sales Report.html": "sales-report", "/x/launch-plan/index.html": "launch-plan", "/x/Menu/INDEX.HTM": "menu", "/x/a.b.html": "a-b", "/x/日本.html": "",
	} {
		got, err := pageName(file)
		if got != want || (err != nil) != (want == "") {
			t.Errorf("%s: %q, %v; want %q", file, got, err, want)
		}
	}
}

func TestWaitForPage(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The address works, then another server doesn't know it yet.
		if n := calls.Add(1); n == 1 || n == 4 {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, "/_app2it/start", http.StatusFound)
	}))
	defer server.Close()
	if !waitForPage(context.Background(), server.URL, 10*time.Second, time.Millisecond) || calls.Load() != 4+pageAnswers {
		t.Fatalf("ready after %d calls, want %d", calls.Load(), 4+pageAnswers)
	}
	missing := httptest.NewServer(http.NotFoundHandler())
	defer missing.Close()
	if waitForPage(context.Background(), missing.URL, 50*time.Millisecond, 10*time.Millisecond) {
		t.Fatal("a missing page was reported as ready")
	}
}

// localPages serves pages at the test server, by name.
type localPages struct{ base string }

func (localPages) PublishPage(context.Context, *models.Project) error { return nil }
func (l localPages) HostURL(slug string) string                       { return l.base + "/page/" + slug }

func TestPublishEndToEnd(t *testing.T) {
	bin := buildCLI(t)
	ctx := context.Background()
	st, files := store.NewMemStore(), &pages.Dir{Path: t.TempDir()}
	_, aliceTok, _ := auth.CreateUser(ctx, st, "alice@example.com", "Alice", false)
	_, bobTok, _ := auth.CreateUser(ctx, st, "bob@example.com", "Bob", false)
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	publisher := &pages.Publisher{Store: st, Storage: files, Routes: localPages{server.URL}, WorkDir: t.TempDir(),
		Checks: &checks.Checker{Policy: checks.Policy{Secrets: checks.Off, SignIn: checks.Off, Owner: checks.Report}, Store: st}}
	mux.Handle("/api/", api.NewHandler(st, nil, "", api.WithPages(publisher), api.WithAppProtection(noProtectionRoutes{}), api.WithTokenPolicy(api.TokenPolicy{SSO: true})))
	mux.HandleFunc("/page/{name}", func(w http.ResponseWriter, r *http.Request) {
		p, err := st.GetProjectBySlug(r.Context(), r.PathValue("name"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		http.ServeFile(w, r, filepath.Join(files.Path, p.ID, "live.html"))
	})
	as := func(token string) *builder {
		d := newBuilder(t, bin, server.URL)
		d.env = append(d.env, "APP2IT_TOKEN="+token)
		return d
	}
	alice, bob := as(aliceTok), as(bobTok)
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(out string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(out, w) {
				t.Fatalf("missing %q in:\n%s", w, out)
			}
		}
	}
	live := func(want string) {
		t.Helper()
		p, err := st.GetProjectBySlug(ctx, "sales-report-pg")
		if err != nil {
			t.Fatal(err)
		}
		if raw, err := os.ReadFile(filepath.Join(files.Path, p.ID, "live.html")); err != nil || string(raw) != want {
			t.Fatalf("live = %q, %v; want %q", raw, err, want)
		}
	}

	write("Sales Report.html", "<h1>one</h1>")
	expect(alice.run(dir, "app2it", "publish", "Sales Report.html"), "Published "+server.URL+"/page/sales-report-pg", "Only you can open it", "protect grant --project sales-report-pg")
	write("Sales Report.html", "<h1>two</h1>")
	expect(alice.run(dir, "app2it", "publish", "Sales Report.html"), "Updated "+server.URL+"/page/sales-report-pg (version 2)")
	live("<h1>two</h1>")
	expect(alice.run(dir, "app2it", "rollback", "--yes", "--project", "sales-report-pg"), "sales-report-pg is back to")
	live("<h1>one</h1>")
	expect(alice.run(dir, "app2it", "projects"), "TYPE", "page")
	expect(alice.run(dir, "app2it", "publish", "Sales Report.html", "--name", "menu", "--public"), "Anyone with the link can open it")

	write("chart.html", `<img src="chart.png"><link href="https://example.com/a.css">`)
	expect(alice.run(dir, "app2it", "publish", "chart.html"), "Warning: this page uses files that aren't included: chart.png\n", "Published ")
	expect(alice.run(dir, "app2it", "logs", "--project", "chart-pg"), "# it looks like HTML", "aren't included: chart.png", "# saved as a new version")

	write("notes.html", "just text")
	write("big.html", "<"+strings.Repeat("a", pages.MaxBytes))
	for _, c := range []struct {
		who  *builder
		args []string
		want string
	}{
		{bob, []string{"Sales Report.html"}, "already taken"},
		{alice, []string{"big.html"}, "big.html is 1 byte over the 10 MB limit"},
		{alice, []string{"notes.html"}, "notes.html: the file doesn't look like HTML"},
		{alice, []string{"."}, "isn't a file"},
		{alice, []string{"Sales Report.html", "--reason", "x"}, "--reason is for --public"},
		{alice, []string{"Sales Report.html", "--public"}, "protect off"},
	} {
		if out, err := c.who.try(dir, "app2it", append([]string{"publish"}, c.args...)...); err == nil || !strings.Contains(out, c.want) {
			t.Errorf("publish %v: %v\n%s", c.args, err, out)
		}
	}
	if out, err := alice.try(dir, "app2it", "env", "list", "--project", "sales-report-pg"); err == nil || !strings.Contains(out, "is a page") {
		t.Errorf("env on a page: %v\n%s", err, out)
	}
}
