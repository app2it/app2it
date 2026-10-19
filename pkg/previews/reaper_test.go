package previews

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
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
