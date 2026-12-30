package logger

import (
	"testing"
	"time"
)

func TestLocalTimes(t *testing.T) {
	loc := time.FixedZone("test", -8*3600)
	in := "2026-12-30T05:34:07Z # fetching source\n\n2026-12-30T05:34:09Z app says 2026-12-30T05:34:09Z x\nno time\n2026-99-30T05:34:07Z odd\n"
	want := "21:34:07 # fetching source\n\n21:34:09 app says 2026-12-30T05:34:09Z x\nno time\n2026-99-30T05:34:07Z odd\n"
	if got := LocalTimes(in, loc); got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}
