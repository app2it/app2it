package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/appit-platform/appit/pkg/api"
	"github.com/appit-platform/appit/pkg/auth"
	"github.com/appit-platform/appit/pkg/store"
)

func TestQuotasEndToEnd(t *testing.T) {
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
	as := func(token string) *developer {
		d := newDeveloper(t, bin, server.URL)
		d.env = append(d.env, "APPIT_TOKEN="+token)
		return d
	}
	admin, lead, dev := as(adminTok), as(leadTok), as(devTok)
	dir := t.TempDir()

	admin.run(dir, "appit", "org", "create", "payments")
	admin.run(dir, "appit", "org", "add", "payments", "lead@example.com", "--owner")
	admin.run(dir, "appit", "org", "add", "payments", "dev@example.com")

	out := lead.run(dir, "appit", "org", "quota", "payments")
	for _, want := range []string{"org_projects", "100", "user_projects", "10", "org_builds", "5", "project_builds", "2", "dev@example.com"} {
		if !strings.Contains(out, want) {
			t.Fatalf("quota view lacks %q:\n%s", want, out)
		}
	}
	if out, err := dev.try(dir, "appit", "org", "quota", "payments"); err == nil {
		t.Fatalf("a member read the quotas:\n%s", out)
	}
	if out, err := lead.try(dir, "appit", "org", "quota", "payments", "--ceiling", "org_builds=9"); err == nil || !strings.Contains(out, "platform admin") {
		t.Fatalf("owner set a ceiling: %v\n%s", err, out)
	}
	lead.run(dir, "appit", "org", "quota", "payments", "--set", "org_projects=1")
	if _, err := apiClient(server.URL, leadTok).CreateProject(ctx, projectRequest("Pay API", "pay-api", "payments")); err != nil {
		t.Fatal(err)
	}
	_, err := apiClient(server.URL, leadTok).CreateProject(ctx, projectRequest("Pay Web", "pay-web", "payments"))
	if err == nil || !strings.Contains(err.Error(), "1 of 1 allowed projects") {
		t.Fatalf("second project over the limit: %v", err)
	}

	admin.run(dir, "appit", "org", "quota", "payments", "--ceiling", "user_projects=20", "--set", "org_projects=inherit")
	out = lead.run(dir, "appit", "org", "quota", "payments", "--member", "dev@example.com", "--projects", "15")
	var row []string
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) > 0 && f[0] == "dev@example.com" {
			row = f
		}
	}
	if strings.Join(row, " ") != "dev@example.com 0 15 15" {
		t.Fatalf("member limit row = %q:\n%s", row, out)
	}
	if out, err := lead.try(dir, "appit", "org", "quota", "payments", "--member", "dev@example.com", "--projects", "25"); err == nil || !strings.Contains(out, "ceiling") {
		t.Fatalf("member limit above the ceiling: %v\n%s", err, out)
	}
	lead.run(dir, "appit", "org", "quota", "payments", "--member", "dev@example.com", "--clear")

	out = admin.run(dir, "appit", "admin", "quota", "--set", "org_builds=unlimited")
	if !strings.Contains(out, "org_builds") || !strings.Contains(out, "unlimited") || !strings.Contains(out, "payments") {
		t.Fatalf("admin quota:\n%s", out)
	}
	if out, err := admin.try(dir, "appit", "admin", "quota", "--set", "user_projects=unlimited"); err == nil {
		t.Fatalf("unlimited per-user default accepted:\n%s", out)
	}
}
