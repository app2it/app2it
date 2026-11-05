package storetest

import (
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/store"
)

func testAppVisits(t *testing.T, s store.Store) {
	mustCreateProject(t, s, "proj_v", "visits")
	day := func(n int) time.Time { return time.Date(2026, 11, 1+n, 0, 0, 0, 0, time.UTC) }
	users := []string{"usr_a", "usr_b"}
	for _, u := range users {
		mustCreateUser(t, s, u, u+"@example.com")
	}
	for _, v := range []struct {
		user string
		day  int
	}{{"usr_a", 0}, {"usr_a", 0}, {"usr_b", 0}, {"usr_a", 1}, {"usr_a", 3}} {
		if err := s.RecordAppVisit(ctx, "proj_v", v.user, day(v.day)); err != nil {
			t.Fatalf("record %v: %v", v, err)
		}
	}
	// A time within the day is stored as that UTC day.
	if err := s.RecordAppVisit(ctx, "proj_v", "usr_b", day(1).Add(13*time.Hour)); err != nil {
		t.Fatal(err)
	}

	// A second project's visits must not leak into proj_v.
	mustCreateProject(t, s, "proj_w", "visits-other")
	for _, n := range []int{0, 1, 2} {
		if err := s.RecordAppVisit(ctx, "proj_w", "usr_a", day(n)); err != nil {
			t.Fatal(err)
		}
	}
	wantErr(t, s.RecordAppVisit(ctx, "proj_nope", "usr_a", day(0)), store.ErrNotFound, "unknown project")
	wantErr(t, s.RecordAppVisit(ctx, "proj_v", "usr_nope", day(0)), store.ErrNotFound, "unknown user")

	counts, distinct, err := s.AppVisitCounts(ctx, "proj_v", day(0), day(3))
	if err != nil {
		t.Fatal(err)
	}
	want := []store.DayCount{{Day: day(0), People: 2}, {Day: day(1), People: 2}}
	if len(counts) != len(want) || distinct != 2 {
		t.Fatalf("counts = %+v distinct %d, want %+v distinct 2", counts, distinct, want)
	}
	for i := range want {
		if !counts[i].Day.Equal(want[i].Day) || counts[i].People != want[i].People {
			t.Fatalf("counts[%d] = %+v, want %+v", i, counts[i], want[i])
		}
	}
	// The range end is exclusive: day 3 is outside [day0, day3).
	if _, d, err := s.AppVisitCounts(ctx, "proj_v", day(3), day(4)); err != nil || d != 1 {
		t.Fatalf("distinct on day 3 = %d, %v, want 1", d, err)
	}
	// A range ending mid-day covers that whole day.
	counts, distinct, err = s.AppVisitCounts(ctx, "proj_v", day(0), day(1).Add(13*time.Hour))
	if err != nil || len(counts) != 2 || distinct != 2 || counts[1].People != 2 {
		t.Fatalf("mid-day end = %+v distinct %d, %v, want days 0 and 1 with 2 people each", counts, distinct, err)
	}
	// A start mid-day also covers its whole day.
	if counts, _, err = s.AppVisitCounts(ctx, "proj_v", day(1).Add(5*time.Hour), day(2)); err != nil || len(counts) != 1 || counts[0].People != 2 {
		t.Fatalf("mid-day start = %+v, %v", counts, err)
	}

	if err := s.PruneAppVisits(ctx, day(1)); err != nil {
		t.Fatal(err)
	}
	counts, _, err = s.AppVisitCounts(ctx, "proj_v", day(0), day(4))
	if err != nil || len(counts) != 2 || !counts[0].Day.Equal(day(1)) {
		t.Fatalf("after prune = %+v, %v, want days 1 and 3", counts, err)
	}
	if counts, _, err = s.AppVisitCounts(ctx, "proj_w", day(0), day(4)); err != nil || len(counts) != 2 {
		t.Fatalf("other project after prune = %+v, %v, want days 1 and 2", counts, err)
	}

	// Hard-deleting a project removes its visits and leaves other projects alone.
	if err := s.DeleteProject(ctx, "proj_v"); err != nil {
		t.Fatal(err)
	}
	if counts, d, err := s.AppVisitCounts(ctx, "proj_v", day(0), day(4)); err != nil || len(counts) != 0 || d != 0 {
		t.Fatalf("visits survived project delete: %+v %d, %v", counts, d, err)
	}
	if counts, _, err = s.AppVisitCounts(ctx, "proj_w", day(0), day(4)); err != nil || len(counts) != 2 {
		t.Fatalf("other project after delete = %+v, %v", counts, err)
	}
}

func testAppVisitDistinct(t *testing.T, s store.Store) {
	mustCreateProject(t, s, "proj_d1", "distinct-one")
	mustCreateProject(t, s, "proj_d2", "distinct-two")
	mustCreateProject(t, s, "proj_d3", "distinct-three")
	for _, u := range []string{"usr_x", "usr_y", "usr_z"} {
		mustCreateUser(t, s, u, u+"@example.com")
	}
	day := func(n int) time.Time { return time.Date(2026, 11, 1+n, 0, 0, 0, 0, time.UTC) }
	for _, v := range []struct {
		project, user string
		day           int
	}{
		{"proj_d1", "usr_x", 0}, {"proj_d2", "usr_x", 0}, // same person, two apps
		{"proj_d2", "usr_y", 1},
		{"proj_d3", "usr_z", 1}, // outside the scope below
		{"proj_d1", "usr_y", 5}, // outside the range below
	} {
		if err := s.RecordAppVisit(ctx, v.project, v.user, day(v.day)); err != nil {
			t.Fatalf("record %v: %v", v, err)
		}
	}
	n, err := s.AppVisitDistinct(ctx, []string{"proj_d1", "proj_d2"}, day(0), day(1).Add(13*time.Hour))
	if err != nil || n != 2 {
		t.Fatalf("distinct = %d, %v; want 2 (x once across two apps, y)", n, err)
	}
	if n, err := s.AppVisitDistinct(ctx, nil, day(0), day(6)); err != nil || n != 0 {
		t.Fatalf("empty scope = %d, %v", n, err)
	}
	if n, _ := s.AppVisitDistinct(ctx, []string{"proj_d1", "proj_d2", "proj_d3"}, day(0), day(6)); n != 3 {
		t.Fatalf("all = %d, want 3", n)
	}
}
