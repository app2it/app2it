package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/app2it/app2it/pkg/github"
	"github.com/app2it/app2it/pkg/models"
)

type fakeApp struct {
	installed map[string]int64
	files     map[string]string // "owner/repo:path"
	comments  []string
}

func (f *fakeApp) Installation(_ context.Context, repo string) (int64, error) {
	if id, ok := f.installed[repo]; ok {
		return id, nil
	}
	return 0, github.ErrNotInstalled
}
func (f *fakeApp) Token(context.Context, int64) (string, error) { return "ghs_token", nil }
func (f *fakeApp) File(_ context.Context, _ int64, repo, path string) ([]byte, error) {
	if s, ok := f.files[repo+":"+path]; ok {
		return []byte(s), nil
	}
	return nil, github.ErrNoFile
}
func (f *fakeApp) OpenPullRequests(context.Context, int64, string, string) ([]int, error) {
	return []int{7}, nil
}
func (f *fakeApp) UpsertComment(_ context.Context, _ int64, repo string, pr int, marker, body string) error {
	f.comments = append(f.comments, repo+"#"+itoa(pr)+": "+body)
	return nil
}

func itoa(i int) string { b, _ := json.Marshal(i); return string(b) }

type fakeMirror struct{ reqs []models.MirrorRequest }

func (f *fakeMirror) Mirror(_ context.Context, slug string, req models.MirrorRequest) error {
	f.reqs = append(f.reqs, req)
	return nil
}

const webhookSecret = "a-webhook-secret-of-enough-length"

func deliver(h http.Handler, event, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/webhooks/github", strings.NewReader(body))
	mac := hmac.New(sha256.New, []byte(webhookSecret))
	mac.Write([]byte(body))
	req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	req.Header.Set("X-GitHub-Event", event)
	req.Header.Set("X-GitHub-Delivery", "d-1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestGitHubConnectAndWebhooks(t *testing.T) {
	ctx := context.Background()
	app := &fakeApp{installed: map[string]int64{"acme/shop": 42}, files: map[string]string{"acme/shop:app2it.toml": "[github]\nprojects = [\"prj_1\"]\n"}}
	mirror := &fakeMirror{}
	settings := GitHubSettings{App: app, Mirror: mirror, WebhookSecret: []byte(webhookSecret), WebURL: "https://github.com"}
	f := newFixture(t, &fakeResolver{})
	f.h = NewHandler(f.st, &fakeResolver{}, "http://git.test", WithGitHub(settings))
	h := withToken(f.h, f.owner)
	if rec := do(h, http.MethodPatch, "/api/projects/demo", `{"manual_deploy":false}`); rec.Code != http.StatusOK {
		t.Fatal(rec.Body)
	}

	if rec := do(h, http.MethodPut, "/api/projects/demo/github", `{"repo":"acme/other"}`); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "not installed") {
		t.Fatalf("connect without installation: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, http.MethodPut, "/api/projects/demo/github", `{"repo":"not a repo"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid repo: %d", rec.Code)
	}
	if rec := do(h, http.MethodPut, "/api/projects/demo/github", `{"repo":"acme/shop"}`); rec.Code != http.StatusOK {
		t.Fatalf("connect: %d %s", rec.Code, rec.Body)
	}
	if p, _ := f.st.GetProjectByID(ctx, "prj_1"); p.GitHubRepo != "acme/shop" || p.GitHubInstallationID != 42 {
		t.Fatalf("project = %+v", p)
	}

	handler := &webhookHandler{store: f.st, opts: buildOptions([]Option{WithGitHub(settings)}), run: func(fn func()) { fn() }}
	serve := http.HandlerFunc(handler.serve)

	push := func(branch, sha string, deleted bool) string {
		b, _ := json.Marshal(map[string]any{"ref": "refs/heads/" + branch, "after": sha, "deleted": deleted,
			"repository": map[string]any{"full_name": "acme/shop"}, "sender": map[string]any{"login": "ada"}, "installation": map[string]any{"id": 42}})
		return string(b)
	}
	// Unsigned or wrongly signed deliveries are refused.
	bad := httptest.NewRequest(http.MethodPost, "/webhooks/github", strings.NewReader(push("main", testSHA, false)))
	bad.Header.Set("X-GitHub-Event", "push")
	bad.Header.Set("X-Hub-Signature-256", "sha256=00")
	rec := httptest.NewRecorder()
	serve.ServeHTTP(rec, bad)
	if rec.Code != http.StatusUnauthorized || len(mirror.reqs) != 0 {
		t.Fatalf("bad signature: %d", rec.Code)
	}

	if rec := deliver(serve, "push", push("main", testSHA, false)); rec.Code != http.StatusAccepted {
		t.Fatalf("push: %d %s", rec.Code, rec.Body)
	}
	if rec := deliver(serve, "push", push("feature/x", testSHA, false)); rec.Code != http.StatusAccepted {
		t.Fatalf("branch push: %d", rec.Code)
	}
	deliver(serve, "push", `{"ref":"refs/tags/v1","after":"`+testSHA+`","repository":{"full_name":"acme/shop"}}`)
	deliver(serve, "push", push("feature/x", "", true))
	if len(mirror.reqs) != 3 {
		t.Fatalf("mirrors = %+v (tags must be ignored)", mirror.reqs)
	}
	m := mirror.reqs[0]
	if m.URL != "https://github.com/acme/shop.git" || m.Token != "ghs_token" || m.Branch != "main" || m.SHA != testSHA || !mirror.reqs[2].Deleted {
		t.Fatalf("mirror requests = %+v", mirror.reqs)
	}
	deps, _ := f.st.ListDeploymentsByProject(ctx, "prj_1")
	if len(deps) != 2 {
		t.Fatalf("deployments = %d, want main and the preview", len(deps))
	}
	if pv, err := f.st.GetPreview(ctx, "prj_1", "feature/x"); err != nil || !pv.RemoveRequested {
		t.Fatalf("deleting the GitHub branch must remove the preview: %+v %v", pv, err)
	}
	events, _ := f.st.ListAuditEvents(ctx, 0, 100)
	var sources []string
	for _, e := range events {
		if e.Action == models.AuditGitPush {
			sources = append(sources, e.Source+"/"+e.ActorID)
		}
	}
	if len(sources) != 3 || sources[0] != "github/github:ada" {
		t.Fatalf("push audit = %v", sources)
	}

	// A pull request opened after its preview deployed gets the comment;
	// forks never do.
	if err := f.st.SetPreviewDeployment(ctx, "prj_1", "feature/x", "dep_p", testSHA, "https://x", ""); err != nil {
		t.Fatal(err)
	}
	pr := func(head string) string {
		return `{"action":"opened","number":7,"pull_request":{"head":{"ref":"feature/x","repo":{"full_name":"` + head + `"}}},"repository":{"full_name":"acme/shop"},"installation":{"id":42}}`
	}
	deliver(serve, "pull_request", pr("fork/shop"))
	deliver(serve, "pull_request", pr("acme/shop"))
	if len(app.comments) != 1 || !strings.Contains(app.comments[0], "acme/shop#7") || !strings.Contains(app.comments[0], "app2it preview url feature/x --project demo") ||
		strings.Contains(app.comments[0], "_app2it/auth") {
		t.Fatalf("comments = %v", app.comments)
	}

	// The routed handler acknowledges other events (such as ping) too.
	if rec := deliver(NewGitHubWebhookHandler(f.st, WithGitHub(settings)), "ping", `{}`); rec.Code != http.StatusAccepted {
		t.Fatalf("ping: %d", rec.Code)
	}

	if rec := do(h, http.MethodDelete, "/api/projects/demo/github", ""); rec.Code != http.StatusOK {
		t.Fatalf("disconnect: %d", rec.Code)
	}
	if p, _ := f.st.GetProjectByID(ctx, "prj_1"); p.GitHubRepo != "" {
		t.Fatal("still connected")
	}
	// Without a configured App there is nothing to connect.
	plain := withToken(NewHandler(f.st, &fakeResolver{}, "http://git.test"), f.owner)
	if rec := do(plain, http.MethodPut, "/api/projects/demo/github", `{"repo":"acme/shop"}`); rec.Code != http.StatusNotImplemented {
		t.Fatalf("connect without App: %d", rec.Code)
	}
	if rec := deliver(NewGitHubWebhookHandler(f.st), "push", push("main", testSHA, false)); rec.Code != http.StatusNotFound {
		t.Fatalf("webhook without App: %d", rec.Code)
	}
}

func TestPushesToGitHubProjectsAreRefused(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, &fakeResolver{})
	p, _ := f.st.GetProjectByID(ctx, "prj_1")
	p.GitHubRepo, p.GitHubInstallationID = "acme/shop", 42
	if err := f.st.UpdateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	h := NewInternalHandler(f.st, "")
	for action, want := range map[string]int{models.GitWrite: http.StatusForbidden, models.GitRead: http.StatusOK} {
		body, _ := json.Marshal(models.AuthorizeRequest{Token: f.owner, Slug: "demo", Action: action})
		rec := do(h, http.MethodPost, "/internal/authorize", string(body))
		if rec.Code != want || (want == http.StatusForbidden && !strings.Contains(rec.Body.String(), "push there instead")) {
			t.Errorf("%s: %d %s", action, rec.Code, rec.Body)
		}
	}
}

// The App can see every repository it is installed on; the person connecting
// one may not. Only the repository itself can let a project in.
func TestConnectNeedsTheRepositoryToNameTheProject(t *testing.T) {
	ctx := context.Background()
	app := &fakeApp{installed: map[string]int64{"acme/payroll": 42}, files: map[string]string{}}
	f := newFixture(t, &fakeResolver{})
	h := withToken(NewHandler(f.st, &fakeResolver{}, "http://git.test", WithGitHub(GitHubSettings{App: app, WebURL: "https://github.com"})), f.owner)
	connect := func() *httptest.ResponseRecorder {
		return do(h, http.MethodPut, "/api/projects/demo/github", `{"repo":"acme/payroll"}`)
	}
	for name, file := range map[string]string{
		"other project": "[github]\nprojects = [\"prj_other\"]\n",
		"the slug":      "[github]\nprojects = [\"demo\"]\n",
		"no section":    "[run]\nnode = \"26\"\n",
		"not TOML":      "[github\n",
		"no file":       "",
	} {
		app.files = map[string]string{"acme/payroll:app2it.toml": file}
		if name == "no file" {
			app.files = nil
		}
		rec := connect()
		if p, _ := f.st.GetProjectByID(ctx, "prj_1"); rec.Code != http.StatusConflict || p.GitHubRepo != "" {
			t.Errorf("%s: %d %s, connected to %q", name, rec.Code, rec.Body, p.GitHubRepo)
		}
	}
	app.files = nil
	if body := connect().Body.String(); !strings.Contains(body, "app2it.toml") || !strings.Contains(body, "prj_1") {
		t.Errorf("the refusal doesn't say what to add: %s", body)
	}

	// A project in a subdirectory uses the file there.
	app.files = map[string]string{"acme/payroll:app2it.toml": "[github]\nprojects = [\"prj_1\"]\n"}
	p, _ := f.st.GetProjectByID(ctx, "prj_1")
	p.RootDir = "apps/web"
	if err := f.st.UpdateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	if rec := connect(); rec.Code != http.StatusConflict {
		t.Fatalf("file in another directory: %d", rec.Code)
	}
	app.files["acme/payroll:apps/web/app2it.toml"] = "[run]\nnode = \"26\"\n[github]\nprojects = [\"prj_other\", \"prj_1\"]\n"
	if rec := connect(); rec.Code != http.StatusOK {
		t.Fatalf("connect: %d %s", rec.Code, rec.Body)
	}
	if p, _ := f.st.GetProjectByID(ctx, "prj_1"); p.GitHubRepo != "acme/payroll" || !p.GitHubConfirmed {
		t.Fatalf("project = %+v", p)
	}
}

func TestInventoryListsUnconfirmedGitHubConnections(t *testing.T) {
	item := models.AppInventoryItem{GitHubRepo: "acme/shop"}
	if got := inventoryAttention(item); len(got) != 1 || !strings.Contains(got[0], "acme/shop") {
		t.Errorf("unconfirmed: %q", got)
	}
	item.GitHubConfirmed = true
	if got := inventoryAttention(item); len(got) != 0 {
		t.Errorf("confirmed: %q", got)
	}
}
