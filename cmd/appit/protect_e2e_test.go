package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/appit-platform/appit/pkg/api"
	"github.com/appit-platform/appit/pkg/auth"
	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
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
	as := func(token string) *developer {
		d := newDeveloper(t, bin, server.URL)
		d.env = append(d.env, "APPIT_TOKEN="+token)
		return d
	}
	admin, lead, dev := as(adminTok), as(leadTok), as(devTok)
	dir := t.TempDir()
	if _, err := apiClient(server.URL, leadTok).CreateProject(ctx, projectRequest("Gate", "gate", "")); err != nil {
		t.Fatal(err)
	}
	admin.run(dir, "appit", "team", "create", "default", "readers")
	admin.run(dir, "appit", "team", "add", "default", "readers", "dev@example.com")
	lead.run(dir, "appit", "access", "grant", "readers", "viewer", "--project", "gate")

	expect := func(out string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(out, w) {
				t.Fatalf("missing %q in:\n%s", w, out)
			}
		}
	}
	expect(lead.run(dir, "appit", "protect", "--project", "gate"), "gate is public")
	expect(lead.run(dir, "appit", "protect", "on", "--project", "gate"), "gate is protected", "only project members can sign in")
	expect(lead.run(dir, "appit", "protect", "grant", "--user", "dev@example.com", "--role", "admin", "--project", "gate"), "dev@example.com", "admin")
	expect(lead.run(dir, "appit", "protect", "grant", "--team", "readers", "--project", "gate"), "team readers", "user")
	if out, err := lead.try(dir, "appit", "protect", "grant", "--team", "readers", "--user", "dev@example.com", "--project", "gate"); err == nil || !strings.Contains(out, "exactly one") {
		t.Fatalf("both --team and --user: %v\n%s", err, out)
	}
	if out, err := lead.try(dir, "appit", "protect", "off", "--project", "gate"); err == nil || !strings.Contains(out, "--yes") {
		t.Fatalf("off without a terminal or --yes: %v\n%s", err, out)
	}
	expect(dev.run(dir, "appit", "protect", "--project", "gate"), "gate is protected", "Only project owners, organization owners and platform admins")
	if out, err := dev.try(dir, "appit", "protect", "off", "--yes", "--project", "gate"); err == nil || !strings.Contains(out, "owner") {
		t.Fatalf("viewer turned protection off: %v\n%s", err, out)
	}
	expect(lead.run(dir, "appit", "protect", "revoke", "--user", "dev@example.com", "--role", "admin", "--project", "gate"), "team readers")
	expect(lead.run(dir, "appit", "protect", "off", "--yes", "--project", "gate"), "gate is public")
}
