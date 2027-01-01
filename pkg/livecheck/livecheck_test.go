package livecheck

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/checks"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

var ctx = context.Background()

// source serves an app for each commit: the commit's name is its lockfile's content.
type source struct {
	fail map[string]bool
	dir  string
	bare bool // no lockfile
}

func (s *source) Archive(_ context.Context, slug, sha string) (io.ReadCloser, error) {
	if s.fail[slug] {
		return nil, errors.New("git server is down")
	}
	files := map[string]string{"package.json": `{"dependencies":{"old":"1"}}`, "package-lock.json": sha}
	if s.bare {
		delete(files, "package-lock.json")
	}
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for name, content := range files {
		_ = tw.WriteHeader(&tar.Header{Name: s.dir + name, Mode: 0o644, Size: int64(len(content)), Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte(content))
	}
	_ = tw.Close()
	return io.NopCloser(&b), nil
}

// scanner knows one advisory for each package name in bad.
type scanner struct {
	bad     map[string]string // package -> severity
	scans   []string
	onScan  func()
	files   []string
	scanErr error
}

func (s *scanner) ScanPackages(_ context.Context, p checks.Packages) (*checks.PackageReport, error) {
	s.scans, s.files = append(s.scans, string(p.Content)), append(s.files, p.File)
	if s.onScan != nil {
		s.onScan()
	}
	if s.scanErr != nil {
		return nil, s.scanErr
	}
	r := &checks.PackageReport{DatabaseTime: time.Now()}
	for name, severity := range s.bad {
		if strings.Contains(string(p.Content), name) {
			r.Findings = append(r.Findings, models.CheckFinding{File: p.File, Package: name, Version: "1.0.0", Rule: "GHSA-" + name, Severity: severity, Fixed: "2.0.0"})
		}
	}
	return r, nil
}

type fixture struct {
	*Watcher
	t       *testing.T
	st      *store.MemStore
	src     *source
	scan    *scanner
	now     time.Time
	changed time.Time
	n       int
}

func setup(t *testing.T) *fixture {
	// Stores keep microseconds; Linux clocks have nanoseconds.
	f := &fixture{t: t, st: store.NewMemStore(), src: &source{fail: map[string]bool{}}, scan: &scanner{bad: map[string]string{}}, now: time.Now().Truncate(time.Microsecond)}
	f.changed = f.now.Add(-time.Hour)
	f.Watcher = &Watcher{Store: f.st, Checker: &checks.Checker{Packages: f.scan, Policy: checks.Policy{Dependencies: checks.Block}},
		Source: f.src, WorkDir: t.TempDir(), Changed: func() (time.Time, error) { return f.changed, nil }, Now: func() time.Time { return f.now }}
	return f
}

func (f *fixture) project(id string) {
	f.t.Helper()
	if err := f.st.CreateProject(ctx, &models.Project{ID: id, Slug: id, Name: id}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) deploy(project, sha string) string {
	f.t.Helper()
	f.n++
	id := "dep_" + string(rune('a'+f.n))
	done := f.now.Add(time.Duration(f.n) * time.Second)
	if err := f.st.CreateDeployment(ctx, &models.Deployment{ID: id, ProjectID: project, CommitSHA: sha, Status: models.StatusReady,
		DeployedURL: "https://x.example", CreatedAt: done, CompletedAt: &done}); err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *fixture) sweep() {
	f.t.Helper()
	if err := f.Sweep(ctx); err != nil {
		f.t.Fatal(err)
	}
	if left, _ := os.ReadDir(f.WorkDir); len(left) != 0 {
		f.t.Fatalf("temporary files left: %v", left)
	}
}

// nextDay moves the clock on a day and brings new data.
func (f *fixture) nextDay() {
	f.now, f.changed = f.now.Add(24*time.Hour), f.now.Add(24*time.Hour-time.Minute)
}

func (f *fixture) check(project string) *models.LiveCheck {
	f.t.Helper()
	list, _ := f.st.ListLiveChecks(ctx)
	for _, c := range list {
		if c.ProjectID == project {
			return c
		}
	}
	f.t.Fatalf("no check of %s", project)
	return nil
}

func (f *fixture) events(project, want string) {
	f.t.Helper()
	events, _ := f.st.ListTargetAuditEvents(ctx, "project", project, 100)
	var got []string
	for i := len(events) - 1; i >= 0; i-- {
		got = append(got, events[i].Action+" "+events[i].Detail["package"])
	}
	if s := strings.Join(got, ", "); s != want {
		f.t.Fatalf("events = %q, want %q", s, want)
	}
}

func TestProblemFoundAfterTheDeployThenFixed(t *testing.T) {
	f := setup(t)
	f.project("shop")
	f.deploy("shop", "old left-pad")
	f.sweep()
	if c := f.check("shop"); c.Result != models.CheckPassed || c.CheckedAt == nil {
		t.Fatalf("clean app = %+v", c)
	}
	f.events("shop", "")

	f.nextDay()
	found := f.now
	f.scan.bad = map[string]string{"old": "critical", "left-pad": "high"} // high isn't serious
	f.sweep()
	f.nextDay()
	f.sweep()
	c := f.check("shop")
	if c.Result != models.CheckFailed || len(c.Findings) != 1 || c.Findings[0].Package != "old" {
		t.Fatalf("check = %+v", c)
	}
	if !c.Findings[0].FoundAt.Equal(found) || !c.CheckedAt.After(found) {
		t.Fatalf("found at %v, checked at %v; want found at %v", c.Findings[0].FoundAt, c.CheckedAt, found)
	}
	f.events("shop", "app.vulnerable old 1.0.0")

	f.deploy("shop", "new left-pad") // the fix is checked at once, not the next day
	f.sweep()
	if c := f.check("shop"); c.Result != models.CheckPassed || len(c.Findings) != 0 {
		t.Fatalf("fixed app = %+v", c)
	}
	f.events("shop", "app.vulnerable old 1.0.0, app.vulnerable.cleared old 1.0.0")

	f.deploy("shop", "old left-pad") // a rollback brings it back
	f.sweep()
	f.events("shop", "app.vulnerable old 1.0.0, app.vulnerable.cleared old 1.0.0, app.vulnerable old 1.0.0")
}

func TestChecksEachReleaseOncePerDownload(t *testing.T) {
	f := setup(t)
	f.project("a")
	f.project("b")
	f.deploy("a", "one")
	f.deploy("b", "two")
	f.sweep()
	f.sweep()
	f.now, f.changed = f.now.Add(15*time.Minute), f.now.Add(10*time.Minute) // a partly failed download, tried again
	f.sweep()
	if got := strings.Join(f.scan.scans, ","); got != "one,two" {
		t.Fatalf("scans = %s", got)
	}
	f.nextDay()
	f.sweep()
	if got := strings.Join(f.scan.scans, ","); got != "one,two,one,two" {
		t.Fatalf("scans = %s", got)
	}
}

func TestRestartContinues(t *testing.T) {
	f := setup(t)
	f.project("a")
	f.project("b")
	f.deploy("a", "one")
	f.deploy("b", "two")
	stopping, stop := context.WithCancel(ctx)
	f.scan.onScan = func() {
		if len(f.scan.scans) == 2 {
			stop()
		}
	}
	if err := f.Sweep(stopping); !errors.Is(err, context.Canceled) {
		t.Fatalf("stopped sweep = %v", err)
	}
	f.sweep()
	if got := strings.Join(f.scan.scans, ","); got != "one,two,two" {
		t.Fatalf("scans = %s", got)
	}
}

func TestFailedCheckKeepsTheLastResult(t *testing.T) {
	f := setup(t)
	f.project("shop")
	f.project("zoo")
	f.deploy("zoo", "fine")
	live := f.deploy("shop", "old")
	f.scan.bad["old"] = "malicious"
	f.sweep()
	before := f.check("shop")
	f.src.fail["shop"] = true
	f.nextDay()
	f.sweep()
	f.sweep() // not again until the next day
	c := f.check("shop")
	if c.Problem == "" || !c.CheckedAt.Equal(*before.CheckedAt) || len(c.Findings) != 1 || !c.TriedAt.Equal(f.now) {
		t.Fatalf("after a failure = %+v", c)
	}
	if z := f.check("zoo"); !z.CheckedAt.Equal(f.now) {
		t.Fatalf("a failure stopped the others: %+v", z)
	}
	if v := models.ViewLiveCheck(c, live, f.now); v.Status != models.CheckFailed || v.OverdueSince != nil {
		t.Fatalf("a day later = %+v", v)
	}
	f.nextDay()
	f.nextDay()
	f.nextDay()
	f.sweep()
	if v := models.ViewLiveCheck(f.check("shop"), live, f.now); v.OverdueSince == nil || !v.OverdueSince.Equal(*before.CheckedAt) {
		t.Fatalf("four days later = %+v", v)
	}
	f.src.fail["shop"] = false
	f.nextDay()
	f.sweep()
	if c := f.check("shop"); c.Problem != "" || !c.CheckedAt.Equal(f.now) {
		t.Fatalf("recovered = %+v", c)
	}
	f.events("shop", "app.vulnerable old 1.0.0")
}

func TestMissingLockfileClearsNothing(t *testing.T) {
	f := setup(t)
	f.scan.bad["old"] = "critical"
	f.project("shop")
	f.deploy("shop", "old")
	f.sweep()
	f.src.bare = true
	live := f.deploy("shop", "gone")
	f.sweep()
	v := models.ViewLiveCheck(f.check("shop"), live, f.now)
	if v.Status != models.CheckNotRun || !strings.Contains(v.Message, "npm install") || len(v.Findings) != 0 {
		t.Fatalf("view = %+v", v)
	}
	f.src.bare = false
	f.deploy("shop", "old again")
	f.sweep()
	f.events("shop", "app.vulnerable old 1.0.0")
}

func TestAppInASubfolder(t *testing.T) {
	f := setup(t)
	f.src.dir = "apps/web/"
	if err := f.st.CreateProject(ctx, &models.Project{ID: "shop", Slug: "shop", Name: "shop", RootDir: "apps/web"}); err != nil {
		t.Fatal(err)
	}
	f.deploy("shop", "old")
	f.sweep()
	if len(f.scan.files) != 1 || f.scan.files[0] != "apps/web/package-lock.json" {
		t.Fatalf("read %v", f.scan.files)
	}
}

func TestProjectDeletedWhileBeingChecked(t *testing.T) {
	f := setup(t)
	f.scan.bad["old"] = "critical"
	f.project("shop")
	f.deploy("shop", "old")
	f.scan.onScan = func() {
		if _, err := f.st.SoftDeleteProject(ctx, "shop", "", "", true, nil); err != nil {
			t.Error(err)
		}
	}
	f.sweep()
	if list, _ := f.st.ListLiveChecks(ctx); len(list) != 0 {
		t.Fatalf("saved %+v", list)
	}
	f.events("shop", "")
}

func TestNoDataYet(t *testing.T) {
	f := setup(t)
	f.project("shop")
	f.deploy("shop", "old")
	f.Changed = func() (time.Time, error) { return time.Time{}, errors.New("none") }
	f.sweep()
	if len(f.scan.scans) != 0 {
		t.Fatal("scanned without data")
	}
}

// A result about an earlier release must not be shown for the live one.
func TestViewIsAboutTheLiveRelease(t *testing.T) {
	now := time.Now()
	c := &models.LiveCheck{CreatedAt: now, TriedDeploymentID: "one", CheckedAt: &now, DeploymentID: "one", Result: models.CheckPassed}
	for _, tt := range []struct {
		check  *models.LiveCheck
		live   string
		status string
	}{{c, "one", models.CheckPassed}, {c, "two", models.LiveCheckWaiting}, {nil, "one", models.LiveCheckWaiting}, {c, "", models.LiveCheckNotLive}} {
		if v := models.ViewLiveCheck(tt.check, tt.live, now); v.Status != tt.status {
			t.Errorf("live %q: %+v, want %s", tt.live, v, tt.status)
		}
	}
}
