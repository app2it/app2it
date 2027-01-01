package router

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

func pageFixture(t *testing.T, protected bool) (*Router, *fakeKeys, *store.MemStore, *models.Project) {
	t.Helper()
	ctx := context.Background()
	st := store.NewMemStore()
	r, keys, functions := fixture()
	r.Protections = st
	functions.fail = true // pages never touch Lambda
	p := &models.Project{ID: "prj_page", Slug: "report", Kind: models.KindPage}
	if err := st.CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	if protected {
		if err := st.SetAppProtection(ctx, p.ID, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	return r, keys, st, p
}

func published(t *testing.T, st *store.MemStore, id string) {
	t.Helper()
	if err := st.CreateDeployment(context.Background(), &models.Deployment{ID: id, ProjectID: "prj_page", Trigger: models.TriggerPublish, Status: models.StatusReady}); err != nil {
		t.Fatal(err)
	}
}

func TestPageRouteFollowsSignIn(t *testing.T) {
	ctx := context.Background()
	r, keys, st, p := pageFixture(t, true)
	published(t, st, "dep_1")
	if err := r.PublishPage(ctx, p); err != nil {
		t.Fatal(err)
	}
	if got := keys.values["report"]; got != "a:prj_page:s:prj_page" {
		t.Fatalf("private page route = %q", got)
	}
	keys.calls = 0
	if err := r.PublishPage(ctx, p); err != nil || keys.calls != 1 {
		t.Fatalf("updating a page made %d route store calls (%v), want 1", keys.calls, err)
	}
	for _, step := range []struct {
		on   bool
		want string
	}{{false, "s:prj_page"}, {true, "a:prj_page:s:prj_page"}} {
		if err := st.SetAppProtection(ctx, p.ID, step.on, nil); err != nil {
			t.Fatal(err)
		}
		if err := r.ApplyProtection(ctx, p); err != nil {
			t.Fatal(err)
		}
		if got := keys.values["report"]; got != step.want {
			t.Fatalf("sign-in %v: route = %q, want %q", step.on, got, step.want)
		}
	}
}

// The route store takes one change at a time, so many new pages at once must
// queue instead of using up their retries.
func TestManyNewPagesQueue(t *testing.T) {
	ctx := context.Background()
	r, keys, _ := fixture()
	var wg sync.WaitGroup
	for i := range 200 {
		wg.Go(func() {
			if err := r.PublishPage(ctx, &models.Project{ID: fmt.Sprintf("prj_%d", i), Slug: fmt.Sprintf("page-%d", i), Kind: models.KindPage}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if len(keys.values) != 200 {
		t.Fatalf("%d of 200 addresses were published", len(keys.values))
	}
}

func TestPageRoutesReconcile(t *testing.T) {
	ctx := context.Background()
	for _, protected := range []bool{true, false} {
		want := "s:prj_page"
		if protected {
			want = "a:prj_page:s:prj_page"
		}
		r, keys, st, p := pageFixture(t, protected)
		state := r.reconcile(ctx, st, nil, false)
		if len(keys.values) != 0 {
			t.Fatalf("a page that was never published got a route: %v", keys.values)
		}
		published(t, st, "dep_1")

		// The first publication's route write failed, so Run finishes it.
		r.setPending(p.ID, true)
		state = r.reconcile(ctx, st, state, false)
		if got := keys.values["report"]; got != want {
			t.Fatalf("protected %v: route after a retry = %q, want %q", protected, got, want)
		}

		// A restart restores a lost route and keeps a good one.
		delete(keys.values, "report")
		for range 2 {
			if err := r.Backfill(ctx, st); err != nil {
				t.Fatal(err)
			}
			if got := keys.values["report"]; got != want {
				t.Fatalf("protected %v: route after a restart = %q, want %q", protected, got, want)
			}
		}

		p.Slug = "summary"
		if err := st.UpdateProject(ctx, p); err != nil {
			t.Fatal(err)
		}
		state = r.reconcile(ctx, st, state, false)
		if keys.values["report"] != "" || keys.values["summary"] != want {
			t.Fatalf("protected %v: routes after a rename = %v", protected, keys.values)
		}

		if _, err := st.SoftDeleteProject(ctx, p.ID, "usr_1", "test", true, nil); err != nil {
			t.Fatal(err)
		}
		r.reconcile(ctx, st, state, false)
		if len(keys.values) != 0 {
			t.Fatalf("protected %v: routes after deletion = %v", protected, keys.values)
		}
	}
}
