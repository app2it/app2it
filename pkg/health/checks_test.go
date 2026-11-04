package health

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/logger"
	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
	"github.com/aws/smithy-go"
)

type fakeDB struct {
	stats  store.PoolStats
	err    error
	queue  store.BuildQueue
	qErr   error
	latest *models.Deployment
	lErr   error
}

func (f fakeDB) Ping(context.Context) (store.PoolStats, error)               { return f.stats, f.err }
func (f fakeDB) BuildQueueSummary(context.Context) (store.BuildQueue, error) { return f.queue, f.qErr }
func (f fakeDB) LatestRelease(context.Context) (*models.Deployment, error)   { return f.latest, f.lErr }

type fakeActivity struct {
	last time.Time
	busy int
}

func (f fakeActivity) Activity() (time.Time, int) { return f.last, f.busy }

type readyFunc func(context.Context) error

func (r readyFunc) Ready(ctx context.Context) error { return r(ctx) }

type fakeProbe struct {
	arn string
	err error
}

func (f *fakeProbe) Probe(_ context.Context, arn string) error { f.arn = arn; return f.err }

var now0 = time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)

func fixed() time.Time { return now0 }

func TestAPICheckReportsUptime(t *testing.T) {
	c := API{Started: now0.Add(-90 * time.Minute), Now: fixed}
	d, err := c.Run(context.Background())
	if err != nil || d["uptime"] != "1h30m" {
		t.Fatalf("api = %v, %v", d, err)
	}
	if d, _ := (API{Started: now0.Add(-10 * time.Second), Now: fixed}).Run(context.Background()); d["uptime"] != "under a minute" {
		t.Fatalf("fresh uptime = %q", d["uptime"])
	}
}

func TestDatabaseCheck(t *testing.T) {
	d, err := Database{DB: fakeDB{stats: store.PoolStats{InUse: 2, Max: 10}}}.Run(context.Background())
	if err != nil || d["connections"] != "2 / 10" || d["latency"] == "" {
		t.Fatalf("db = %v, %v", d, err)
	}
	d, _ = Database{DB: fakeDB{}}.Run(context.Background())
	if _, ok := d["connections"]; ok {
		t.Fatal("memory store should not report connections")
	}
	if _, err := (Database{DB: fakeDB{err: errors.New("refused")}}).Run(context.Background()); err == nil {
		t.Fatal("want error")
	}
}

func TestGitCheck(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			w.WriteHeader(404)
		}
	}))
	defer ok.Close()
	if d, err := (Git{BaseURL: ok.URL + "/", Client: ok.Client()}).Run(context.Background()); err != nil || d["latency"] == "" {
		t.Fatalf("git = %v, %v", d, err)
	}
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer bad.Close()
	if _, err := (Git{BaseURL: bad.URL, Client: bad.Client()}).Run(context.Background()); err == nil || err.Error() != "git server answered 503" {
		t.Fatalf("err = %v", err)
	}
}

func TestBuildsCheck(t *testing.T) {
	ready := readyFunc(func(context.Context) error { return nil })
	base := Builds{DB: fakeDB{queue: store.BuildQueue{Queued: 3, Building: 1, OldestQueued: now0.Add(-2 * time.Minute)}},
		Activity: fakeActivity{last: now0.Add(-5 * time.Second)}, Executor: ready, ExecutorName: "container", IdleLimit: 70 * time.Second, Now: fixed}
	d, err := base.Run(context.Background())
	if err != nil || d["queued"] != "3" || d["running"] != "1" || d["oldest_wait"] != "2m" || d["executor"] != "container" {
		t.Fatalf("builds = %v, %v", d, err)
	}

	idle := base
	idle.Activity = fakeActivity{last: now0.Add(-2 * time.Minute)}
	if _, err := idle.Run(context.Background()); err == nil || err.Error() != "build workers have not polled for 2m" {
		t.Fatalf("idle err = %v", err)
	}
	busy := idle
	busy.Activity = fakeActivity{last: now0.Add(-2 * time.Minute), busy: 1}
	if _, err := busy.Run(context.Background()); err != nil {
		t.Fatalf("a worker that is building is alive: %v", err)
	}
	never := base
	never.Activity = fakeActivity{}
	if _, err := never.Run(context.Background()); err == nil || err.Error() != "build workers have not started" {
		t.Fatalf("never err = %v", err)
	}
	down := base
	down.Executor = readyFunc(func(context.Context) error { return errors.New("docker info: exit 1") })
	if _, err := down.Run(context.Background()); err == nil || err.Error() != "executor not ready: docker info: exit 1" {
		t.Fatalf("executor err = %v", err)
	}
}

func TestLogsCheck(t *testing.T) {
	p := &fakeProbe{}
	arn := "arn:aws:lambda:us-east-1:123456789012:web-function/appit-x/revision/rev-1"
	c := Logs{DB: fakeDB{latest: &models.Deployment{FunctionARN: arn}}, History: p, LastBatch: func() time.Time { return now0.Add(-time.Minute) }, Now: fixed}
	d, err := c.Run(context.Background())
	if err != nil || p.arn != arn || d["last_batch"] != "1m ago" || d["latency"] == "" {
		t.Fatalf("logs = %v, %v (probed %q)", d, err, p.arn)
	}
	none := Logs{DB: fakeDB{lErr: store.ErrNotFound}, History: p, Now: fixed}
	if d, err := none.Run(context.Background()); err != nil || d["note"] != "no apps deployed yet" {
		t.Fatalf("none = %v, %v", d, err)
	}
	failing := Logs{DB: fakeDB{latest: &models.Deployment{FunctionARN: arn}}, History: &fakeProbe{err: errors.New("AccessDenied")}, Now: fixed}
	if _, err := failing.Run(context.Background()); err == nil {
		t.Fatal("want error")
	}
	throttled := Logs{DB: fakeDB{latest: &models.Deployment{FunctionARN: arn}}, History: &fakeProbe{err: fmt.Errorf("%w: x", logger.ErrThrottled)}, Now: fixed}
	if d, err := throttled.Run(context.Background()); err != nil || d["note"] != "CloudWatch is throttling reads; the backend answered" || d["latency"] != "" {
		t.Fatalf("throttled = %v, %v", d, err)
	}
	never := c
	never.LastBatch = func() time.Time { return time.Time{} }
	if d, _ := never.Run(context.Background()); d["last_batch"] != "none since start" {
		t.Fatalf("last_batch = %q", d["last_batch"])
	}
}

func sdkErr(code string) error {
	api := &smithy.GenericAPIError{Code: code, Message: strings.Repeat("x", 300)}
	return fmt.Errorf("operation error X: Op, https response error StatusCode: 400, RequestID: abc, %w", api)
}

func TestAWSErrorsShowTheirCode(t *testing.T) {
	arn := "arn:aws:lambda:us-east-1:123456789012:web-function/appit-x/revision/rev-1"
	logs := Logs{DB: fakeDB{latest: &models.Deployment{FunctionARN: arn}}, History: &fakeProbe{err: sdkErr("AccessDeniedException")}, Now: fixed}
	if _, err := logs.Run(context.Background()); err == nil || err.Error() != "log history read failed: AccessDeniedException" {
		t.Fatalf("logs err = %v", err)
	}
	b := Builds{DB: fakeDB{}, Activity: fakeActivity{last: now0}, Executor: readyFunc(func(context.Context) error { return sdkErr("UnauthorizedOperation") }), IdleLimit: time.Minute, Now: fixed}
	if _, err := b.Run(context.Background()); err == nil || err.Error() != "executor not ready: UnauthorizedOperation" {
		t.Fatalf("builds err = %v", err)
	}
}

func TestGitDoesNotFollowRedirects(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			http.Redirect(w, r, "/page", http.StatusFound)
		}
	}))
	defer srv.Close()
	if _, err := (Git{BaseURL: srv.URL}).Run(context.Background()); err == nil || err.Error() != "git server answered 302" {
		t.Fatalf("err = %v", err)
	}
}

func TestBuildsQueueUnavailableAndNoActivity(t *testing.T) {
	c := Builds{DB: fakeDB{qErr: errors.New("db down")}, Activity: fakeActivity{last: now0}, IdleLimit: time.Minute, Now: fixed}
	d, err := c.Run(context.Background())
	if err != nil || d["note"] != "queue figures unavailable" {
		t.Fatalf("builds = %v, %v", d, err)
	}
	c.Activity = nil
	if _, err := c.Run(context.Background()); err == nil || err.Error() != "build workers not configured" {
		t.Fatalf("err = %v", err)
	}
}

func TestHuman(t *testing.T) {
	for d, want := range map[time.Duration]string{
		45 * time.Second: "45s", 2 * time.Minute: "2m", 125 * time.Second: "2m5s", 90 * time.Minute: "1h30m",
		2 * time.Hour: "2h", 27 * time.Hour: "1d3h", 48 * time.Hour: "2d", 3601 * time.Second: "1h",
	} {
		if got := human(d); got != want {
			t.Errorf("human(%s) = %q, want %q", d, got, want)
		}
	}
}

func TestBuildsWorkersStarting(t *testing.T) {
	c := Builds{DB: fakeDB{}, Activity: fakeActivity{}, IdleLimit: time.Minute, Started: now0.Add(-10 * time.Second), Now: fixed}
	d, err := c.Run(context.Background())
	if err != nil || d["note"] != "build workers starting" {
		t.Fatalf("starting = %v, %v", d, err)
	}
	c.Executor = readyFunc(func(context.Context) error { return sdkErr("UnauthorizedOperation") })
	if _, err := c.Run(context.Background()); err == nil || err.Error() != "executor not ready: UnauthorizedOperation" {
		t.Fatalf("executor err = %v", err)
	}
	c.Executor = nil
	c.Started = now0.Add(-2 * time.Minute)
	if _, err := c.Run(context.Background()); err == nil || err.Error() != "build workers have not started" {
		t.Fatalf("late err = %v", err)
	}
}

func TestBuildsKeepsBothNotes(t *testing.T) {
	c := Builds{DB: fakeDB{qErr: errors.New("db down")}, Activity: fakeActivity{}, IdleLimit: time.Minute, Started: now0.Add(-10 * time.Second), Now: fixed}
	d, err := c.Run(context.Background())
	if err != nil || d["note"] != "queue figures unavailable; build workers starting" {
		t.Fatalf("notes = %v, %v", d, err)
	}
}
