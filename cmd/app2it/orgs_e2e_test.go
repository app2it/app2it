package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/app2it/app2it/pkg/api"
	"github.com/app2it/app2it/pkg/auth"
	"github.com/app2it/app2it/pkg/client"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

// TestOrganizationsEndToEnd: an admin creates an organization and its
// owner; the owner builds a team, creates a project in the organization and
// grants the team access; a team member then sees the project with that role.
func TestOrganizationsEndToEnd(t *testing.T) {
	bin := buildCLI(t)
	ctx := context.Background()
	st := store.NewMemStore()
	_, adminTok, _ := auth.CreateUser(ctx, st, "admin@example.com", "Admin", true)
	_, leadTok, _ := auth.CreateUser(ctx, st, "lead@example.com", "Lead", false)
	_, devTok, _ := auth.CreateUser(ctx, st, "dev@example.com", "Dev", false)
	mux := http.NewServeMux()
	mux.Handle("/api/", api.NewHandler(st, nil, ""))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	as := func(token string) *builder {
		d := newBuilder(t, bin, server.URL)
		d.env = append(d.env, "APP2IT_TOKEN="+token)
		return d
	}
	admin, lead, dev := as(adminTok), as(leadTok), as(devTok)
	dir := t.TempDir()

	admin.run(dir, "app2it", "org", "create", "payments", "--name", "Payments")
	admin.run(dir, "app2it", "org", "add", "payments", "lead@example.com", "--owner")
	lead.run(dir, "app2it", "team", "create", "payments", "checkout")
	if out, err := lead.try(dir, "app2it", "team", "add", "payments", "checkout", "dev@example.com"); err == nil || !strings.Contains(out, "not a member of the organization") {
		t.Fatalf("team add before org membership: %v\n%s", err, out)
	}
	lead.run(dir, "app2it", "org", "add", "payments", "dev@example.com")
	if out := lead.run(dir, "app2it", "team", "add", "payments", "checkout", "dev@example.com"); !strings.Contains(out, "dev@example.com") {
		t.Fatalf("team add:\n%s", out)
	}
	// The lead creates a project in the organization through the API, as
	// `app2it init --org payments` would.
	c := lead.run(dir, "app2it", "orgs")
	if !strings.Contains(c, "payments") || !strings.Contains(c, "owner") {
		t.Fatalf("orgs:\n%s", c)
	}
	if _, err := apiClient(server.URL, leadTok).CreateProject(ctx, projectRequest("Pay API", "pay-api", "payments")); err != nil {
		t.Fatal(err)
	}
	if out := dev.run(dir, "app2it", "projects"); strings.Contains(out, "pay-api") {
		t.Fatalf("dev sees the project before any grant:\n%s", out)
	}
	if out := lead.run(dir, "app2it", "access", "grant", "checkout", "builder", "--project", "pay-api"); !strings.Contains(out, "checkout") {
		t.Fatalf("grant:\n%s", out)
	}
	if out := dev.run(dir, "app2it", "projects"); !strings.Contains(out, "pay-api") || !strings.Contains(out, "builder") {
		t.Fatalf("dev projects after grant:\n%s", out)
	}
	if out, err := dev.try(dir, "app2it", "access", "grant", "checkout", "maintainer", "--project", "pay-api"); err == nil || !strings.Contains(out, "needs owner") {
		t.Fatalf("builder changing access: %v\n%s", err, out)
	}
	// A service account for CI, with a scoped token.
	lead.run(dir, "app2it", "sa", "create", "payments", "ci")
	lead.run(dir, "app2it", "team", "add", "payments", "checkout", "ci.payments@service.invalid")
	tokOut := lead.run(dir, "app2it", "sa", "token", "payments", "ci", "--project", "pay-api", "--role", "viewer", "--expires", "24h")
	ciToken := strings.TrimSpace(tokOut[strings.LastIndex(strings.TrimSpace(tokOut), "\n")+1:])
	if !strings.HasPrefix(ciToken, auth.TokenPrefix) {
		t.Fatalf("sa token output:\n%s", tokOut)
	}
	ci := as(ciToken)
	if out := ci.run(dir, "app2it", "projects"); !strings.Contains(out, "pay-api") || !strings.Contains(out, "viewer") {
		t.Fatalf("CI token projects:\n%s", out)
	}
	if out, err := ci.try(dir, "app2it", "tokens", "list"); err == nil || !strings.Contains(out, "scoped") {
		t.Fatalf("scoped token listing tokens: %v\n%s", err, out)
	}
	out := lead.run(dir, "app2it", "org", "show", "payments")
	teamLine := ""
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "checkout:") {
			teamLine = line
		}
	}
	if !strings.Contains(teamLine, "dev@example.com") || !strings.Contains(teamLine, "ci.payments@service.invalid") || !strings.Contains(out, "lead@example.com") {
		t.Fatalf("org show:\n%s", out)
	}
	lead.run(dir, "app2it", "access", "revoke", "checkout", "--project", "pay-api")
	if out := dev.run(dir, "app2it", "projects"); strings.Contains(out, "pay-api") {
		t.Fatalf("dev still sees the project after revoke:\n%s", out)
	}
}

func apiClient(url, token string) *client.Client { return &client.Client{BaseURL: url, Token: token} }

func projectRequest(name, slug, org string) models.CreateProjectRequest {
	return models.CreateProjectRequest{Name: name, Slug: slug, Org: org}
}
