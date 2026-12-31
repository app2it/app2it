package teardown

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

type recorder struct {
	calls []string
	fail  string // a call prefix that fails once
}

func (r *recorder) do(call string) error {
	r.calls = append(r.calls, call)
	if r.fail != "" && strings.HasPrefix(call, r.fail) {
		r.fail = ""
		return errors.New("throttled")
	}
	return nil
}
func (r *recorder) Remove(_ context.Context, label string) error     { return r.do("route " + label) }
func (r *recorder) DeleteProject(_ context.Context, id string) error { return r.do("delete " + id) }
func (r *recorder) Delete(_ context.Context, function string) error  { return r.do("logs " + function) }
func (r *recorder) DeleteRepo(_ context.Context, slug string) error  { return r.do("repo " + slug) }

type bundles struct{ r *recorder }

func (b bundles) DeleteProject(_ context.Context, id string) error { return b.r.do("bundles " + id) }

// A page has only an address and files, and no logs to wait for.
func TestSweepRemovesDeletedPages(t *testing.T) {
	ctx := context.Background()
	st, rec := store.NewMemStore(), &recorder{}
	if err := st.CreateProject(ctx, &models.Project{ID: "prj_1", Slug: "report", Kind: models.KindPage}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SoftDeleteProject(ctx, "prj_1", "usr_1", "done", nil); err != nil {
		t.Fatal(err)
	}
	c := &Cleaner{Store: st, Routes: rec, Functions: rec, LogGroups: rec, Bundles: bundles{rec}, Repos: rec, Pages: rec, MinAge: time.Nanosecond}
	if err := c.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(rec.calls, ", "), "route report, route report--next, delete prj_1"; got != want {
		t.Fatalf("calls = %s, want %s", got, want)
	}
	if pending, _ := st.ListDeletedProjects(ctx); len(pending) != 0 {
		t.Fatalf("still pending: %+v", pending)
	}
}

func TestSweepTearsDownDeletedProjects(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemStore()
	for _, p := range []*models.Project{{ID: "prj_1", Slug: "shop"}, {ID: "prj_2", Slug: "keep"}} {
		if err := st.CreateProject(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.TouchPreview(ctx, "prj_1", "shop", "feature", time.Now()); err != nil {
		t.Fatal(err)
	}
	building := &models.Deployment{ID: "dep_1", ProjectID: "prj_1", Status: models.StatusBuilding, CreatedAt: time.Now()}
	if err := st.CreateDeployment(ctx, building); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SoftDeleteProject(ctx, "prj_1", "usr_1", "done", nil); err != nil {
		t.Fatal(err)
	}

	rec := &recorder{fail: "bundles"}
	// Too recent: a push authorized just before deletion may still arrive.
	recent := &Cleaner{Store: st, Routes: rec, Functions: rec}
	if err := recent.Sweep(ctx); err != nil || len(rec.calls) != 0 {
		t.Fatalf("swept a just-deleted project: %v %v", rec.calls, err)
	}
	c := &Cleaner{Store: st, Routes: rec, Functions: rec, LogGroups: rec, Bundles: bundles{rec}, Repos: rec, MinAge: time.Nanosecond, LogSettle: time.Nanosecond}

	// A build in progress finishes first.
	if err := c.Sweep(ctx); err != nil || len(rec.calls) != 0 {
		t.Fatalf("swept a busy project: %v %v", rec.calls, err)
	}
	if err := st.UpdateDeploymentStatus(ctx, "dep_1", models.StatusFailed, "cancelled"); err != nil {
		t.Fatal(err)
	}

	// A failing step stops this sweep and keeps the tombstone pending.
	if err := c.Sweep(ctx); err == nil || !strings.Contains(err.Error(), "bundles") {
		t.Fatalf("first sweep error = %v", err)
	}
	if pending, _ := st.ListDeletedProjects(ctx); len(pending) != 1 {
		t.Fatal("a failed cleanup must stay pending")
	}

	rec.calls = nil
	if err := c.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	want := []string{"route shop", "route shop--next", "route shop--feature", "delete prj_1", "logs app2it-prj-1", "bundles prj_1", "repo shop"}
	if strings.Join(rec.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls = %v\nwant    %v", rec.calls, want)
	}

	// Lambda may recreate the log groups with late lines: the project stays
	// pending until they have been deleted once more.
	rec.calls = nil
	c.LogSettle = time.Hour
	if err := c.Sweep(ctx); err != nil || len(rec.calls) != 0 {
		t.Fatalf("swept again before the logs settled: %v %v", rec.calls, err)
	}
	if pending, _ := st.ListDeletedProjects(ctx); len(pending) != 1 {
		t.Fatal("finished before the logs settled")
	}
	c.LogSettle = time.Nanosecond
	rec.fail = "logs"
	if err := c.Sweep(ctx); err == nil {
		t.Fatal("a failed log cleanup must be reported")
	}
	if pending, _ := st.ListDeletedProjects(ctx); len(pending) != 1 {
		t.Fatal("a failed log cleanup must stay pending")
	}
	rec.calls = nil
	if err := c.Sweep(ctx); err != nil || strings.Join(rec.calls, "|") != "logs app2it-prj-1" {
		t.Fatalf("final sweep: %v %v", rec.calls, err)
	}
	if pending, _ := st.ListDeletedProjects(ctx); len(pending) != 0 {
		t.Fatal("cleaned project still pending")
	}
	if previews, _ := st.ListPreviews(ctx, "prj_1"); len(previews) != 0 {
		t.Fatal("preview records survived")
	}
	// Nothing else was touched, and a further sweep does nothing.
	rec.calls = nil
	if err := c.Sweep(ctx); err != nil || len(rec.calls) != 0 {
		t.Fatalf("idle sweep: %v %v", rec.calls, err)
	}
	if p, _ := st.GetProjectBySlug(ctx, "keep"); p == nil {
		t.Fatal("another project was removed")
	}
	// Without AWS dependencies only the rows go.
	if err := st.CreateProject(ctx, &models.Project{ID: "prj_3", Slug: "local"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SoftDeleteProject(ctx, "prj_3", "usr_1", "", nil); err != nil {
		t.Fatal(err)
	}
	if err := (&Cleaner{Store: st, MinAge: time.Nanosecond}).Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if pending, _ := st.ListDeletedProjects(ctx); len(pending) != 0 {
		t.Fatal("local project not cleaned")
	}
}

// reusedName is a store where a live project already has the deleted one's
// slug, which versions up to 0.2.0 allowed.
type reusedName struct{ store.Store }

func (reusedName) GetProjectBySlug(context.Context, string) (*models.Project, error) {
	return &models.Project{ID: "prj_new", Slug: "shop"}, nil
}

func TestSweepSparesAProjectThatReusedTheName(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemStore()
	if err := st.CreateProject(ctx, &models.Project{ID: "prj_1", Slug: "shop"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SoftDeleteProject(ctx, "prj_1", "usr_1", "", nil); err != nil {
		t.Fatal(err)
	}
	rec := &recorder{}
	c := &Cleaner{Store: reusedName{st}, Routes: rec, Functions: rec, Bundles: bundles{rec}, Repos: rec, MinAge: time.Nanosecond}
	if err := c.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(rec.calls, ", "); got != "delete prj_1, bundles prj_1" {
		t.Fatalf("calls = %s", got)
	}
	events, err := st.ListAuditEvents(ctx, 0, 10)
	if err != nil || len(events) != 1 || events[0].Action != models.AuditProjectRemoved || events[0].Detail["slug"] != "shop" {
		t.Fatalf("audit = %+v, %v", events, err)
	}
}
