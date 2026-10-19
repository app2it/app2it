package cron

import (
	"testing"
	"time"
)

func TestNext(t *testing.T) {
	at := time.Date(2026, 10, 18, 10, 7, 30, 0, time.UTC) // a Sunday
	for expr, want := range map[string]string{
		"* * * * *":     "2026-10-18T10:08:00Z",
		"*/15 * * * *":  "2026-10-18T10:15:00Z",
		"0 3 * * *":     "2026-10-19T03:00:00Z",
		"@daily":        "2026-10-19T00:00:00Z",
		"@hourly":       "2026-10-18T11:00:00Z",
		"30 9 * * 1-5":  "2026-10-19T09:30:00Z",
		"0 0 1 * *":     "2026-11-01T00:00:00Z",
		"0 12 * * 7":    "2026-10-18T12:00:00Z", // 7 is Sunday too
		"0 0 1,15 * *":  "2026-11-01T00:00:00Z",
		"0 0 15 * 1":    "2026-10-19T00:00:00Z", // day-of-month OR day-of-week
		"5/20 10 * * *": "2026-10-18T10:25:00Z",
		"0 0 29 2 *":    "2028-02-29T00:00:00Z",
		"0 0 1 1 *":     "2027-01-01T00:00:00Z",
	} {
		s, err := Parse(expr)
		if err != nil {
			t.Fatalf("%s: %v", expr, err)
		}
		if got := s.Next(at).Format(time.RFC3339); got != want {
			t.Errorf("%s: next = %s, want %s", expr, got, want)
		}
	}
	never, _ := Parse("0 0 31 2 *")
	if !never.Next(at).IsZero() {
		t.Error("February 31st must never match")
	}
	for _, bad := range []string{"", "* * * *", "60 * * * *", "* 24 * * *", "* * 0 * *", "* * * 13 *", "*/0 * * * *", "5-1 * * * *", "a * * * *", "@sometimes"} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("Parse(%q) accepted", bad)
		}
	}
}
