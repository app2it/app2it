package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/appit-platform/appit/pkg/models"
)

// TestDeveloperActionsAreAudited: project, deploy, env, token and push
// actions land in the audit log, attributed to the developer, without
// secret values or tokens.
func TestDeveloperActionsAreAudited(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	owner := withToken(f.h, f.owner)
	admin := withToken(f.h, f.adminToken)
	const secret = "s3cr3t-value-never-logged"

	steps := []struct{ method, path, body string }{
		{http.MethodPost, "/api/projects", `{"name":"shop"}`},
		{http.MethodPatch, "/api/projects/shop", `{"manual_deploy":true}`},
		{http.MethodPost, "/api/projects/demo/deployments", `{}`},
		{http.MethodPost, "/api/projects/demo/env", `[{"key":"API_KEY","value":"` + secret + `","secret":true},{"key":"MODE","value":"prod"}]`},
		{http.MethodDelete, "/api/projects/demo/env/MODE", ""},
	}
	for _, s := range steps {
		if rec := do(owner, s.method, s.path, s.body); rec.Code >= 300 {
			t.Fatalf("%s %s: status %d: %s", s.method, s.path, rec.Code, rec.Body)
		}
	}
	created := decode[models.CreateTokenResponse](t, do(owner, http.MethodPost, "/api/tokens", `{"name":"ci"}`), http.StatusCreated)
	if rec := do(owner, http.MethodDelete, "/api/tokens/"+created.APIToken.ID, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("revoke: %d", rec.Code)
	}
	internal := NewInternalHandler(f.st, "")
	push, _ := json.Marshal(models.PushEvent{ProjectSlug: "demo", Branch: "main", CommitSHA: testSHA, PushedBy: "owner@example.com"})
	if rec := do(internal, http.MethodPost, "/internal/deploy", string(push)); rec.Code >= 300 {
		t.Fatalf("push: %d %s", rec.Code, rec.Body)
	}
	// demo has auto-deploy off, so the push is recorded as ignored. Failed
	// requests are not actions.
	do(owner, http.MethodDelete, "/api/projects/demo/env/NOPE", "")

	events := decode[[]*models.AuditEvent](t, do(admin, http.MethodGet, "/api/admin/audit", ""), http.StatusOK)
	if _, err := models.VerifyAuditChain(events, 0, ""); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range events {
		got = append(got, e.Action+":"+e.TargetType)
		raw := e.ActorEmail + e.Source
		for k, v := range e.Detail {
			raw += k + "=" + v
		}
		if strings.Contains(raw, secret) || strings.Contains(raw, created.Token) {
			t.Fatalf("event %d leaks a secret: %+v", e.Seq, e)
		}
		if e.ActorEmail != "owner@example.com" {
			t.Errorf("event %s by %q, want the owner", e.Action, e.ActorEmail)
		}
	}
	want := []string{"project.create:project", "project.update:project", "deploy.request:project",
		"env.set:project", "env.unset:project", "token.create:token", "token.revoke:token", "git.push:project"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("audit actions:\n got %v\nwant %v", got, want)
	}
	if d := events[3].Detail; d["keys"] != "API_KEY,MODE" || d["secret_keys"] != "API_KEY" {
		t.Errorf("env.set detail = %v", d)
	}
	if d := events[7].Detail; d["branch"] != "main" || d["commit"] != testSHA || d["outcome"] != models.PushIgnored || events[7].Source != "git-server" {
		t.Errorf("git.push = %+v", events[7])
	}
	if events[7].ActorID == "" {
		t.Error("git.push not attributed to the pushing user's ID")
	}
}
