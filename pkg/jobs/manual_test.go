package jobs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

// manualTasks is a project whose live release, served by handler, declares
// the task backfill.
func manualTasks(t *testing.T, progress bool, handler http.HandlerFunc) *Tasks {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	st := store.NewMemStore()
	ctx := context.Background()
	if err := st.CreateProject(ctx, &models.Project{ID: "prj_1", Slug: "shop"}); err != nil {
		t.Fatal(err)
	}
	done := time.Now()
	declared := []models.Task{{Name: "backfill", Trigger: "manual", Path: "/tasks/backfill", TimeoutSeconds: 5, Progress: progress}}
	for _, d := range []*models.Deployment{
		{ID: "dep_1", ProjectID: "prj_1", Status: models.StatusReady, DeployedURL: srv.URL, CompletedAt: &done, DeclaredTasks: declared},
		{ID: "dep_pv", ProjectID: "prj_1", Status: models.StatusReady, Target: models.TargetPreview, Branch: "fix", CompletedAt: &done, DeclaredTasks: declared},
	} {
		if err := st.CreateDeployment(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	return &Tasks{Store: st, Keys: &Keys{Store: st}}
}

func start(t *testing.T, tasks *Tasks) *models.TaskRun {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	run, err := tasks.Start(ctx, "prj_1", "backfill", "", "usr_1")
	cancel() // the request that started it is over; the run goes on
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func stored(t *testing.T, tasks *Tasks, id string) *models.TaskRun {
	t.Helper()
	run, err := tasks.Store.GetTaskRun(context.Background(), "prj_1", id)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func TestManualRunsAreRecordedWithTheirResult(t *testing.T) {
	for name, c := range map[string]struct {
		progress bool
		status   int
		body     string
		want     string // in the error; "" succeeds
	}{
		"plain":                 {false, 200, "fixed 3\n", ""},
		"plain failure":         {false, 500, "no such table", "the app answered 500"},
		"progress":              {true, 200, "fixed 1\nfixed 2\ndone\n", ""},
		"progress, no newline":  {true, 200, "fixed 1\ndone", ""},
		"progress broke off":    {true, 200, "fixed 1\n", "last line isn't \"done\""},
		"progress, empty":       {true, 200, "", "last line isn't \"done\""},
		"progress, done inside": {true, 200, "done\nfixed 2\n", "last line isn't \"done\""},
		"progress failure":      {true, 500, "done\n", "the app answered 500"},
	} {
		t.Run(name, func(t *testing.T) {
			tasks := manualTasks(t, c.progress, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(c.status)
				io.WriteString(w, c.body)
			})
			started := start(t, tasks)
			tasks.Wait()
			run := stored(t, tasks, started.ID)
			if run.FinishedAt == nil || run.HTTPStatus != c.status || (run.Error == "") != (c.want == "") || !strings.Contains(run.Error, c.want) {
				t.Fatalf("run = %+v", run)
			}
			if strings.TrimSpace(run.Output) != strings.TrimSpace(c.body) || run.StartedBy != "usr_1" || run.DeploymentID != "dep_1" {
				t.Fatalf("run = %+v", run)
			}
			events, _ := tasks.Store.ListAuditEvents(context.Background(), 0, 10)
			if len(events) != 1 || events[0].Action != models.AuditTaskFinish || strings.Contains(fmt.Sprint(events[0].Detail), "fixed") {
				t.Fatalf("audit = %+v", events)
			}
			// The task is free again.
			start(t, tasks)
			tasks.Wait()
		})
	}
}

func TestProgressShowsWhileTheTaskRunsAndCancelEndsIt(t *testing.T) {
	gone := make(chan struct{})
	tasks := manualTasks(t, true, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "fixed 100\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(gone)
	})
	run := start(t, tasks)
	deadline := time.Now().Add(3 * time.Second)
	for seen := stored(t, tasks, run.ID); seen.Output != "fixed 100\n"; tasks.Current(seen) {
		if time.Now().After(deadline) {
			t.Fatal("the first line never showed")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := tasks.Start(context.Background(), "prj_1", "backfill", "", "usr_1"); !errors.Is(err, ErrTaskBusy) {
		t.Fatalf("second start: %v", err)
	}
	// A deploy that wants the same task fails before calling it.
	err := tasks.RunDeploy(context.Background(), &models.Deployment{ID: "dep_2", ProjectID: "prj_1"}, []models.Task{deployTask("backfill")}, "next", "http://127.0.0.1:1", io.Discard)
	if err == nil || !strings.Contains(err.Error(), "still running") {
		t.Fatalf("deploy during the run: %v", err)
	}
	if err := tasks.Cancel("prj_other", run.ID); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("another project cancelled it: %v", err)
	}
	if err := tasks.Cancel("prj_1", run.ID); err != nil {
		t.Fatal(err)
	}
	tasks.Wait()
	select {
	case <-gone:
	case <-time.After(3 * time.Second):
		t.Fatal("the app didn't notice")
	}
	if got := stored(t, tasks, run.ID); !strings.HasPrefix(got.Error, "cancelled") || got.Output != "fixed 100\n" {
		t.Fatalf("run = %+v", got)
	}
	if err := tasks.Cancel("prj_1", run.ID); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("cancel again: %v", err)
	}
}

func TestManualRunsOnPreviewsNeedTheirOwnDatabase(t *testing.T) {
	var asked []string
	tasks := manualTasks(t, false, func(http.ResponseWriter, *http.Request) {})
	live := liveAddress(t, tasks)
	tasks.Direct = func(_ context.Context, _, endpoint string, _ *http.Request) error {
		asked = append(asked, endpoint)
		return nil
	}
	ctx := context.Background()
	try := func(branch string) error {
		_, err := tasks.Start(ctx, "prj_1", "backfill", branch, "usr_1")
		tasks.Wait()
		return err
	}
	if err := try("fix"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("no preview: %v", err)
	}
	p, err := tasks.Store.TouchPreview(ctx, "prj_1", "shop", "fix", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := try("fix"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("preview without a release: %v", err)
	}
	for _, c := range []struct {
		database string
		want     error
	}{{models.PreviewDatabaseProduction, ErrSharedDatabase}, {"", ErrSharedDatabase}, {models.PreviewDatabaseOwn, nil}} {
		if err := tasks.Store.SetPreviewDeployment(ctx, "prj_1", "fix", "dep_pv", "", live, c.database); err != nil {
			t.Fatal(err)
		}
		if err := try("fix"); !errors.Is(err, c.want) {
			t.Fatalf("database %q: %v", c.database, err)
		}
	}
	if len(asked) != 1 || asked[0] != p.Endpoint {
		t.Fatalf("called endpoints %q, want only %q", asked, p.Endpoint)
	}
	if _, err := tasks.Start(ctx, "prj_1", "nope", "", "usr_1"); !errors.Is(err, ErrNoTask) {
		t.Fatalf("unknown task: %v", err)
	}
	if _, err := tasks.Start(ctx, "prj_none", "backfill", "", "usr_1"); !errors.Is(err, ErrNothingLive) {
		t.Fatalf("nothing live: %v", err)
	}
}

func TestDeployTasksWithProgressLogLinesAndNeedDone(t *testing.T) {
	for body, ok := range map[string]bool{"one\ntwo\ndone\n": true, "one\n": false} {
		tasks, dep, url := taskRunner(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, body) })
		task := deployTask("migrate")
		task.Progress = true
		var log bytes.Buffer
		err := tasks.RunDeploy(context.Background(), dep, []models.Task{task}, "next", url, &log)
		if (err == nil) != ok || strings.Count(log.String(), "  one\n") != 1 {
			t.Fatalf("%q: %v\n%s", body, err, log.String())
		}
	}
}

func TestOutputKeepsTheEndInWholeLines(t *testing.T) {
	out := &output{max: 100, tail: true}
	total := 0
	for i := range 50 {
		n, _ := fmt.Fprintf(out, "line é %d\n", i)
		total += n
	}
	text, dropped := out.kept()
	if !strings.HasPrefix(text, "line é ") || !strings.HasSuffix(text, "line é 49\n") || len(text) > 100 || int(dropped)+len(text) != total {
		t.Fatalf("kept %q, dropped %d of %d", text, dropped, total)
	}
	long := &output{max: 20, tail: true}
	fmt.Fprintf(long, "start\nfailed: %s the cause\n", strings.Repeat("x", 50))
	if text, dropped := long.kept(); !strings.HasSuffix(text, "xx the cause\n") || len(text) != 20 || dropped != 55 {
		t.Fatalf("a long last line: kept %q, dropped %d", text, dropped)
	}
	head := &output{max: 5}
	io.WriteString(head, "abcdé\x00\xffrest")
	head.Close()
	if text, _ := head.kept(); text != "abcd" || head.lastLine() != "abcdérest" {
		t.Fatalf("head = %q, last %q", text, head.lastLine())
	}
}

// liveAddress is the address of the live release.
func liveAddress(t *testing.T, tasks *Tasks) string {
	t.Helper()
	dep, err := tasks.Declared(context.Background(), "prj_1")
	if err != nil {
		t.Fatal(err)
	}
	return dep.DeployedURL
}
