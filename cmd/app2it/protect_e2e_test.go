package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/app2it/app2it/pkg/api"
	"github.com/app2it/app2it/pkg/auth"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

type noProtectionRoutes struct{}

func (noProtectionRoutes) ApplyProtection(context.Context, *models.Project) error { return nil }

// TestProtectEndToEnd: an owner protects a project, grants a user and makes
// it public again; a viewer sees the status but cannot change it.
func TestProtectEndToEnd(t *testing.T) {
	bin := buildCLI(t)
	ctx := context.Background()
	st := store.NewMemStore()
	_, adminTok, _ := auth.CreateUser(ctx, st, "admin@example.com", "Admin", true)
	_, leadTok, _ := auth.CreateUser(ctx, st, "lead@example.com", "Lead", false)
	_, devTok, _ := auth.CreateUser(ctx, st, "dev@example.com", "Dev", false)
	mux := http.NewServeMux()
	mux.Handle("/api/", api.NewHandler(st, nil, "", api.WithAppProtection(noProtectionRoutes{})))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	as := func(token string) *builder {
		d := newBuilder(t, bin, server.URL)
		d.env = append(d.env, "APP2IT_TOKEN="+token)
		return d
	}
	admin, lead, dev := as(adminTok), as(leadTok), as(devTok)
	dir := t.TempDir()
	if _, err := apiClient(server.URL, leadTok).CreateProject(ctx, projectRequest("Gate", "gate", "")); err != nil {
		t.Fatal(err)
	}
	admin.run(dir, "app2it", "team", "create", "default", "readers")
	admin.run(dir, "app2it", "team", "add", "default", "readers", "dev@example.com")
	lead.run(dir, "app2it", "access", "grant", "readers", "viewer", "--project", "gate")

	expect := func(out string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(out, w) {
				t.Fatalf("missing %q in:\n%s", w, out)
			}
		}
	}
	expect(lead.run(dir, "app2it", "protect", "--project", "gate"), "gate is public")
	expect(lead.run(dir, "app2it", "protect", "on", "--project", "gate"), "gate is protected", "only the project's owner and teams with access")
	expect(lead.run(dir, "app2it", "protect", "grant", "--user", "dev@example.com", "--role", "admin", "--project", "gate"), "dev@example.com", "admin")
	expect(lead.run(dir, "app2it", "protect", "grant", "--team", "readers", "--project", "gate"), "team readers", "user")
	if out, err := lead.try(dir, "app2it", "protect", "grant", "--team", "readers", "--user", "dev@example.com", "--project", "gate"); err == nil || !strings.Contains(out, "exactly one") {
		t.Fatalf("both --team and --user: %v\n%s", err, out)
	}
	if out, err := lead.try(dir, "app2it", "protect", "off", "--project", "gate"); err == nil || !strings.Contains(out, "--yes") {
		t.Fatalf("off without a terminal or --yes: %v\n%s", err, out)
	}
	expect(dev.run(dir, "app2it", "protect", "--project", "gate"), "gate is protected", "Only project owners, organization owners and platform admins")
	if out, err := dev.try(dir, "app2it", "protect", "off", "--yes", "--project", "gate"); err == nil || !strings.Contains(out, "owner") {
		t.Fatalf("viewer turned protection off: %v\n%s", err, out)
	}
	expect(lead.run(dir, "app2it", "protect", "revoke", "--user", "dev@example.com", "--role", "admin", "--project", "gate"), "team readers")
	expect(lead.run(dir, "app2it", "protect", "off", "--yes", "--project", "gate"), "gate is public")

	// Where every app must use sign-in, the owner asks and an admin approves.
	strict := http.NewServeMux()
	strict.Handle("/api/", api.NewHandler(st, nil, "", api.WithAppProtection(noProtectionRoutes{}), api.WithSignInRequired(true)))
	strictServer := httptest.NewServer(strict)
	t.Cleanup(strictServer.Close)
	server = strictServer
	admin, lead = as(adminTok), as(leadTok)
	lead.run(dir, "app2it", "protect", "on", "--project", "gate")
	if out, err := lead.try(dir, "app2it", "protect", "off", "--yes", "--project", "gate"); err == nil || !strings.Contains(out, "--reason") {
		t.Fatalf("off without a reason: %v\n%s", err, out)
	}
	expect(lead.run(dir, "app2it", "protect", "off", "--yes", "--reason", "a game", "--project", "gate"), "gate is protected", "Waiting for a platform admin to make it public: a game")
	expect(admin.run(dir, "app2it", "admin", "apps"), "asks to be public: a game")
	expect(admin.run(dir, "app2it", "admin", "allow-public", "gate"), "gate is public")
	expect(lead.run(dir, "app2it", "protect", "--project", "gate"), "gate is public")
}
