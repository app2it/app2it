package main

import (
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/models"
)

func TestJobRunResults(t *testing.T) {
	now := time.Now()
	run := func(status int, msg string) *models.JobRun {
		return &models.JobRun{StartedAt: now, FinishedAt: &now, HTTPStatus: status, Error: msg}
	}
	for _, c := range []struct {
		run  *models.JobRun
		want string
	}{
		{&models.JobRun{StartedAt: now}, "running since " + ago(now)},
		{run(204, ""), "ok (HTTP 204) " + ago(now)},
		{run(0, "no answer within 45s"), "failed: no answer within 45s"}, // once, not twice
		{run(0, "skipped: the app is disabled"), "skipped: the app is disabled"},
		{run(504, "<html>\n  <h1>504</h1>\n</html>\n"), "failed (HTTP 504) " + ago(now) + ": <html> <h1>504</h1> </html>"},
		{run(500, ""), "failed (HTTP 500) " + ago(now)},
	} {
		if got := runDetail(c.run); got != c.want {
			t.Errorf("runDetail = %q, want %q", got, c.want)
		}
	}
	if got := runDetail(run(500, strings.Repeat("é", 300))); !strings.HasSuffix(got, strings.Repeat("é", 200)+"…") {
		t.Errorf("long answer = %q", got)
	}
}
