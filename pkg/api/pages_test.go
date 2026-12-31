package api

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/app2it/app2it/pkg/checks"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/pages"
)

type pageRoutes struct{}

func (pageRoutes) PublishPage(context.Context, *models.Project) error { return nil }
func (pageRoutes) HostURL(slug string) string                         { return "https://" + slug + ".example.test" }

type pageScanner struct{}

func (pageScanner) Scan(_ context.Context, dir string) ([]models.CheckFinding, error) {
	raw, err := os.ReadFile(dir + "/page.html")
	if strings.Contains(string(raw), "SECRET") {
		return []models.CheckFinding{{File: "page.html", Line: 1, Rule: "test-key"}}, nil
	}
	return nil, err
}

type pageFixture struct {
	*apiFixture
	files               string
	handler             http.Handler
	owner, other, admin http.Handler
}

func newPageFixture(t *testing.T, signIn checks.Mode, sso bool) *pageFixture {
	t.Helper()
	f := &pageFixture{apiFixture: newFixture(t, &fakeResolver{}), files: t.TempDir()}
	publisher := &pages.Publisher{Store: f.st, Storage: &pages.Dir{Path: f.files}, Routes: pageRoutes{}, WorkDir: t.TempDir(),
		Checks: &checks.Checker{Policy: checks.Policy{Secrets: checks.Block, SignIn: signIn, Owner: checks.Block}, Scanner: pageScanner{}, Store: f.st}}
	h := NewHandler(f.st, &fakeResolver{}, "http://git.test", WithPages(publisher), WithTokenPolicy(TokenPolicy{SSO: sso}),
		WithAppProtection(&fakeProtection{}), WithSignInRequired(signIn == checks.Block))
	f.handler = h
	f.owner, f.other, f.admin = withToken(h, f.apiFixture.owner), withToken(h, f.apiFixture.other), withToken(h, f.adminToken)
	return f
}

func (f *pageFixture) live(t *testing.T, id string) string {
	t.Helper()
	raw, err := os.ReadFile(f.files + "/" + id + "/live.html")
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestPublishUpdateAndRollBackAPage(t *testing.T) {
	f := newPageFixture(t, checks.Block, true)
	first := decode[models.PublishResponse](t, do(f.owner, http.MethodPut, "/api/pages/report", "<h1>one</h1>"), http.StatusCreated)
	if !first.Created || first.Version != 1 || first.URL != "https://report-pg.example.test" || !first.Project.AppProtected ||
		first.Project.Kind != models.KindPage || first.Project.GitURL != "" {
		t.Fatalf("first = %+v", first)
	}
	second := decode[models.PublishResponse](t, do(f.owner, http.MethodPut, "/api/pages/report", "<h1>two</h1>"), http.StatusOK)
	if second.Created || second.Version != 2 || second.Project.ID != first.Project.ID || f.live(t, first.Project.ID) != "<h1>two</h1>" {
		t.Fatalf("second = %+v", second)
	}

	plan := decode[models.RollbackResponse](t, do(f.owner, http.MethodPost, "/api/projects/report-pg/rollback", `{"dry_run":true}`), http.StatusOK)
	if plan.Target.ID != first.Deployment.ID || f.live(t, first.Project.ID) != "<h1>two</h1>" {
		t.Fatalf("plan = %+v", plan)
	}
	back := decode[models.RollbackResponse](t, do(f.owner, http.MethodPost, "/api/projects/report-pg/rollback", ""), http.StatusOK)
	if back.Deployment.Status != models.StatusReady || back.AutoDeployPaused || f.live(t, first.Project.ID) != "<h1>one</h1>" {
		t.Fatalf("rollback = %+v", back)
	}
	events, err := f.st.ListTargetAuditEvents(context.Background(), "project", first.Project.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	count := map[string]int{}
	for _, e := range events {
		count[e.Action]++
	}
	if count[models.AuditProjectCreate] != 1 || count[models.AuditPagePublish] != 2 || count[models.AuditDeployRollback] != 1 || count[models.AuditAppProtect] != 1 {
		t.Fatalf("audit = %v", count)
	}
}

func TestPublishRefusals(t *testing.T) {
	f := newPageFixture(t, checks.Report, true)
	decode[models.PublishResponse](t, do(f.owner, http.MethodPut, "/api/pages/report", "<h1>one</h1>"), http.StatusCreated)
	token := decode[models.CreateTokenResponse](t, do(f.owner, http.MethodPost, "/api/tokens", `{"name":"ci","role":"builder"}`), http.StatusCreated).Token
	ci := withToken(f.handler, token)
	for name, c := range map[string]struct {
		h          http.Handler
		path, body string
		status     int
		message    string
	}{
		"someone else's page": {f.other, "report", "<p>", http.StatusConflict, "already taken"},
		"bad name":            {f.owner, "Bad_Name", "<p>", http.StatusBadRequest, `invalid name \"Bad_Name\"`},
		"only the suffix":     {f.owner, "-pg", "<p>", http.StatusBadRequest, "invalid name"},
		"dash at the end":     {f.owner, "a-", "<p>", http.StatusBadRequest, "invalid name"},
		"long name":           {f.owner, strings.Repeat("a", 61), "<p>", http.StatusBadRequest, "up to 60 characters"},
		"preview name":        {f.owner, "a--b", "<p>", http.StatusBadRequest, "reserved for preview"},
		"other organization":  {f.owner, "new?org=nope", "<p>", http.StatusForbidden, "not found"},
		"not HTML":            {f.owner, "new", "hello", http.StatusUnprocessableEntity, "look like HTML"},
		"too large":           {f.owner, "new", "<" + strings.Repeat("a", pages.MaxBytes), http.StatusUnprocessableEntity, "over the 10 MB limit"},
		"secret":              {f.owner, "new", "<p>SECRET", http.StatusUnprocessableEntity, "possible secret at page.html:1"},
		"private with public": {f.owner, "report?public=1", "<p>", http.StatusConflict, "protect off"},
		"new but taken":       {f.owner, "report?new=1", "<p>", http.StatusConflict, "already have a page"},
		"scoped token":        {ci, "new", "<p>", http.StatusForbidden, "unscoped token"},
	} {
		rec := do(c.h, http.MethodPut, "/api/pages/"+c.path, c.body)
		if rec.Code != c.status || !strings.Contains(rec.Body.String(), c.message) {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if _, err := f.st.GetProjectBySlug(context.Background(), "new-pg"); err == nil {
		t.Error("a refused file created a page")
	}
	// A token scoped to the caller's projects can still update a page.
	if rec := do(ci, http.MethodPut, "/api/pages/report", "<p>ci"); rec.Code != http.StatusOK {
		t.Errorf("scoped token update: %d %s", rec.Code, rec.Body)
	}
}

func TestPublicPages(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name            string
		signIn          checks.Mode
		sso, admin      bool
		query           string
		status          int
		protected, asks bool
	}{
		{"private by default", checks.Report, true, false, "", http.StatusCreated, true, false},
		{"public", checks.Report, true, false, "?public=1", http.StatusCreated, false, false},
		{"public without SSO", checks.Report, false, false, "?public=1", http.StatusCreated, false, false},
		{"private without SSO", checks.Report, false, false, "", http.StatusConflict, false, false},
		{"sign-in required, no reason", checks.Block, true, false, "?public=1", http.StatusBadRequest, false, false},
		{"sign-in required, asks", checks.Block, true, false, "?public=1&reason=menu", http.StatusCreated, true, true},
		{"sign-in required, admin", checks.Block, true, true, "?public=1&reason=menu", http.StatusCreated, false, false},
		{"sign-in required, no SSO", checks.Block, false, false, "?public=1&reason=menu", http.StatusConflict, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newPageFixture(t, c.signIn, c.sso)
			h := f.owner
			if c.admin {
				h = f.admin
			}
			rec := do(h, http.MethodPut, "/api/pages/menu"+c.query, "<h1>Menu</h1>")
			if rec.Code != c.status {
				t.Fatalf("%d %s", rec.Code, rec.Body)
			}
			p, err := f.st.GetProjectBySlug(ctx, "menu-pg")
			if c.status != http.StatusCreated {
				if err == nil {
					t.Fatal("a refused request created a page")
				}
				return
			}
			policy, _ := f.st.GetAppAuthPolicy(ctx, p.ID)
			if policy.Protected != c.protected || (p.PublicRequest != "") != c.asks {
				t.Fatalf("protected = %v, request = %q", policy.Protected, p.PublicRequest)
			}
		})
	}
}

// A refused update stays in the page's history, with the reason, who tried and
// a report that never shows the secret or keeps the file.
func TestRefusedUpdatesAreRecorded(t *testing.T) {
	f := newPageFixture(t, checks.Report, true)
	first := decode[models.PublishResponse](t, do(f.owner, http.MethodPut, "/api/pages/report", `<h1>one</h1><img src="chart.png">`), http.StatusCreated)
	secret := "<p>SECRET-abc123</p>"
	for _, c := range []struct {
		body   string
		status models.DeploymentStatus
		err    string
		report []string
	}{
		{"hello", models.StatusFailed, "look like HTML", []string{"received 5 bytes", "look like HTML"}},
		{"<" + strings.Repeat("a", pages.MaxBytes), models.StatusFailed, "1 byte over the 10 MB limit", []string{"1 byte over"}},
		{secret, models.StatusChecksFailed, "secrets", []string{"check failed: secrets: possible secret at page.html:1"}},
	} {
		if rec := do(f.owner, http.MethodPut, "/api/pages/report", c.body); rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%.10s: %d %s", c.body, rec.Code, rec.Body)
		}
		newest := decode[[]*models.Deployment](t, do(f.owner, http.MethodGet, "/api/projects/report-pg/deployments", ""), http.StatusOK)[0]
		dep := decode[models.Deployment](t, do(f.owner, http.MethodGet, "/api/projects/report-pg/deployments/"+newest.ID, ""), http.StatusOK)
		if dep.Status != c.status || !strings.Contains(dep.ErrorMessage, c.err) || dep.TriggeredBy == "" || dep.S3ArtifactKey != "" || dep.DeployedURL != "" {
			t.Errorf("%.10s: recorded %+v", c.body, dep)
		}
		for _, line := range append(c.report, "visitors still see the version from before") {
			if !strings.Contains(dep.BuildLog, line) {
				t.Errorf("%.10s: the report lacks %q:\n%s", c.body, line, dep.BuildLog)
			}
		}
		if strings.Contains(dep.BuildLog, "abc123") {
			t.Error("the report shows the secret")
		}
		if rec := do(f.admin, http.MethodPost, "/api/projects/report-pg/deployments/"+dep.ID+"/override-checks", `{"reason":"x"}`); rec.Code != http.StatusConflict {
			t.Errorf("override: %d %s", rec.Code, rec.Body)
		}
		if rec := do(f.owner, http.MethodPost, "/api/projects/report-pg/rollback", `{"deployment_id":"`+dep.ID+`"}`); rec.Code < 400 {
			t.Errorf("rolled back to a refused file: %d", rec.Code)
		}
	}
	if !strings.Contains(f.live(t, first.Project.ID), "one") {
		t.Error("a refused update changed the live page")
	}
	published := decode[models.Deployment](t, do(f.owner, http.MethodGet, "/api/projects/report-pg/deployments/"+first.Deployment.ID, ""), http.StatusOK)
	for _, line := range []string{"it looks like HTML", "aren't included: chart.png", "check passed: secrets", "saved as a new version"} {
		if !strings.Contains(published.BuildLog, line) {
			t.Errorf("the first report lacks %q:\n%s", line, published.BuildLog)
		}
	}
	// Refusals don't count as versions.
	if again := decode[models.PublishResponse](t, do(f.owner, http.MethodPut, "/api/pages/report", "<p>two"), http.StatusOK); again.Version != 2 {
		t.Errorf("version = %d, want 2", again.Version)
	}
}

// Everything that acts on an app's code, function or data refuses a page.
func TestPagesRefuseAppFeatures(t *testing.T) {
	f := newPageFixture(t, checks.Report, true)
	dep := decode[models.PublishResponse](t, do(f.owner, http.MethodPut, "/api/pages/report", "<h1>one</h1>"), http.StatusCreated).Deployment
	for _, call := range []string{
		"PATCH ", "POST /deployments", "POST /promote", "GET /previews", "POST /previews/link", "DELETE /previews", "PUT /github", "DELETE /github",
		"GET /jobs", "POST /jobs/x/run", "GET /checks", "GET /env", "POST /env", "DELETE /env/X", "POST /database", "GET /database",
		"DELETE /database", "POST /database/export", "POST /export", "GET /usage",
		"GET /deployments/" + dep.ID + "/logs", "GET /deployments/" + dep.ID + "/logs/history",
	} {
		method, path, _ := strings.Cut(call, " ")
		rec := do(f.owner, method, "/api/projects/report-pg"+path, `{}`)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "is a page") {
			t.Errorf("%s: %d %s", call, rec.Code, rec.Body)
		}
	}
	for _, path := range []string{"", "/deployments", "/activity", "/app-auth", "/access"} {
		if rec := do(f.owner, http.MethodGet, "/api/projects/report-pg"+path, ""); rec.Code != http.StatusOK {
			t.Errorf("GET %s: %d %s", path, rec.Code, rec.Body)
		}
	}
	internal := NewInternalHandler(f.st, "internal")
	git := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set(InternalTokenHeader, "internal")
		internal.ServeHTTP(w, r)
	})
	rec := do(git, http.MethodPost, "/internal/authorize", `{"slug":"report-pg","action":"write","token":"`+f.apiFixture.owner+`"}`)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "app2it publish") {
		t.Errorf("git push: %d %s", rec.Code, rec.Body)
	}
}

func TestPageNamesAndAppNamesDontMeet(t *testing.T) {
	f := newPageFixture(t, checks.Report, true)
	// A page may share its name with an app, or use one that apps can't.
	for _, name := range []string{"demo", "api", strings.Repeat("a", models.MaxPageName)} {
		page := decode[models.PublishResponse](t, do(f.owner, http.MethodPut, "/api/pages/"+name, "<p>1"), http.StatusCreated)
		if page.Project.Slug != name+"-pg" || page.Project.Name != name {
			t.Errorf("%s: slug %q, name %q", name, page.Project.Slug, page.Project.Name)
		}
		if again := decode[models.PublishResponse](t, do(f.owner, http.MethodPut, "/api/pages/"+name+"-pg", "<p>2"), http.StatusOK); again.Version != 2 {
			t.Errorf("%s-pg made another page", name)
		}
	}
	rec := do(f.owner, http.MethodPost, "/api/projects", `{"name":"Sales","slug":"sales-pg"}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "only pages") {
		t.Errorf("an app named like a page: %d %s", rec.Code, rec.Body)
	}
}
