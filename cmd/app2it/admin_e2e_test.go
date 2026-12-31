package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/app2it/app2it/pkg/api"
	"github.com/app2it/app2it/pkg/auth"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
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

	admin := newBuilder(t, bin, server.URL)
	admin.env = append(admin.env, "APP2IT_TOKEN="+adminToken)
	leaverDev := newBuilder(t, bin, server.URL)
	leaverDev.env = append(leaverDev.env, "APP2IT_TOKEN="+leaverToken)
	dir := t.TempDir()

	out := admin.run(dir, "app2it", "admin", "users")
	if !strings.Contains(out, "leaver@example.com") || !strings.Contains(out, "active") {
		t.Fatalf("users:\n%s", out)
	}

	admin.run(dir, "app2it", "admin", "disable", "leaver@example.com")
	if out, err := leaverDev.try(dir, "app2it", "tokens", "list"); err == nil || !strings.Contains(out, "disabled") {
		t.Fatalf("disabled user could still use the CLI: %v\n%s", err, out)
	}
	if out, err := admin.try(dir, "app2it", "admin", "disable", "admin@example.com"); err == nil || !strings.Contains(out, "your own account") {
		t.Fatalf("admin disabled themselves: %v\n%s", err, out)
	}
	if out, err := admin.try(dir, "app2it", "admin", "delete", "leaver@example.com"); err == nil || !strings.Contains(out, "reason") {
		t.Fatalf("delete without --reason: %v\n%s", err, out)
	}
	out = admin.run(dir, "app2it", "admin", "delete", "leaver@example.com", "--reason", "left the company")
	if !strings.Contains(out, "need a new owner: shop") {
		t.Fatalf("delete:\n%s", out)
	}
	if out := admin.run(dir, "app2it", "admin", "users"); strings.Contains(out, "leaver@") {
		t.Fatalf("deleted user still listed:\n%s", out)
	}
	if out := admin.run(dir, "app2it", "admin", "users", "--all"); !strings.Contains(out, "deleted") {
		t.Fatalf("users --all:\n%s", out)
	}
	if out := admin.run(dir, "app2it", "admin", "user", "leaver@example.com"); !strings.Contains(out, "left the company") {
		t.Fatalf("user:\n%s", out)
	}
	if out := admin.run(dir, "app2it", "admin", "projects", "--needs-owner"); !strings.Contains(out, "shop") {
		t.Fatalf("projects --needs-owner:\n%s", out)
	}
	if out := admin.run(dir, "app2it", "admin", "apps", "--attention"); !strings.Contains(out, "shop") || !strings.Contains(out, "needs an owner") {
		t.Fatalf("apps --attention:\n%s", out)
	}
	if out := admin.run(dir, "app2it", "admin", "apps", "--json"); !strings.Contains(out, `"people_days": 30`) {
		t.Fatalf("apps --json:\n%s", out)
	}
	if out := admin.run(dir, "app2it", "admin", "transfer", "shop", "--to", "heir@example.com"); !strings.Contains(out, "shop now belongs to heir@example.com") {
		t.Fatalf("transfer:\n%s", out)
	}
	if out := admin.run(dir, "app2it", "admin", "projects", "--needs-owner"); strings.Contains(out, "shop") {
		t.Fatalf("transferred project still needs an owner:\n%s", out)
	}

	out = admin.run(dir, "app2it", "admin", "reset-tokens", "heir@example.com", "--issue", "--name", "after-incident")
	var issued string
	for _, line := range strings.Split(out, "\n") {
		if f := strings.TrimSpace(line); strings.HasPrefix(f, auth.TokenPrefix) {
			issued = f
		}
	}
	if !strings.Contains(out, "Revoked 1 token(s)") || issued == "" {
		t.Fatalf("reset-tokens:\n%s", out)
	}
	heir := newBuilder(t, bin, server.URL)
	heir.env = append(heir.env, "APP2IT_TOKEN="+issued)
	heir.run(dir, "app2it", "tokens", "list")

	out = admin.run(dir, "app2it", "admin", "audit")
	for _, want := range []string{"user.disable", "user.delete", "project.transfer", "user.tokens.reset", "reason=left the company"} {
		if !strings.Contains(out, want) {
			t.Errorf("audit lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, issued) {
		t.Fatal("audit output contains the issued token")
	}
	if out := admin.run(dir, "app2it", "admin", "audit", "--verify"); !strings.Contains(out, "Audit log intact: 4 events") {
		t.Fatalf("audit --verify:\n%s", out)
	}
	lines := strings.Split(strings.TrimSpace(admin.run(dir, "app2it", "admin", "audit", "--json", "--after", "2")), "\n")
	var e models.AuditEvent
	if len(lines) != 2 || json.Unmarshal([]byte(lines[0]), &e) != nil || e.Seq != 3 {
		t.Fatalf("audit --json --after 2:\n%s", strings.Join(lines, "\n"))
	}
	newest := strings.TrimSpace(admin.run(dir, "app2it", "admin", "audit", "--json", "--limit", "1"))
	if json.Unmarshal([]byte(newest), &e) != nil || e.Seq != 4 {
		t.Fatalf("audit --limit 1 should show the newest event:\n%s", newest)
	}
	if out, err := leaverDev.try(dir, "app2it", "admin", "audit"); err == nil {
		t.Fatalf("deleted non-admin read the audit log:\n%s", out)
	}
}
