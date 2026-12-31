package main

import (
	"testing"
	"time"
)

func TestParseBackAt(t *testing.T) {
	now := time.Date(2026, 12, 31, 17, 0, 0, 0, time.UTC)
	for in, want := range map[string]time.Time{
		"30m":                  now.Add(30 * time.Minute),
		"17:30":                now.Add(30 * time.Minute),
		"09:00":                time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC), // tomorrow
		"2027-01-05T09:00:00Z": time.Date(2027, 1, 5, 9, 0, 0, 0, time.UTC),
	} {
		if got, err := parseBackAt(in, now); err != nil || !got.Equal(want) {
			t.Errorf("%s = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "0m", "-5m", "soon", "25:00"} {
		if got, err := parseBackAt(bad, now); err == nil {
			t.Errorf("%q = %v", bad, got)
		}
	}
}
