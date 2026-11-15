package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/models"
)

func TestAdminAppInventory(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	ctx := context.Background()
	liveProject(t, f)
	// A second project with no deployments and an owner who was deleted.
	gone, err := f.st.GetUserByEmail(ctx, "other@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.CreateProject(ctx, &models.Project{ID: "prj_2", OwnerID: gone.ID, Slug: "aaa-orphan", DefaultBranch: "main"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := f.st.SoftDeleteUser(ctx, gone.ID, "left", &models.AuditEvent{ID: "aud_del", Action: "user.delete"}); err != nil {
		t.Fatal(err)
	}
	// A newer deployment of demo that checks stopped.
	if err := f.st.CreateDeployment(ctx, &models.Deployment{ID: "dep_chk", ProjectID: "prj_1", CommitSHA: testSHA,
		Status: models.StatusBuilding, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.FinishBuild(ctx, "dep_chk", models.BuildResult{Status: models.StatusChecksFailed, Checks: []models.CheckResult{
		{Check: models.CheckSecrets, Result: models.CheckBlocked, Message: "possible secret", Findings: []models.CheckFinding{{File: "a.js", Line: 2, Rule: "r"}}},
		{Check: models.CheckOwner, Result: models.CheckPassed},
	}}); err != nil {
		t.Fatal(err)
	}
	owner, _ := f.st.GetUserByEmail(ctx, "owner@example.com")
	if err := f.st.RecordAppVisit(ctx, "prj_1", owner.ID, now); err != nil {
		t.Fatal(err)
	}

	rec := do(withToken(f.h, f.adminToken), http.MethodGet, "/api/admin/apps", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("admin = %d %s", rec.Code, rec.Body)
	}
	var inv models.AppInventory
	if err := json.Unmarshal(rec.Body.Bytes(), &inv); err != nil {
		t.Fatal(err)
	}
	if inv.PeopleDays != 30 || len(inv.Apps) != 2 {
		t.Fatalf("inventory = %+v", inv)
	}
	byslug := map[string]models.AppInventoryItem{}
	for _, a := range inv.Apps {
		byslug[a.Slug] = a
	}
	demo := byslug["demo"]
	if demo.OwnerEmail != "owner@example.com" || demo.LiveURL != "https://demo.example" || demo.LiveSince == nil {
		t.Fatalf("demo owner/live = %+v", demo)
	}
	if demo.Latest == nil || demo.Latest.ID != "dep_chk" || demo.ChecksDeployment != "dep_chk" || len(demo.Checks) != 2 {
		t.Fatalf("demo deploys/checks = %+v", demo)
	}
	if demo.People == nil || *demo.People != 1 {
		t.Fatalf("demo people = %v", demo.People)
	}
	want := []string{"live without sign-in", "failed check: secrets", "latest deployment CHECKS_FAILED"}
	if len(demo.Attention) != len(want) {
		t.Fatalf("demo attention = %q, want %q", demo.Attention, want)
	}
	for i := range want {
		if demo.Attention[i] != want[i] {
			t.Fatalf("demo attention = %q, want %q", demo.Attention, want)
		}
	}
	orphan := byslug["aaa-orphan"]
	if !orphan.NeedsOwner || orphan.Latest != nil || orphan.LiveURL != "" || orphan.People == nil || *orphan.People != 0 {
		t.Fatalf("orphan = %+v", orphan)
	}
	if len(orphan.Attention) != 1 || orphan.Attention[0] != "needs an owner" {
		t.Fatalf("orphan attention = %q", orphan.Attention)
	}
	// Both need attention, so they sort by slug.
	if inv.Apps[0].Slug != "aaa-orphan" {
		t.Fatalf("order = %s, %s", inv.Apps[0].Slug, inv.Apps[1].Slug)
	}

	// Protection and the public exemption both clear "live without sign-in".
	if err := f.st.SetAppProtection(ctx, "prj_1", true, nil); err != nil {
		t.Fatal(err)
	}
	rec = do(withToken(f.h, f.adminToken), http.MethodGet, "/api/admin/apps", "")
	_ = json.Unmarshal(rec.Body.Bytes(), &inv)
	for _, a := range inv.Apps {
		if a.Slug == "demo" && (!a.Protected || len(a.Attention) != 2) {
			t.Fatalf("protected demo = %+v", a)
		}
	}

	if rec := do(withToken(f.h, f.owner), http.MethodGet, "/api/admin/apps", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin = %d, want 403", rec.Code)
	}
}
