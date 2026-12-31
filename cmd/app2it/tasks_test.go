package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/client"
	"github.com/app2it/app2it/pkg/models"
)

func TestFollowTaskPrintsTheAnswerOnceAndSaysHowItEnded(t *testing.T) {
	started := time.Now()
	ended := started.Add(12 * time.Second)
	for name, c := range map[string]struct {
		err  string
		want string
	}{"ok": {"", ""}, "failed": {"the app answered 500", "backfill failed after 12s: the app answered 500"}} {
		t.Run(name, func(t *testing.T) {
			steps := []*models.TaskRun{
				{Output: "one\n"},
				nil, // app2it restarts
				{Output: "one\ntwo\n"},
				{Output: "four\n", OutputDropped: 14}, // "three\n" was missed
				{Output: "four\ndone", OutputDropped: 14, FinishedAt: &ended, Error: c.err},
			}
			i := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				step := steps[min(i, len(steps)-1)]
				i++
				if step == nil {
					http.Error(w, "upgrading", http.StatusBadGateway)
					return
				}
				step.ID, step.Task, step.StartedAt = "trun_1", "backfill", started
				json.NewEncoder(w).Encode(step)
			}))
			defer srv.Close()
			var out strings.Builder
			err := followTask(context.Background(), &out, &client.Client{BaseURL: srv.URL}, "shop", &models.TaskRun{ID: "trun_1", Task: "backfill"}, time.Millisecond)
			if out.String() != "one\ntwo\nfour\ndone\n" {
				t.Errorf("printed %q", out.String())
			}
			if got := errText(err); got != c.want {
				t.Errorf("err = %q", got)
			}
		})
	}
}

func TestFollowTaskStopsOnARefusalAndOnCtrlC(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error":"no such run"}`, http.StatusNotFound)
	}))
	defer srv.Close()
	c, run := &client.Client{BaseURL: srv.URL}, &models.TaskRun{ID: "trun_1", Task: "backfill"}
	if err := followTask(context.Background(), io.Discard, c, "shop", run, time.Millisecond); err == nil || !strings.Contains(err.Error(), "no such run") {
		t.Fatalf("err = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := followTask(ctx, io.Discard, c, "shop", run, time.Hour); err != nil {
		t.Fatalf("after Ctrl-C: %v", err)
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
