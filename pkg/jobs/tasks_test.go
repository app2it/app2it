package jobs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/models"
)

func taskRunner(t *testing.T, handler http.HandlerFunc) (*Tasks, *models.Deployment, string) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	s, _ := live(t, srv.URL)
	return &Tasks{Store: s.Store, Keys: s.Keys}, &models.Deployment{ID: "dep_2", ProjectID: "prj_1"}, srv.URL
}

func deployTask(name string) models.Task {
	return models.Task{Name: name, Trigger: "deploy", Path: "/tasks/" + name, TimeoutSeconds: 1}
}

func TestDeployTasksRunInOrderAndAreRecorded(t *testing.T) {
	var called []string
	var secret string
	tasks, dep, url := taskRunner(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !Verify(secret, r.Header.Get(SignatureHeader), r.Header.Get(JobHeader), r.URL.RequestURI(), time.Now()) {
			t.Errorf("unsigned or wrong request %s %s", r.Method, r.URL)
		}
		called = append(called, r.URL.Path)
		io.WriteString(w, "applied 2\x00 migrations\n"+strings.Repeat("x", 3*maxTaskOutput))
	})
	secret, _ = tasks.Keys.ProjectSecret(context.Background(), "prj_1")
	var endpoints []string
	tasks.Direct = func(_ context.Context, project, endpoint string, _ *http.Request) error {
		endpoints = append(endpoints, project+" "+endpoint)
		return nil
	}
	var log bytes.Buffer
	if err := tasks.RunDeploy(context.Background(), dep, []models.Task{deployTask("migrate"), deployTask("seed")}, "next", url, &log); err != nil {
		t.Fatal(err)
	}
	if strings.Join(called, " ") != "/tasks/migrate /tasks/seed" || strings.Join(endpoints, ",") != "prj_1 next,prj_1 next" {
		t.Fatalf("called %v at %v", called, endpoints)
	}
	runs, err := tasks.Store.ListTaskRuns(context.Background(), "prj_1", []string{"dep_2"})
	if err != nil || len(runs) != 2 || runs[0].Task != "migrate" || runs[0].FinishedAt == nil || runs[0].Error != "" ||
		!strings.HasPrefix(runs[0].Output, "applied 2 migrations") || len(runs[0].Output) > maxTaskOutput {
		t.Fatalf("runs = %+v, %v", runs, err)
	}
	if !strings.Contains(log.String(), "# running task migrate (POST /tasks/migrate, up to 1s)") || !strings.Contains(log.String(), "  applied 2 migrations\n") {
		t.Fatalf("log = %s", log.String())
	}
	events, err := tasks.Store.ListAuditEvents(context.Background(), 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range events {
		if e.Action == models.AuditDeployTask && e.Detail["result"] == "succeeded" && e.Detail["deployment"] == "dep_2" {
			n++
		}
		for _, v := range e.Detail {
			if strings.Contains(v, "applied") {
				t.Fatal("the audit log has the app's answer")
			}
		}
	}
	if n != 2 {
		t.Fatalf("audit events = %+v", events)
	}
}

func TestAFailedTaskStopsTheRestAndSaysWhy(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	for _, c := range []struct {
		status int
		want   string
	}{
		{401, "refused the signature"}, {403, "refused the signature"}, {404, "no POST route"}, {405, "no POST route"},
		{500, "the app answered 500"}, {302, "the app answered 302"}, {0, "the task may still be running"},
	} {
		var calls atomic.Int32
		tasks, dep, url := taskRunner(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if c.status == 0 {
				select {
				case <-block:
				case <-r.Context().Done():
				}
				return
			}
			w.WriteHeader(c.status)
			io.WriteString(w, "why it failed")
		})
		var log bytes.Buffer
		err := tasks.RunDeploy(context.Background(), dep, []models.Task{deployTask("migrate"), deployTask("seed")}, "next", url, &log)
		if err == nil || !strings.Contains(err.Error(), "task migrate failed: ") || !strings.Contains(err.Error(), c.want) || calls.Load() != 1 {
			t.Fatalf("%d: err = %v after %d calls", c.status, err, calls.Load())
		}
		if c.status != 0 && !strings.Contains(log.String(), "why it failed") {
			t.Fatalf("%d: log lacks the answer: %s", c.status, log.String())
		}
		runs, _ := tasks.Store.ListTaskRuns(context.Background(), "prj_1", []string{"dep_2"})
		if len(runs) != 1 || runs[0].FinishedAt == nil || runs[0].Error == "" || runs[0].HTTPStatus != c.status {
			t.Fatalf("%d: runs = %+v", c.status, runs)
		}
	}
}

func TestATaskCutShortByAShutdownIsRecorded(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	tasks, dep, url := taskRunner(t, func(_ http.ResponseWriter, r *http.Request) {
		cancel()
		<-r.Context().Done()
	})
	err := tasks.RunDeploy(ctx, dep, []models.Task{deployTask("migrate")}, "next", url, io.Discard)
	runs, _ := tasks.Store.ListTaskRuns(context.Background(), "prj_1", []string{"dep_2"})
	if err == nil || len(runs) != 1 || runs[0].FinishedAt == nil || !strings.Contains(runs[0].Error, "app2it is restarting") {
		t.Fatalf("err = %v, runs = %+v", err, runs)
	}
	// A crash leaves the run open; the next start closes it.
	if err := tasks.Store.CreateTaskRun(context.Background(), &models.TaskRun{ID: "trun_x", ProjectID: "prj_1", DeploymentID: "dep_3", Task: "migrate", Trigger: "deploy", StartedAt: time.Now().Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	tasks.Interrupted(context.Background())
	if runs, _ = tasks.Store.ListTaskRuns(context.Background(), "prj_1", []string{"dep_3"}); runs[0].FinishedAt == nil || !strings.Contains(runs[0].Error, "interrupted") {
		t.Fatalf("after a crash = %+v", runs[0])
	}
}

func TestATaskThatCannotReachTheApp(t *testing.T) {
	tasks, dep, url := taskRunner(t, func(http.ResponseWriter, *http.Request) { t.Error("called") })
	tasks.Direct = func(context.Context, string, string, *http.Request) error { return errors.New("no endpoint") }
	if err := tasks.RunDeploy(context.Background(), dep, []models.Task{deployTask("migrate")}, "next", url, io.Discard); err == nil || !strings.Contains(err.Error(), "no endpoint") {
		t.Fatalf("err = %v", err)
	}
}
