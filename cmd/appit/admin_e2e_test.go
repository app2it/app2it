package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/appit-platform/appit/pkg/api"
	"github.com/appit-platform/appit/pkg/auth"
	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

// TestAdminUserManagementEndToEnd drives the user-management commands of the
// real CLI binary against the real API: disable, soft delete, transfer of the
// orphaned project, token reset, and the verified audit log.
func TestAdminUserManagementEndToEnd(t *testing.T) {
	bin := buildCLI(t)
	ctx := context.Background()
	st := store.NewMemStore()
	_, adminToken, err := auth.CreateUser(ctx, st, "admin@example.com", "Admin", true)
	if err != nil {
		t.Fatal(err)
	}
	leaver, leaverToken, err := auth.CreateUser(ctx, st, "leaver@example.com", "Leaver", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := auth.CreateUser(ctx, st, "heir@example.com", "Heir", false); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateProject(ctx, &models.Project{ID: "prj_1", OwnerID: leaver.ID, Slug: "shop", DefaultBranch: "main"}); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/api/", api.NewHandler(st, nil, ""))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	admin := newDeveloper(t, bin, server.URL)
	admin.env = append(admin.env, "APPIT_TOKEN="+adminToken)
	leaverDev := newDeveloper(t, bin, server.URL)
	leaverDev.env = append(leaverDev.env, "APPIT_TOKEN="+leaverToken)
	dir := t.TempDir()

	out := admin.run(dir, "appit", "admin", "users")
	if !strings.Contains(out, "leaver@example.com") || !strings.Contains(out, "active") {
		t.Fatalf("users:\n%s", out)
	}

	admin.run(dir, "appit", "admin", "disable", "leaver@example.com")
	if out, err := leaverDev.try(dir, "appit", "tokens", "list"); err == nil || !strings.Contains(out, "disabled") {
		t.Fatalf("disabled user could still use the CLI: %v\n%s", err, out)
	}
	if out, err := admin.try(dir, "appit", "admin", "disable", "admin@example.com"); err == nil || !strings.Contains(out, "your own account") {
		t.Fatalf("admin disabled themselves: %v\n%s", err, out)
	}
	if out, err := admin.try(dir, "appit", "admin", "delete", "leaver@example.com"); err == nil || !strings.Contains(out, "reason") {
		t.Fatalf("delete without --reason: %v\n%s", err, out)
	}
	out = admin.run(dir, "appit", "admin", "delete", "leaver@example.com", "--reason", "left the company")
	if !strings.Contains(out, "need a new owner: shop") {
		t.Fatalf("delete:\n%s", out)
	}
	if out := admin.run(dir, "appit", "admin", "users"); strings.Contains(out, "leaver@") {
		t.Fatalf("deleted user still listed:\n%s", out)
	}
	if out := admin.run(dir, "appit", "admin", "users", "--all"); !strings.Contains(out, "deleted") {
		t.Fatalf("users --all:\n%s", out)
	}
	if out := admin.run(dir, "appit", "admin", "user", "leaver@example.com"); !strings.Contains(out, "left the company") {
		t.Fatalf("user:\n%s", out)
	}
	if out := admin.run(dir, "appit", "admin", "projects", "--needs-owner"); !strings.Contains(out, "shop") {
		t.Fatalf("projects --needs-owner:\n%s", out)
	}
	if out := admin.run(dir, "appit", "admin", "transfer", "shop", "--to", "heir@example.com"); !strings.Contains(out, "shop now belongs to heir@example.com") {
		t.Fatalf("transfer:\n%s", out)
	}
	if out := admin.run(dir, "appit", "admin", "projects", "--needs-owner"); strings.Contains(out, "shop") {
		t.Fatalf("transferred project still needs an owner:\n%s", out)
	}

	out = admin.run(dir, "appit", "admin", "reset-tokens", "heir@example.com", "--issue", "--name", "after-incident")
	var issued string
	for _, line := range strings.Split(out, "\n") {
		if f := strings.TrimSpace(line); strings.HasPrefix(f, auth.TokenPrefix) {
			issued = f
		}
	}
	if !strings.Contains(out, "Revoked 1 token(s)") || issued == "" {
		t.Fatalf("reset-tokens:\n%s", out)
	}
	heir := newDeveloper(t, bin, server.URL)
	heir.env = append(heir.env, "APPIT_TOKEN="+issued)
	heir.run(dir, "appit", "tokens", "list")

	out = admin.run(dir, "appit", "admin", "audit")
	for _, want := range []string{"user.disable", "user.delete", "project.transfer", "user.tokens.reset", "reason=left the company"} {
		if !strings.Contains(out, want) {
			t.Errorf("audit lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, issued) {
		t.Fatal("audit output contains the issued token")
	}
	if out := admin.run(dir, "appit", "admin", "audit", "--verify"); !strings.Contains(out, "Audit log intact: 4 events") {
		t.Fatalf("audit --verify:\n%s", out)
	}
	lines := strings.Split(strings.TrimSpace(admin.run(dir, "appit", "admin", "audit", "--json", "--after", "2")), "\n")
	var e models.AuditEvent
	if len(lines) != 2 || json.Unmarshal([]byte(lines[0]), &e) != nil || e.Seq != 3 {
		t.Fatalf("audit --json --after 2:\n%s", strings.Join(lines, "\n"))
	}
	if out, err := leaverDev.try(dir, "appit", "admin", "audit"); err == nil {
		t.Fatalf("deleted non-admin read the audit log:\n%s", out)
	}
}
