package previews

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/dbprov"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

type recorder struct {
	calls []string
	fail  bool
}

func (r *recorder) RemoveEndpoint(_ context.Context, projectID, endpoint string) error {
	r.calls = append(r.calls, "endpoint "+projectID+" "+endpoint)
	if r.fail {
		return errors.New("throttled")
	}
	return nil
}
func (r *recorder) Remove(_ context.Context, label string) error {
	r.calls = append(r.calls, "route "+label)
	return nil
}

func TestSweepRemovesRequestedAndIdlePreviews(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemStore()
	if err := st.CreateProject(ctx, &models.Project{ID: "prj_1", Slug: "shop"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for branch, pushed := range map[string]time.Time{"fresh": now, "stale": now.Add(-8 * 24 * time.Hour), "deleted": now} {
		if _, err := st.TouchPreview(ctx, "prj_1", "shop", branch, pushed); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.RequestPreviewRemoval(ctx, "prj_1", "deleted"); err != nil {
		t.Fatal(err)
	}

	rec := &recorder{fail: true}
	r := &Reaper{Store: st, Endpoints: rec, Routes: rec}
	if err := r.Sweep(ctx); err == nil {
		t.Fatal("an endpoint failure must be reported")
	}
	if list, _ := st.ListPreviews(ctx, "prj_1"); len(list) != 3 {
		t.Fatalf("a failed removal must keep the record for a retry: %d left", len(list))
	}

	rec.fail, rec.calls = false, nil
	if err := r.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	want := []string{"route shop--deleted", "endpoint prj_1 " + models.PreviewEndpoint("deleted"), "route shop--stale", "endpoint prj_1 " + models.PreviewEndpoint("stale")}
	if len(rec.calls) != len(want) {
		t.Fatalf("calls = %v", rec.calls)
	}
	for i := range want {
		if rec.calls[i] != want[i] {
			t.Fatalf("calls = %v, want %v", rec.calls, want)
		}
	}
	if list, _ := st.ListPreviews(ctx, "prj_1"); len(list) != 1 || list[0].Branch != "fresh" {
		t.Fatalf("remaining previews = %+v", list)
	}
	// Without routing or a deployer, only the records go.
	if err := (&Reaper{Store: st, IdleAfter: time.Nanosecond}).Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if list, _ := st.ListPreviews(ctx, "prj_1"); len(list) != 0 {
		t.Fatalf("remaining previews = %+v", list)
	}
}

type fakeDatabases struct {
	dbprov.Manager
	rec *recorder
	on  func()
}

func (f fakeDatabases) DestroyPreview(_ context.Context, projectID, branch string) error {
	f.rec.calls = append(f.rec.calls, "database "+projectID+" "+branch)
	if f.on != nil {
		f.on()
	}
	return nil
}

func TestSweepDropsThePreviewsDatabase(t *testing.T) {
	ctx := context.Background()
	st, rec := store.NewMemStore(), &recorder{}
	if err := st.CreateProject(ctx, &models.Project{ID: "prj_1", Slug: "shop"}); err != nil {
		t.Fatal(err)
	}
	dbs := fakeDatabases{rec: rec}
	setUp := func() {
		t.Helper()
		if _, err := st.TouchPreview(ctx, "prj_1", "shop", "b", time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := st.SavePreviewDatabase(ctx, &models.DatabaseResource{ID: "db_1", ProjectID: "prj_1", Branch: "b"}); err != nil {
			t.Fatal(err)
		}
		if err := st.RequestPreviewRemoval(ctx, "prj_1", "b"); err != nil {
			t.Fatal(err)
		}
	}
	setUp()
	// A build of the branch finishes first.
	dep := &models.Deployment{ID: "dep_1", ProjectID: "prj_1", Branch: "b", Target: models.TargetPreview, Status: models.StatusDeploying, CreatedAt: time.Now()}
	if err := st.CreateDeployment(ctx, dep); err != nil {
		t.Fatal(err)
	}
	r := &Reaper{Store: st, Endpoints: rec, Routes: rec, Databases: dbs}
	if err := r.Sweep(ctx); err != nil || len(rec.calls) != 0 {
		t.Fatalf("removed a preview being deployed: %v, %v", rec.calls, err)
	}
	if err := st.UpdateDeploymentStatus(ctx, "dep_1", models.StatusFailed, ""); err != nil {
		t.Fatal(err)
	}
	if err := r.Sweep(ctx); err != nil || len(rec.calls) != 3 || rec.calls[2] != "database prj_1 b" {
		t.Fatalf("calls = %v, %v", rec.calls, err)
	}
	if list, _ := st.ListPreviewDatabases(ctx, "prj_1"); len(list) != 0 {
		t.Fatalf("still recorded: %+v", list)
	}

	// A push while the database is being dropped keeps the preview's record,
	// which its build needs.
	setUp()
	dbs.on = func() {
		if _, err := st.TouchPreview(ctx, "prj_1", "shop", "b", time.Now()); err != nil {
			t.Error(err)
		}
	}
	r.Databases = dbs
	if err := r.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetPreview(ctx, "prj_1", "b"); err != nil {
		t.Fatalf("the revived preview was deleted: %v", err)
	}
}

func TestLockWaitsForARemoval(t *testing.T) {
	unlock := Lock("prj_1", "b")
	Lock("prj_1", "other")() // other branches don't wait
	got := make(chan struct{})
	go func() { Lock("prj_1", "b")(); close(got) }()
	select {
	case <-got:
		t.Fatal("did not wait")
	case <-time.After(20 * time.Millisecond):
	}
	unlock()
	<-got
}
