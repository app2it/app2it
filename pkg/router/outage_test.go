package router

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/deployer"
	"github.com/app2it/app2it/pkg/models"
)

func TestOutagesCoverTheRightHostsAndComeOffCleanly(t *testing.T) {
	ctx := context.Background()
	r, keys, st, p, preview := protectedFixture(t)
	publish := func(label string, private bool) {
		t.Helper()
		if _, err := r.Publish(ctx, label, "arn:fn", "fn", "production", testOrigin, deployer.RouteAccess{ProjectID: "prj_1", Private: private}); err != nil {
			t.Fatal(err)
		}
	}
	publish("shop", false)
	publish("shop--next", true)
	publish(preview, true)
	apply := func(maintenance, disabled *models.Outage) {
		t.Helper()
		if err := st.SetMaintenance(ctx, "prj_1", maintenance, nil); err != nil {
			t.Fatal(err)
		}
		if err := st.SetDisabled(ctx, "prj_1", disabled, false, nil); err != nil {
			t.Fatal(err)
		}
		if err := r.ApplyProtection(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	check := func(when string, want map[string]string) {
		t.Helper()
		for label, value := range want {
			if keys.values[label] != value {
				t.Errorf("%s: %s = %q, want %q", when, label, keys.values[label], value)
			}
		}
	}
	back := time.Unix(1800000000, 0)
	paused := &models.Outage{Reason: "Moving: a+b é", BackAt: &back}
	usual := map[string]string{"shop": testOrigin, "shop--next": "p:" + testOrigin, preview: "p:" + testOrigin}
	const prefix = "m:1800000000:Moving%3A%20a%2Bb%20%C3%A9:"

	apply(paused, nil)
	check("maintenance", map[string]string{"shop": prefix + testOrigin, "shop--next": "p:" + testOrigin, preview: "p:" + testOrigin})
	// A deploy, and a change of sign-in, keep it out of service.
	publish("shop", false)
	if err := st.SetAppProtection(ctx, "prj_1", true, nil); err != nil {
		t.Fatal(err)
	}
	apply(paused, nil)
	check("maintenance and sign-in", map[string]string{"shop": prefix + "a:prj_1:" + testOrigin})
	if err := st.SetAppProtection(ctx, "prj_1", false, nil); err != nil {
		t.Fatal(err)
	}
	apply(paused, &models.Outage{Reason: "secret reason"})
	check("disabled", map[string]string{"shop": "d:::" + testOrigin, "shop--next": "d:::p:" + testOrigin, preview: "d:::p:" + testOrigin})
	apply(paused, nil)
	check("enabled again", map[string]string{"shop": prefix + testOrigin, preview: "p:" + testOrigin})
	apply(nil, nil)
	check("in service", usual)
}

func TestOutageSavedWithoutItsRoutesIsReconciled(t *testing.T) {
	ctx := context.Background()
	r, keys, st, _, _ := protectedFixture(t)
	if _, err := r.Publish(ctx, "shop", "arn:fn", "fn", "production", testOrigin, deployer.RouteAccess{ProjectID: "prj_1"}); err != nil {
		t.Fatal(err)
	}
	before, err := routeState(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetDisabled(ctx, "prj_1", &models.Outage{Reason: "x"}, false, nil); err != nil {
		t.Fatal(err)
	}
	after, err := routeState(ctx, st)
	if err != nil || after["prj_1"] == before["prj_1"] || stateSlug(after["prj_1"]) != "shop" {
		t.Fatalf("state %q then %q, %v", before, after, err)
	}
	if err := r.syncChanged(ctx, st, "prj_1", true); err != nil {
		t.Fatal(err)
	}
	if got := keys.values["shop"]; got != "d:::"+testOrigin {
		t.Fatalf("shop = %q", got)
	}
}

func TestPrunedAndOwnedRoutesReadThroughAnOutage(t *testing.T) {
	for value, owner := range map[string]string{"d:::a:prj_1:" + testOrigin: "prj_1", "m:12:x%3Ay:s:prj_2": "prj_2", "d:::" + testOrigin: ""} {
		if id, ok := routeOwner(value); id != owner && ok {
			t.Errorf("owner of %q = %q", value, id)
		}
	}
	ctx := context.Background()
	r, keys, st, _, _ := protectedFixture(t)
	keys.values["old"] = "d:::" + testOrigin // a slug no project has
	if err := r.pruneLabel(ctx, st, "old"); err != nil {
		t.Fatal(err)
	}
	if _, left := keys.values["old"]; left {
		t.Fatal("an old route stayed because its project was disabled")
	}
}

func TestTheLongestReasonFitsARoute(t *testing.T) {
	reason, err := models.CleanOutageReason(strings.Repeat("é ", 60) + "end")
	if err != nil {
		t.Fatal(err)
	}
	back := time.Now()
	value := outagePrefix(&models.Project{Maintenance: &models.Outage{Reason: reason, BackAt: &back}}, false) + "a:" + strings.Repeat("p", 64) + ":" + strings.Repeat("d", 100)
	if len(value)+63 > 1024 {
		t.Fatalf("a route of %d bytes", len(value)+63)
	}
	if _, err := models.CleanOutageReason(strings.Repeat("é", 150)); err == nil {
		t.Fatal("a reason too long for a route was accepted")
	}
	for _, bad := range []string{"", "  ", "a\x00b", strings.Repeat("a", 201)} {
		if _, err := models.CleanOutageReason(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}
