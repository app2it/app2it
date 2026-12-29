package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/models"
)

func TestProjectChecks(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	h := NewHandler(f.st, &fakeResolver{}, "http://git.test", WithLiveChecks())
	get := func(token string) models.LiveCheckView {
		t.Helper()
		rec := do(withToken(h, token), http.MethodGet, "/api/projects/demo/checks", "")
		var v models.LiveCheckView
		if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("checks = %d %s", rec.Code, rec.Body)
		}
		return v
	}
	if v := get(f.owner); v.Status != models.LiveCheckNotLive {
		t.Fatalf("nothing live = %+v", v)
	}
	liveProject(t, f)
	if v := get(f.owner); v.Status != models.LiveCheckWaiting {
		t.Fatalf("not checked yet = %+v", v)
	}
	now := time.Now()
	found := time.Date(2027, 1, 14, 0, 0, 0, 0, time.UTC)
	var findings []models.LiveFinding
	for _, name := range []string{"lodash", "a", "b", "c", "d"} {
		findings = append(findings, models.LiveFinding{FoundAt: found, CheckFinding: models.CheckFinding{Package: name, Version: "4.17.15", Rule: "GHSA-1", Severity: "critical", Fixed: "5"}})
	}
	if err := f.st.SaveLiveCheck(context.Background(), &models.LiveCheck{ProjectID: "prj_1", TriedDeploymentID: "dep_live", DeploymentID: "dep_live",
		CheckedAt: &now, Result: models.CheckFailed, Findings: findings}, nil); err != nil {
		t.Fatal(err)
	}
	if v := get(f.owner); v.Status != models.CheckFailed || len(v.Findings) != 5 || !v.Findings[0].FoundAt.Equal(found) {
		t.Fatalf("found = %+v", v)
	}
	// Someone without a role on the project can't tell that it exists.
	if rec := do(withToken(h, f.other), http.MethodGet, "/api/projects/demo/checks", ""); rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "lodash") {
		t.Fatalf("other = %d %s", rec.Code, rec.Body)
	}

	inventory := func(h http.Handler) models.AppInventoryItem {
		t.Helper()
		rec := do(withToken(h, f.adminToken), http.MethodGet, "/api/admin/apps", "")
		var inv models.AppInventory
		if err := json.Unmarshal(rec.Body.Bytes(), &inv); err != nil || len(inv.Apps) != 1 {
			t.Fatalf("inventory = %d %s", rec.Code, rec.Body)
		}
		return inv.Apps[0]
	}
	attention := strings.Join(inventory(h).Attention, "\n")
	for _, want := range []string{"lodash 4.17.15 has a critical vulnerability (GHSA-1), found January 14", "2 more packages with serious problems"} {
		if !strings.Contains(attention, want) {
			t.Errorf("attention lacks %q:\n%s", want, attention)
		}
	}
	// With the check off, old results aren't shown.
	off := NewHandler(f.st, &fakeResolver{}, "http://git.test")
	if a := inventory(off); a.Packages != nil || strings.Contains(strings.Join(a.Attention, ""), "lodash") {
		t.Fatalf("off = %+v", a)
	}
}

func TestLiveCheckAttention(t *testing.T) {
	failed := []models.CheckResult{{Check: models.CheckDependencies, Result: models.CheckFailed}}
	since := time.Date(2027, 1, 10, 0, 0, 0, 0, time.UTC)
	if raw, _ := json.Marshal(models.AppInventoryItem{Attention: inventoryAttention(models.AppInventoryItem{})}); !strings.Contains(string(raw), `"attention":[]`) {
		t.Errorf("nothing to look at = %s, want an empty list", raw)
	}
	for _, tt := range []struct {
		name string
		item models.AppInventoryItem
		want string
	}{
		{"the daily check replaces the deploy's result", models.AppInventoryItem{Checks: failed, ChecksDeployment: "d1",
			Packages: &models.LiveCheckView{Status: models.CheckPassed, DeploymentID: "d1"}}, ""},
		{"but not a newer deploy's", models.AppInventoryItem{Checks: failed, ChecksDeployment: "d2",
			Packages: &models.LiveCheckView{Status: models.CheckPassed, DeploymentID: "d1"}}, "failed check: dependencies"},
		{"nor before it has run", models.AppInventoryItem{Checks: failed, ChecksDeployment: "d1",
			Packages: &models.LiveCheckView{Status: models.LiveCheckWaiting, DeploymentID: "d1"}}, "failed check: dependencies"},
		{"no lockfile isn't urgent", models.AppInventoryItem{Packages: &models.LiveCheckView{Status: models.CheckNotRun, DeploymentID: "d1"}}, ""},
		{"no result for days is", models.AppInventoryItem{Packages: &models.LiveCheckView{Status: models.CheckPassed, DeploymentID: "d1", OverdueSince: &since}},
			"packages not checked since January 10"},
	} {
		if got := strings.Join(inventoryAttention(tt.item), ", "); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}
