package router

import (
	"context"
	"fmt"
	"testing"

	"github.com/app2it/app2it/pkg/deployer"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

// syncedFixture is a router whose store has n deployed projects, every other
// one protected, with their routes already published. Listings are paged as
// AWS pages them.
func syncedFixture(t *testing.T, n int) (*Router, *fakeKeys, *fakeFunctions, *store.MemStore, map[string]string) {
	t.Helper()
	ctx := context.Background()
	st := store.NewMemStore()
	r, keys, functions := fixture()
	r.Protections = st
	keys.pageSize = 50
	functions.gone = map[string]bool{}
	for i := range n {
		id := fmt.Sprintf("prj_%d", i)
		if err := st.CreateProject(ctx, &models.Project{ID: id, Slug: fmt.Sprintf("app-%d", i)}); err != nil {
			t.Fatal(err)
		}
		if i%2 == 0 {
			if err := st.SetAppProtection(ctx, id, true, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	state := r.reconcile(ctx, st, nil, false)
	if len(keys.values) != n {
		t.Fatalf("%d routes for %d projects", len(keys.values), n)
	}
	keys.calls = 0
	return r, keys, functions, st, state
}

// AWS bills each route store call, so the cost of one change must not depend
// on how many projects there are.
func TestChangeCostsTheSameWithManyProjects(t *testing.T) {
	ctx := context.Background()
	for _, change := range []struct {
		name string
		max  int
		do   func(*testing.T, *store.MemStore, *fakeFunctions)
	}{
		{"new project, not deployed", 0, func(t *testing.T, st *store.MemStore, f *fakeFunctions) {
			f.gone[deployer.FunctionName("prj_new")] = true
			if err := st.CreateProject(ctx, &models.Project{ID: "prj_new", Slug: "new"}); err != nil {
				t.Fatal(err)
			}
		}},
		{"sign-in turned on", 5, func(t *testing.T, st *store.MemStore, _ *fakeFunctions) {
			if err := st.SetAppProtection(ctx, "prj_1", true, nil); err != nil {
				t.Fatal(err)
			}
		}},
		{"rename", 12, func(t *testing.T, st *store.MemStore, _ *fakeFunctions) {
			p, err := st.GetProjectByID(ctx, "prj_0")
			if err != nil {
				t.Fatal(err)
			}
			p.Slug = "renamed"
			if err := st.UpdateProject(ctx, p); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(change.name, func(t *testing.T) {
			var calls []int
			for _, n := range []int{4, 80} {
				r, keys, functions, st, state := syncedFixture(t, n)
				change.do(t, st, functions)
				state = r.reconcile(ctx, st, state, false)
				calls = append(calls, keys.calls)
				keys.calls = 0
				r.reconcile(ctx, st, state, false)
				if keys.calls != 0 {
					t.Fatalf("the next tick made %d more calls", keys.calls)
				}
			}
			if calls[0] != calls[1] || calls[1] > change.max {
				t.Fatalf("calls with 4 and 80 projects = %v, want equal and at most %d", calls, change.max)
			}
		})
	}
}

// A restart lists the store and writes only what differs.
func TestBackfillWritesOnlyWhatDiffers(t *testing.T) {
	ctx := context.Background()
	r, keys, _, st, _ := syncedFixture(t, 80)
	if err := r.Backfill(ctx, st); err != nil {
		t.Fatal(err)
	}
	if keys.calls != 2 { // 80 routes, 50 to a page
		t.Fatalf("a backfill with nothing to change made %d calls, want 2", keys.calls)
	}
	keys.values["app-1"] = "elsewhere.lambda-web.us-east-1.on.aws"
	delete(keys.values, "app-2")
	if err := r.Backfill(ctx, st); err != nil {
		t.Fatal(err)
	}
	if keys.values["app-1"] != testOrigin || keys.values["app-2"] != "a:prj_2:"+testOrigin {
		t.Fatalf("not repaired: %q, %q", keys.values["app-1"], keys.values["app-2"])
	}
}

// The control plane backfills before it serves; Run must not repeat that.
func TestRunContinuesFromTheStartupBackfill(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r, keys, _, st, _ := syncedFixture(t, 4)
	if err := r.Backfill(ctx, st); err != nil {
		t.Fatal(err)
	}
	keys.calls = 0
	cancel() // Run still does its first tick
	r.Run(ctx, st, 0)
	if keys.calls != 0 {
		t.Fatalf("the first tick after a backfill made %d calls", keys.calls)
	}
}

// A deleted project's address stops working on the next tick, before the
// slower cleanup, whether or not it needed sign-in.
func TestDeletedProjectLosesItsRoute(t *testing.T) {
	ctx := context.Background()
	r, keys, _, st, state := syncedFixture(t, 4)
	for _, id := range []string{"prj_0", "prj_1"} {
		if _, err := st.SoftDeleteProject(ctx, id, "usr_1", "test", true, nil); err != nil {
			t.Fatal(err)
		}
	}
	r.reconcile(ctx, st, state, false)
	if keys.values["app-0"] != "" || keys.values["app-1"] != "" {
		t.Fatalf("deleted projects still routed: %v", keys.values)
	}
	if keys.values["app-2"] == "" || keys.values["app-3"] == "" {
		t.Fatalf("other projects lost their routes: %v", keys.values)
	}
}

// One project that can't be updated is retried alone; the others finish.
func TestFailedProjectIsRetriedAlone(t *testing.T) {
	ctx := context.Background()
	r, keys, _, st, state := syncedFixture(t, 4)
	for _, id := range []string{"prj_1", "prj_3"} {
		if err := st.SetAppProtection(ctx, id, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	keys.putErrors = 1
	state = r.reconcile(ctx, st, state, false)
	r.reconcile(ctx, st, state, false)
	for _, id := range []string{"1", "3"} {
		if want := "a:prj_" + id + ":" + testOrigin; keys.values["app-"+id] != want {
			t.Fatalf("app-%s = %q, want %q", id, keys.values["app-"+id], want)
		}
	}
}
