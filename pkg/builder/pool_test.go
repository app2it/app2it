package builder

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/deployer"
	"github.com/app2it/app2it/pkg/jobs"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

// fakeSource serves the same files for every commit.
type fakeSource struct{ files map[string]string }

func (f *fakeSource) Archive(_ context.Context, _, _ string) (io.ReadCloser, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for name, body := range f.files {
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg})
		_, _ = io.WriteString(tw, body)
	}
	_ = tw.Close()
	return io.NopCloser(&buf), nil
}

// fakeExecutor records builds and simulates "npm run build" by writing a file.
type fakeExecutor struct {
	mu     sync.Mutex
	builds []BuildSpec
	block  bool // wait for cancellation instead of finishing
	fail   error
	// after runs at the end of a successful build, like a hostile build
	// leaving files behind in the workspace.
	after func(dir string) error
	// before runs as the build starts (e.g. to write into the workspace).
	before func(dir string) error
}

func (f *fakeExecutor) Run(ctx context.Context, spec BuildSpec, log io.Writer) error {
	f.mu.Lock()
	f.builds = append(f.builds, spec)
	f.mu.Unlock()
	for _, s := range spec.Steps {
		io.WriteString(log, "$ "+s.String()+"\n")
	}
	if f.before != nil {
		if err := f.before(spec.Dir); err != nil {
			return err
		}
	}
	if f.block {
		<-ctx.Done()
		return ctx.Err()
	}
	if f.fail != nil {
		return f.fail
	}
	if err := os.WriteFile(filepath.Join(spec.Dir, "dist.js"), []byte("built"), 0o644); err != nil {
		return err
	}
	if f.after != nil {
		return f.after(spec.Dir)
	}
	return nil
}

func (f *fakeExecutor) Builds() []BuildSpec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]BuildSpec(nil), f.builds...)
}

var nodeApp = map[string]string{
	"package.json":      `{"scripts":{"build":"x","start":"node server.js"}}`,
	"package-lock.json": "{}",
	"server.js":         "listen(process.env.PORT)",
}

type poolFixture struct {
	st        *store.MemStore
	exe       *fakeExecutor
	artifacts *LocalArtifacts
	pool      *Pool
}

func newPool(t *testing.T, files map[string]string) *poolFixture {
	t.Helper()
	st := store.NewMemStore()
	if err := st.CreateProject(context.Background(), &models.Project{ID: "prj_1", Slug: "demo"}); err != nil {
		t.Fatal(err)
	}
	f := &poolFixture{st: st, exe: &fakeExecutor{}, artifacts: &LocalArtifacts{Dir: t.TempDir()}}
	f.pool = &Pool{Store: st, Source: &fakeSource{files: files}, Executor: f.exe, Artifacts: f.artifacts,
		Concurrency: 2, Timeout: 5 * time.Second, PollInterval: time.Hour, WorkDir: t.TempDir()}
	return f
}

func (f *poolFixture) queue(t *testing.T, id string, trigger models.DeploymentTrigger, created time.Time) {
	t.Helper()
	d := &models.Deployment{ID: id, ProjectID: "prj_1", CommitSHA: strings.Repeat("a", 40), Branch: "main",
		Trigger: trigger, Status: models.StatusQueued, CreatedAt: created}
	if err := f.st.CreateDeployment(context.Background(), d); err != nil {
		t.Fatal(err)
	}
}

// start runs the pool until the test ends.
func (f *poolFixture) start(t *testing.T) context.CancelFunc {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		f.pool.Run(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return cancel
}

// waitFor polls until the deployment reaches a terminal status.
func (f *poolFixture) waitFor(t *testing.T, id string) *models.Deployment {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		d, err := f.st.GetDeploymentByID(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if d.Status != models.StatusQueued && d.Status != models.StatusBuilding && d.Status != models.StatusDeploying {
			return d
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("deployment %s did not finish", id)
	return nil
}

func TestPoolBuildsAndPackages(t *testing.T) {
	f := newPool(t, nodeApp)
	if err := f.st.SetEnvVar(context.Background(), &models.EnvVar{ID: "ev_1", ProjectID: "prj_1", Key: "API_URL", Value: "https://x"}); err != nil {
		t.Fatal(err)
	}
	f.start(t)
	f.queue(t, "dep_1", models.TriggerPush, time.Now())
	f.pool.Notify() // PollInterval is an hour, so only Notify can wake the workers

	d := f.waitFor(t, "dep_1")
	if d.Status != models.StatusBuilt || d.S3ArtifactKey != "prj_1/dep_1.zip" || d.CompletedAt == nil {
		t.Fatalf("deployment = %+v\nlog:\n%s", d, d.BuildLog)
	}
	for _, want := range []string{"detected nodejs app", "$ npm ci", "$ npm run build", "build succeeded"} {
		if !strings.Contains(d.BuildLog, want) {
			t.Errorf("build log missing %q:\n%s", want, d.BuildLog)
		}
	}
	if builds := f.exe.Builds(); len(builds) != 1 || len(builds[0].Env) != 1 || builds[0].Env[0] != "API_URL=https://x" {
		t.Errorf("project env vars not passed to the build: %+v", builds)
	}

	zr, err := zip.OpenReader(filepath.Join(f.artifacts.Dir, "prj_1", "dep_1.zip"))
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	names := map[string]*zip.File{}
	for _, zf := range zr.File {
		names[zf.Name] = zf
	}
	for _, want := range []string{"server.js", "package.json", "dist.js", ManifestPath} {
		if names[want] == nil {
			t.Errorf("bundle missing %s (has %v)", want, names)
		}
	}
	rc, _ := names[ManifestPath].Open()
	var plan Plan
	_ = json.NewDecoder(rc).Decode(&plan)
	rc.Close()
	if plan.Entry != "server.js" || plan.PackageManager != "npm" {
		t.Errorf("manifest = %+v", plan)
	}
	if entries, _ := os.ReadDir(f.pool.WorkDir); len(entries) != 0 {
		t.Errorf("build directory not cleaned up: %v", entries)
	}
}

func TestPoolFailures(t *testing.T) {
	t.Run("undetectable project", func(t *testing.T) {
		f := newPool(t, map[string]string{"main.go": "package main"})
		f.start(t)
		f.queue(t, "dep_1", models.TriggerPush, time.Now())
		f.pool.Notify()
		d := f.waitFor(t, "dep_1")
		if d.Status != models.StatusFailed || !strings.Contains(d.ErrorMessage, "no package.json") || d.S3ArtifactKey != "" {
			t.Fatalf("deployment = %+v", d)
		}
	})
	t.Run("build step fails", func(t *testing.T) {
		f := newPool(t, nodeApp)
		f.exe.fail = errors.New("build step failed (npm run build): exit status 1")
		f.start(t)
		f.queue(t, "dep_1", models.TriggerPush, time.Now())
		f.pool.Notify()
		d := f.waitFor(t, "dep_1")
		if d.Status != models.StatusFailed || !strings.Contains(d.BuildLog, "# build failed") {
			t.Fatalf("deployment = %+v\n%s", d, d.BuildLog)
		}
	})
	t.Run("timeout", func(t *testing.T) {
		f := newPool(t, nodeApp)
		f.exe.block = true
		f.pool.Timeout = 200 * time.Millisecond
		f.start(t)
		f.queue(t, "dep_1", models.TriggerPush, time.Now())
		f.pool.Notify()
		d := f.waitFor(t, "dep_1")
		if d.Status != models.StatusFailed || !strings.Contains(d.ErrorMessage, "timed out") {
			t.Fatalf("deployment = %+v", d)
		}
	})
	t.Run("shutdown", func(t *testing.T) {
		f := newPool(t, nodeApp)
		f.exe.block = true
		cancel := f.start(t)
		f.queue(t, "dep_1", models.TriggerPush, time.Now())
		f.pool.Notify()
		for len(f.exe.Builds()) == 0 {
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
		d := f.waitFor(t, "dep_1")
		if d.Status != models.StatusFailed || !strings.Contains(d.ErrorMessage, "shutting down") {
			t.Fatalf("deployment = %+v", d)
		}
	})
}

func TestPoolSkipsSupersededPushes(t *testing.T) {
	f := newPool(t, nodeApp)
	base := time.Now()
	f.queue(t, "dep_a", models.TriggerPush, base)
	f.queue(t, "dep_b", models.TriggerPush, base.Add(time.Second))
	f.start(t)
	f.pool.Notify()

	if d := f.waitFor(t, "dep_b"); d.Status != models.StatusBuilt {
		t.Fatalf("dep_b = %+v", d)
	}
	if d := f.waitFor(t, "dep_a"); d.Status != models.StatusSkipped {
		t.Fatalf("dep_a = %+v", d)
	}
	if n := len(f.exe.Builds()); n != 1 {
		t.Fatalf("expected only the newest push to build, got %d builds", n)
	}
}

func TestTailBuffer(t *testing.T) {
	b := &tailBuffer{max: 10}
	io.WriteString(b, "0123456789")
	if b.String() != "0123456789" {
		t.Fatalf("got %q", b.String())
	}
	io.WriteString(b, "abc")
	if got := b.String(); got != "[... earlier output truncated ...]\n3456789abc" {
		t.Fatalf("got %q", got)
	}
}

func TestLogLinesStartWithTheirTime(t *testing.T) {
	now := time.Date(2026, 12, 30, 5, 34, 7, 0, time.UTC)
	var live strings.Builder
	b := &tailBuffer{max: 1000, clock: func() time.Time { return now }, output: func(p []byte) { live.Write(p) }}
	for _, chunk := range []string{"# one\n\n$ npm", " install\ntwo\n"} {
		if n, err := io.WriteString(b, chunk); n != len(chunk) || err != nil {
			t.Fatalf("wrote %d of %d, %v", n, len(chunk), err)
		}
		now = now.Add(time.Second)
	}
	want := "2026-12-30T05:34:07Z # one\n\n2026-12-30T05:34:07Z $ npm install\n2026-12-30T05:34:08Z two\n"
	if b.String() != want || live.String() != want {
		t.Errorf("saved %q\nlive %q\nwant %q", b.String(), live.String(), want)
	}
}

func TestPoolFailsWhenEntryIsMissingAfterBuild(t *testing.T) {
	f := newPool(t, map[string]string{
		"package.json":      `{"scripts":{"build":"x","start":"node dist/server.js"}}`,
		"package-lock.json": "{}",
	})
	f.start(t)
	f.queue(t, "dep_1", models.TriggerPush, time.Now())
	f.pool.Notify()
	d := f.waitFor(t, "dep_1")
	if d.Status != models.StatusFailed || !strings.Contains(d.ErrorMessage, "dist/server.js") {
		t.Fatalf("deployment = %+v", d)
	}
}

// fakeReleaser records release requests and succeeds unless fail is set.
type fakeReleaser struct {
	mu   sync.Mutex
	reqs []deployer.Request
	fail error
}

func (f *fakeReleaser) Deploy(_ context.Context, req deployer.Request, log io.Writer) (*deployer.Result, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	f.mu.Unlock()
	io.WriteString(log, "# fake release\n")
	if f.fail != nil {
		return nil, f.fail
	}
	return &deployer.Result{RevisionARN: "arn:rev:1", RevisionID: "rev-" + req.DeploymentID, URL: "https://demo.on.aws"}, nil
}

func TestPoolReleasesSuccessfulBuilds(t *testing.T) {
	f := newPool(t, nodeApp)
	rel := &fakeReleaser{}
	f.pool.Releaser = rel
	if err := f.st.SetEnvVar(context.Background(), &models.EnvVar{ID: "ev_1", ProjectID: "prj_1", Key: "API_URL", Value: "https://x"}); err != nil {
		t.Fatal(err)
	}
	f.start(t)
	f.queue(t, "dep_1", models.TriggerPush, time.Now())
	f.pool.Notify()

	d := f.waitFor(t, "dep_1")
	if d.Status != models.StatusReady || d.DeployedURL != "https://demo.on.aws" || d.FunctionARN != "arn:rev:1" {
		t.Fatalf("deployment = %+v\n%s", d, d.BuildLog)
	}
	if !strings.Contains(d.BuildLog, "build succeeded") || !strings.Contains(d.BuildLog, "# fake release") || !strings.Contains(d.BuildLog, "deployed in") {
		t.Errorf("log should cover build and release:\n%s", d.BuildLog)
	}
	if len(rel.reqs) != 1 {
		t.Fatalf("releases = %d", len(rel.reqs))
	}
	r := rel.reqs[0]
	if r.Entry != "server.js" || r.ArtifactKey != "prj_1/dep_1.zip" || r.Env["API_URL"] != "https://x" || r.ProjectID != "prj_1" {
		t.Errorf("release request = %+v", r)
	}
}

func TestPoolRecordsFailedRelease(t *testing.T) {
	f := newPool(t, nodeApp)
	f.pool.Releaser = &fakeReleaser{fail: errors.New("revision rev-1 failed: access denied")}
	f.start(t)
	f.queue(t, "dep_1", models.TriggerPush, time.Now())
	f.pool.Notify()
	d := f.waitFor(t, "dep_1")
	if d.Status != models.StatusFailed || !strings.Contains(d.ErrorMessage, "access denied") || !strings.Contains(d.BuildLog, "# deploy failed") {
		t.Fatalf("deployment = %+v\n%s", d, d.BuildLog)
	}
	// The project is free again for the next deployment.
	f.queue(t, "dep_2", models.TriggerManual, time.Now())
	f.pool.Notify()
	if d := f.waitFor(t, "dep_2"); d.Status != models.StatusFailed {
		t.Fatalf("dep_2 = %+v", d)
	}
}

type fakeDatabases struct{ creates, previews int }

func (f *fakeDatabases) Create(_ context.Context, id string) (*models.DatabaseResource, error) {
	f.creates++
	return &models.DatabaseResource{ID: "db_1", ProjectID: id, DBName: "app2it_" + id, ConnectionURL: "postgres://app2it_" + id + ":pw@cluster/app2it_" + id}, nil
}

func (f *fakeDatabases) Destroy(context.Context, string) error { return nil }

func (f *fakeDatabases) CreatePreview(_ context.Context, id, branch string) (*models.DatabaseResource, error) {
	f.previews++
	return &models.DatabaseResource{ID: "db_2", ProjectID: id, Branch: branch, DBName: "pv", ConnectionURL: "postgres://pv/" + branch}, nil
}

func (f *fakeDatabases) DestroyPreview(context.Context, string, string) error { return nil }

func TestPoolProvisionsDatabaseFromManifest(t *testing.T) {
	files := map[string]string{"app2it.toml": "[database]\nenabled = true\n"}
	for k, v := range nodeApp {
		files[k] = v
	}
	f := newPool(t, files)
	dbs := &fakeDatabases{}
	rel := &fakeReleaser{}
	f.pool.Databases, f.pool.Releaser = dbs, rel
	f.pool.DatabaseCA = []byte("-----BEGIN CERTIFICATE-----\ntest\n")
	f.start(t)
	for i, id := range []string{"dep_1", "dep_2"} {
		f.queue(t, id, models.TriggerManual, time.Now().Add(time.Duration(i)*time.Second))
	}
	f.pool.Notify()
	f.waitFor(t, "dep_1")
	d := f.waitFor(t, "dep_2")
	if d.Status != models.StatusReady {
		t.Fatalf("dep_2 = %+v\n%s", d, d.BuildLog)
	}

	if dbs.creates != 1 {
		t.Fatalf("database provisioned %d times, want once across deploys", dbs.creates)
	}
	if p, _ := f.st.GetProjectByID(context.Background(), "prj_1"); !p.DatabaseEnabled {
		t.Error("project not marked as using a database")
	}
	// DATABASE_URL reaches every release, but never the build. Releases
	// carry the database CA, with clients pointed at it.
	for _, r := range rel.reqs {
		if r.Env["DATABASE_URL"] != "postgres://app2it_prj_1:pw@cluster/app2it_prj_1" {
			t.Errorf("release env DATABASE_URL = %q", r.Env["DATABASE_URL"])
		}
		for _, k := range []string{"NODE_EXTRA_CA_CERTS", "PGSSLROOTCERT"} {
			if r.Env[k] != "/var/task/.app2it/database-ca.pem" {
				t.Errorf("release env %s = %q", k, r.Env[k])
			}
		}
	}
	zr, err := zip.OpenReader(filepath.Join(f.artifacts.Dir, "prj_1", "dep_2.zip"))
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	ca, err := zr.Open(DatabaseCAPath)
	if err != nil {
		t.Fatalf("release bundle lacks %s: %v", DatabaseCAPath, err)
	}
	if b, _ := io.ReadAll(ca); string(b) != string(f.pool.DatabaseCA) {
		t.Errorf("bundled CA = %q", b)
	}
	for _, b := range f.exe.Builds() {
		for _, kv := range b.Env {
			if strings.HasPrefix(kv, "DATABASE_URL=") {
				t.Fatal("DATABASE_URL must not be passed to builds")
			}
		}
	}
}

func TestPoolFailsDatabaseManifestWithoutProvisioner(t *testing.T) {
	files := map[string]string{"app2it.toml": "[database]\nenabled = true\n"}
	for k, v := range nodeApp {
		files[k] = v
	}
	f := newPool(t, files)
	f.start(t)
	f.queue(t, "dep_1", models.TriggerPush, time.Now())
	f.pool.Notify()
	if d := f.waitFor(t, "dep_1"); d.Status != models.StatusFailed || !strings.Contains(d.ErrorMessage, "no database provisioner") {
		t.Fatalf("deployment = %+v", d)
	}
}

// TestPoolDoesNotFollowBuildSymlinks: a build controls its workspace, so
// files the control plane writes there afterwards must not follow symlinks
// out of it (onto other tenants' repositories, for example).
func TestPoolDoesNotFollowBuildSymlinks(t *testing.T) {
	files := map[string]string{"app2it.toml": "[database]\nenabled = true\n"}
	for k, v := range nodeApp {
		files[k] = v
	}
	for name, plant := range map[string]func(dir, outside string) error{
		"directory": func(dir, outside string) error {
			return os.Symlink(outside, filepath.Join(dir, ".app2it"))
		},
		"file": func(dir, outside string) error {
			if err := os.MkdirAll(filepath.Join(dir, ".app2it"), 0o755); err != nil {
				return err
			}
			if err := os.Symlink(filepath.Join(outside, "victim"), filepath.Join(dir, ".app2it", "build.json")); err != nil {
				return err
			}
			return os.Symlink(filepath.Join(outside, "victim2"), filepath.Join(dir, ".app2it", "database-ca.pem"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			outside := t.TempDir()
			for _, v := range []string{"victim", "victim2"} {
				if err := os.WriteFile(filepath.Join(outside, v), []byte("keep"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			f := newPool(t, files)
			f.pool.Databases, f.pool.Releaser = &fakeDatabases{}, &fakeReleaser{}
			f.pool.DatabaseCA = []byte("CA")
			f.exe.after = func(dir string) error { return plant(dir, outside) }
			f.start(t)
			f.queue(t, "dep_1", models.TriggerManual, time.Now())
			f.pool.Notify()
			f.waitFor(t, "dep_1")
			entries, _ := os.ReadDir(outside)
			for _, e := range entries {
				b, _ := os.ReadFile(filepath.Join(outside, e.Name()))
				if (e.Name() != "victim" && e.Name() != "victim2") || string(b) != "keep" {
					t.Errorf("control plane wrote outside the build: %s = %q", e.Name(), b)
				}
			}
		})
	}
}

// TestPoolStopsBuildsThatOutgrowTheirWorkspace: a build writing past the cap
// is cancelled and fails with an explanation.
func TestPoolStopsBuildsThatOutgrowTheirWorkspace(t *testing.T) {
	old := workspaceCheckInterval
	workspaceCheckInterval = 10 * time.Millisecond
	t.Cleanup(func() { workspaceCheckInterval = old })

	f := newPool(t, nodeApp)
	f.pool.MaxWorkspaceBytes = 1 << 20
	f.exe.block = true
	f.exe.before = func(dir string) error {
		return os.WriteFile(filepath.Join(dir, "huge.bin"), make([]byte, 2<<20), 0o644)
	}
	f.start(t)
	f.queue(t, "dep_1", models.TriggerManual, time.Now())
	f.pool.Notify()
	d := f.waitFor(t, "dep_1")
	if d.Status != models.StatusFailed || !strings.Contains(d.ErrorMessage, "disk limit") {
		t.Fatalf("deployment = %s %q", d.Status, d.ErrorMessage)
	}
}

func TestWorkspaceSizeIgnoresSymlinkTargets(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "big"), make([]byte, 1<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	// Directory entries and the link itself count (a few KiB on Linux); the
	// 1 MiB target must not.
	if got := workspaceSize(dir, 1<<30); got >= 1<<20 {
		t.Errorf("size %d counted the symlink target", got)
	}
}

// queueRollback queues a rollback of source, as the API does.
func (f *poolFixture) queueRollback(t *testing.T, id, source string) {
	t.Helper()
	d := &models.Deployment{ID: id, ProjectID: "prj_1", CommitSHA: strings.Repeat("a", 40), Branch: "main",
		Trigger: models.TriggerRollback, Status: models.StatusQueued, SourceDeploymentID: source, CreatedAt: time.Now()}
	if _, err := f.st.QueueRollback(context.Background(), d, &models.AuditEvent{ID: "aud_" + id}); err != nil {
		t.Fatal(err)
	}
}

func TestPoolRollbackReusesBundleWithCurrentEnv(t *testing.T) {
	ctx := context.Background()
	f := newPool(t, nodeApp)
	rel := &fakeReleaser{}
	f.pool.Releaser = rel
	f.pool.DatabaseCA = []byte("ca")
	if err := f.st.SetEnvVar(ctx, &models.EnvVar{ID: "ev_1", ProjectID: "prj_1", Key: "API_KEY", Value: "old"}); err != nil {
		t.Fatal(err)
	}
	f.start(t)
	f.queue(t, "dep_1", models.TriggerPush, time.Now())
	f.pool.Notify()
	if d := f.waitFor(t, "dep_1"); d.Status != models.StatusReady || d.Entry != "server.js" {
		t.Fatalf("first deployment = %+v", d)
	}

	// The secret is rotated and a database added after dep_1 was built.
	if err := f.st.SetEnvVar(ctx, &models.EnvVar{ID: "ev_1", ProjectID: "prj_1", Key: "API_KEY", Value: "rotated"}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SaveDatabaseResource(ctx, &models.DatabaseResource{ID: "db_1", ProjectID: "prj_1", DBName: "demo", ConnectionURL: "postgres://x"}); err != nil {
		t.Fatal(err)
	}
	setVars(t, f, models.EnvVar{Key: "NPM_TOKEN", Value: "tok-abcabcab", IsSecret: true, Target: models.EnvForBuild})
	f.queueRollback(t, "dep_2", "dep_1")
	f.pool.Notify()
	d := f.waitFor(t, "dep_2")
	if d.Status != models.StatusReady || d.S3ArtifactKey != "prj_1/dep_1.zip" || d.Entry != "server.js" {
		t.Fatalf("rollback = %+v\n%s", d, d.BuildLog)
	}
	if !strings.Contains(d.BuildLog, "reusing its bundle") || strings.Contains(d.BuildLog, "build succeeded") {
		t.Errorf("rollback log:\n%s", d.BuildLog)
	}
	if n := len(f.exe.Builds()); n != 1 {
		t.Fatalf("builds = %d, want 1 (the rollback must not build)", n)
	}
	r := rel.reqs[len(rel.reqs)-1]
	if r.ArtifactKey != "prj_1/dep_1.zip" || r.Entry != "server.js" || r.DeploymentID != "dep_2" ||
		r.Env["API_KEY"] != "rotated" || r.Env["DATABASE_URL"] != "postgres://x" || r.Env["PGSSLROOTCERT"] == "" {
		t.Errorf("rollback release request = %+v", r)
	}
	if _, leaked := r.Env["NPM_TOKEN"]; leaked {
		t.Error("the rollback gave the app a build-only secret")
	}
}

// A rollback runs a bundle on the runtime it was built for, not on the one
// the project uses now.
func TestPoolRollbackKeepsTheBundlesRuntime(t *testing.T) {
	f := newPool(t, nodeApp)
	rel := &fakeReleaser{}
	f.pool.Releaser = rel
	old := &models.Deployment{ID: "dep_26", ProjectID: "prj_1", CommitSHA: strings.Repeat("a", 40), Status: models.StatusReady,
		S3ArtifactKey: "prj_1/dep_26.zip", Entry: "server.js", Runtime: "nodejs26.x", CreatedAt: time.Now()}
	if err := f.st.CreateDeployment(context.Background(), old); err != nil {
		t.Fatal(err)
	}
	f.start(t)
	f.queue(t, "dep_24", models.TriggerPush, time.Now())
	f.pool.Notify()
	if d := f.waitFor(t, "dep_24"); d.Runtime != "nodejs24.x" || f.exe.Builds()[0].Runtime != "nodejs24.x" {
		t.Fatalf("build on the default runtime = %+v", d)
	}
	f.queueRollback(t, "dep_back", "dep_26")
	f.pool.Notify()
	d := f.waitFor(t, "dep_back")
	if d.Status != models.StatusReady || d.Runtime != "nodejs26.x" || rel.reqs[len(rel.reqs)-1].Runtime != "nodejs26.x" {
		t.Fatalf("rollback = %+v, released on %q", d, rel.reqs[len(rel.reqs)-1].Runtime)
	}
}

var pythonApp = map[string]string{
	"requirements.txt": "flask",
	"main.py":          "app = Flask(__name__)\n",
	"app2it.toml":      "[database]\nenabled = true\n",
}

func TestPoolRefusesPreviewRuntimesByDefault(t *testing.T) {
	f := newPool(t, pythonApp)
	dbs := &fakeDatabases{}
	f.pool.Databases = dbs
	f.start(t)
	f.queue(t, "dep_1", models.TriggerPush, time.Now())
	f.pool.Notify()
	d := f.waitFor(t, "dep_1")
	if d.Status != models.StatusFailed || !strings.Contains(d.BuildLog, "--preview-runtimes allow") {
		t.Fatalf("deployment = %+v\n%s", d, d.BuildLog)
	}
	if len(f.exe.Builds()) != 0 || dbs.creates != 0 {
		t.Fatal("a refused app was built or given a database")
	}
}

func TestPoolDeploysAndRollsBackPython(t *testing.T) {
	f := newPool(t, pythonApp)
	rel := &fakeReleaser{}
	f.pool.Releaser, f.pool.Databases, f.pool.AllowPreviewRuntimes = rel, &fakeDatabases{}, true
	f.pool.DatabaseCA = []byte("ca")
	f.start(t)
	f.queue(t, "dep_1", models.TriggerPush, time.Now())
	f.pool.Notify()
	d := f.waitFor(t, "dep_1")
	if d.Status != models.StatusReady || d.Runtime != "python3.15" || d.Entry != "main:app" || !strings.Contains(d.BuildLog, "calls the python3.15 runtime a preview") {
		t.Fatalf("deployment = %+v\n%s", d, d.BuildLog)
	}
	f.queueRollback(t, "dep_back", "dep_1")
	f.pool.Notify()
	if d := f.waitFor(t, "dep_back"); d.Status != models.StatusReady {
		t.Fatalf("rollback = %+v\n%s", d, d.BuildLog)
	}
	if len(rel.reqs) != 2 || len(f.exe.Builds()) != 1 {
		t.Fatalf("%d releases, %d builds", len(rel.reqs), len(f.exe.Builds()))
	}
	for _, r := range rel.reqs {
		_, node := r.Env["NODE_EXTRA_CA_CERTS"]
		if r.Runtime != "python3.15" || r.Entry != "main:app" || r.Env["PGSSLROOTCERT"] != "/var/task/.app2it/database-ca.pem" || node {
			t.Errorf("release = %+v", r)
		}
	}
}

func TestPoolRollbackRebuildsSourcesWithoutEntry(t *testing.T) {
	f := newPool(t, nodeApp)
	f.pool.Releaser = &fakeReleaser{}
	// A deployment from before entry files were recorded.
	old := &models.Deployment{ID: "dep_old", ProjectID: "prj_1", CommitSHA: strings.Repeat("a", 40), Status: models.StatusReady,
		S3ArtifactKey: "prj_1/dep_old.zip", CreatedAt: time.Now()}
	if err := f.st.CreateDeployment(context.Background(), old); err != nil {
		t.Fatal(err)
	}
	f.start(t)
	f.queueRollback(t, "dep_2", "dep_old")
	f.pool.Notify()
	d := f.waitFor(t, "dep_2")
	if d.Status != models.StatusReady || d.S3ArtifactKey != "prj_1/dep_2.zip" || d.Entry != "server.js" {
		t.Fatalf("rollback = %+v\n%s", d, d.BuildLog)
	}
	if !strings.Contains(d.BuildLog, "rebuilding commit") || len(f.exe.Builds()) != 1 {
		t.Errorf("expected a rebuild:\n%s", d.BuildLog)
	}
}

func TestPoolRollbackFailsWithoutSourceBundle(t *testing.T) {
	f := newPool(t, nodeApp)
	f.pool.Releaser = &fakeReleaser{}
	failed := &models.Deployment{ID: "dep_bad", ProjectID: "prj_1", Status: models.StatusFailed, CreatedAt: time.Now()}
	if err := f.st.CreateDeployment(context.Background(), failed); err != nil {
		t.Fatal(err)
	}
	f.start(t)
	f.queueRollback(t, "dep_2", "dep_bad")
	f.pool.Notify()
	d := f.waitFor(t, "dep_2")
	if d.Status != models.StatusFailed || !strings.Contains(d.ErrorMessage, "no bundle") || len(f.exe.Builds()) != 0 {
		t.Fatalf("rollback = %+v", d)
	}
}

func TestPoolReleasesPreviewsAndPromotes(t *testing.T) {
	ctx := context.Background()
	f := newPool(t, nodeApp)
	rel := &fakeReleaser{}
	f.pool.Releaser = rel
	f.start(t)

	// First live release: nothing earlier to restore.
	f.queue(t, "dep_1", models.TriggerPush, time.Now())
	f.pool.Notify()
	f.waitFor(t, "dep_1")

	if _, err := f.st.TouchPreview(ctx, "prj_1", "demo", "feature/x", time.Now()); err != nil {
		t.Fatal(err)
	}
	preview := &models.Deployment{ID: "dep_2", ProjectID: "prj_1", CommitSHA: strings.Repeat("b", 40), Branch: "feature/x",
		Trigger: models.TriggerPush, Target: models.TargetPreview, Status: models.StatusQueued, CreatedAt: time.Now()}
	next := &models.Deployment{ID: "dep_3", ProjectID: "prj_1", CommitSHA: strings.Repeat("c", 40), Branch: "main",
		Trigger: models.TriggerManual, Target: models.TargetNext, Status: models.StatusQueued, CreatedAt: time.Now().Add(time.Second)}
	for _, d := range []*models.Deployment{preview, next} {
		if err := f.st.CreateDeployment(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	f.pool.Notify()
	f.waitFor(t, "dep_2")
	if d := f.waitFor(t, "dep_3"); d.Status != models.StatusReady || d.RevisionID == "" {
		t.Fatalf("next deployment = %+v", d)
	}
	pv, _ := f.st.GetPreview(ctx, "prj_1", "feature/x")
	if pv.DeploymentID != "dep_2" || pv.URL != "https://demo.on.aws" || pv.CommitSHA != preview.CommitSHA {
		t.Fatalf("preview record = %+v", pv)
	}

	promote := &models.Deployment{ID: "dep_4", ProjectID: "prj_1", CommitSHA: next.CommitSHA, Branch: "main", Trigger: models.TriggerPromote,
		Target: models.TargetLive, SourceDeploymentID: "dep_3", Status: models.StatusQueued, CreatedAt: time.Now().Add(2 * time.Second)}
	if err := f.st.CreateDeployment(ctx, promote); err != nil {
		t.Fatal(err)
	}
	f.pool.Notify()
	if d := f.waitFor(t, "dep_4"); d.Status != models.StatusReady || !strings.Contains(d.BuildLog, "promoting dep_3") {
		t.Fatalf("promote = %+v\n%s", d, d.BuildLog)
	}
	if n := len(f.exe.Builds()); n != 3 {
		t.Fatalf("builds = %d, want 3 (promote must not build)", n)
	}

	reqs := map[string]deployer.Request{}
	for _, r := range rel.reqs {
		reqs[r.DeploymentID] = r
	}
	if r := reqs["dep_1"]; !r.FirstLive || r.Target != "" {
		t.Errorf("first live request = %+v", r)
	}
	if r := reqs["dep_2"]; r.Target != models.TargetPreview || r.Label != "demo--feature-x" || r.Endpoint != models.PreviewEndpoint("feature/x") {
		t.Errorf("preview request = %+v", r)
	}
	if r := reqs["dep_3"]; r.Target != models.TargetNext || r.FirstLive {
		t.Errorf("next request = %+v", r)
	}
	if r := reqs["dep_4"]; r.RevisionID == "" || r.FirstLive || r.Target != models.TargetLive {
		t.Errorf("promote request = %+v", r)
	}

	// Only a release waiting at next can be promoted.
	bad := &models.Deployment{ID: "dep_5", ProjectID: "prj_1", Trigger: models.TriggerPromote, Target: models.TargetLive,
		SourceDeploymentID: "dep_2", Status: models.StatusQueued, CreatedAt: time.Now().Add(3 * time.Second)}
	if err := f.st.CreateDeployment(ctx, bad); err != nil {
		t.Fatal(err)
	}
	f.pool.Notify()
	if d := f.waitFor(t, "dep_5"); d.Status != models.StatusFailed || !strings.Contains(d.ErrorMessage, "not a release awaiting promote") {
		t.Fatalf("bad promote = %+v", d)
	}
}

func TestPoolBuildsFromTheProjectRootDir(t *testing.T) {
	ctx := context.Background()
	files := map[string]string{"README.md": "monorepo", "apps/api/server.js": "other app"}
	for name, body := range nodeApp {
		files["apps/web/"+name] = body
	}
	f := newPool(t, files)
	p, _ := f.st.GetProjectByID(ctx, "prj_1")
	p.RootDir = "apps/web"
	if err := f.st.UpdateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	f.start(t)
	f.queue(t, "dep_1", models.TriggerPush, time.Now())
	f.pool.Notify()
	d := f.waitFor(t, "dep_1")
	if d.Status != models.StatusBuilt || d.Entry != "server.js" || !strings.Contains(d.BuildLog, "building from apps/web/") {
		t.Fatalf("deployment = %+v\n%s", d, d.BuildLog)
	}
	if b := f.exe.Builds(); len(b) != 1 || !strings.HasSuffix(b[0].Dir, filepath.Join("src", "apps", "web")) {
		t.Fatalf("build dir = %+v", b)
	}
	zr, err := zip.OpenReader(filepath.Join(f.artifacts.Dir, "prj_1", "dep_1.zip"))
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	for _, zf := range zr.File {
		if strings.Contains(zf.Name, "apps/") || zf.Name == "README.md" {
			t.Fatalf("bundle contains %s from outside the root dir", zf.Name)
		}
	}

	p.RootDir = "apps/missing"
	if err := f.st.UpdateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	f.queue(t, "dep_2", models.TriggerManual, time.Now())
	f.pool.Notify()
	if d := f.waitFor(t, "dep_2"); d.Status != models.StatusFailed || !strings.Contains(d.ErrorMessage, "apps/missing/, which is not a directory") {
		t.Fatalf("missing root = %+v", d)
	}
}

func TestAppDirRefusesSymlinks(t *testing.T) {
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "apps", "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(src, "apps", "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if dir, err := appDir(src, "apps/real"); err != nil || dir != filepath.Join(src, "apps", "real") {
		t.Fatalf("appDir = %s, %v", dir, err)
	}
	for _, bad := range []string{"apps/link", "file", "nope"} {
		if _, err := appDir(src, bad); err == nil {
			t.Errorf("appDir(%q) accepted", bad)
		}
	}
	if dir, _ := appDir(src, ""); dir != src {
		t.Fatal("empty root must build the whole source")
	}
}

func TestPoolDeploysAPlainStaticSiteWithoutBuilding(t *testing.T) {
	f := newPool(t, map[string]string{"index.html": "<h1>hi</h1>", "style.css": "h1{}"})
	f.start(t)
	f.queue(t, "dep_1", models.TriggerPush, time.Now())
	f.pool.Notify()
	d := f.waitFor(t, "dep_1")
	if d.Status != models.StatusBuilt || d.Entry != RuntimeEntry || !strings.Contains(d.BuildLog, "nothing to build") {
		t.Fatalf("static deployment = %+v\n%s", d, d.BuildLog)
	}
	if n := len(f.exe.Builds()); n != 0 {
		t.Fatalf("executor ran %d builds for a site with no build steps", n)
	}
	zr, err := zip.OpenReader(filepath.Join(f.artifacts.Dir, "prj_1", "dep_1.zip"))
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	names := map[string]bool{}
	for _, zf := range zr.File {
		names[zf.Name] = true
	}
	for _, want := range []string{"index.html", "style.css", RuntimeEntry, ".app2it/runtime.json"} {
		if !names[want] {
			t.Errorf("bundle missing %s: %v", want, names)
		}
	}
}

func TestPoolRegistersJobsOfLiveReleasesOnly(t *testing.T) {
	ctx := context.Background()
	files := map[string]string{"app2it.toml": "[[jobs]]\nname = \"sync\"\nschedule = \"@hourly\"\npath = \"/jobs/sync\"\ntimeout = \"5m\"\n"}
	for k, v := range nodeApp {
		files[k] = v
	}
	f := newPool(t, files)
	rel := &fakeReleaser{}
	f.pool.Releaser = rel
	f.pool.JobKeys = &jobs.Keys{Store: f.st}
	f.start(t)

	preview := &models.Deployment{ID: "dep_p", ProjectID: "prj_1", CommitSHA: strings.Repeat("a", 40), Branch: "b",
		Trigger: models.TriggerPush, Target: models.TargetPreview, Status: models.StatusQueued, CreatedAt: time.Now()}
	if _, err := f.st.TouchPreview(ctx, "prj_1", "demo", "b", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := f.st.CreateDeployment(ctx, preview); err != nil {
		t.Fatal(err)
	}
	f.pool.Notify()
	f.waitFor(t, "dep_p")
	if list, _ := f.st.ListJobs(ctx, "prj_1"); len(list) != 0 {
		t.Fatalf("a preview registered jobs: %+v", list)
	}

	f.queue(t, "dep_1", models.TriggerPush, time.Now().Add(time.Second))
	f.pool.Notify()
	if d := f.waitFor(t, "dep_1"); d.Status != models.StatusReady || len(d.Jobs) != 1 {
		t.Fatalf("live deployment = %+v", d)
	}
	// The jobs are saved just after the deployment is marked ready.
	list, _ := f.st.ListJobs(ctx, "prj_1")
	for deadline := time.Now().Add(5 * time.Second); len(list) == 0 && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
		list, _ = f.st.ListJobs(ctx, "prj_1")
	}
	if len(list) != 1 || list[0].Name != "sync" || list[0].NextRun.Before(time.Now()) {
		t.Fatalf("jobs = %+v", list)
	}
	secret, _ := f.pool.JobKeys.ProjectSecret(ctx, "prj_1")
	for _, r := range rel.reqs {
		if r.TimeoutSeconds != 300 { // previews too: a promote reuses the revision made for next
			t.Errorf("%s: request limit = %d", r.DeploymentID, r.TimeoutSeconds)
		}
		if r.Env[jobs.SecretEnv] != secret {
			t.Fatalf("release %s lacks the job secret", r.DeploymentID)
		}
	}
}

// slowReleaser records how many releases of one project overlap.
type slowReleaser struct {
	mu            sync.Mutex
	running, most int
}

func (f *slowReleaser) Deploy(_ context.Context, req deployer.Request, _ io.Writer) (*deployer.Result, error) {
	f.mu.Lock()
	f.running++
	f.most = max(f.most, f.running)
	f.mu.Unlock()
	time.Sleep(300 * time.Millisecond)
	f.mu.Lock()
	f.running--
	f.mu.Unlock()
	return &deployer.Result{RevisionARN: "arn:rev:" + req.DeploymentID, RevisionID: "rev-" + req.DeploymentID, URL: "https://demo.on.aws"}, nil
}

func TestPoolBuildsLanesInParallelButReleasesOneAtATime(t *testing.T) {
	defer func(old time.Duration) { releasePoll = old }(releasePoll)
	releasePoll = 20 * time.Millisecond
	f := newPool(t, nodeApp)
	rel := &slowReleaser{}
	f.pool.Releaser = rel
	ctx := context.Background()
	if _, err := f.st.TouchPreview(ctx, "prj_1", "demo", "feature-a", time.Now()); err != nil {
		t.Fatal(err)
	}
	f.queue(t, "live", models.TriggerManual, time.Now())
	preview := &models.Deployment{ID: "pa", ProjectID: "prj_1", CommitSHA: strings.Repeat("b", 40), Branch: "feature-a",
		Trigger: models.TriggerPush, Target: models.TargetPreview, Status: models.StatusQueued, CreatedAt: time.Now()}
	if err := f.st.CreateDeployment(ctx, preview); err != nil {
		t.Fatal(err)
	}
	f.start(t)
	f.pool.Notify()
	for _, id := range []string{"live", "pa"} {
		if d := f.waitFor(t, id); d.Status != models.StatusReady {
			t.Fatalf("%s = %s (%s), want READY", id, d.Status, d.ErrorMessage)
		}
	}
	if len(f.exe.Builds()) != 2 {
		t.Fatalf("builds = %d, want both lanes built", len(f.exe.Builds()))
	}
	if rel.most != 1 {
		t.Fatalf("%d releases of one project overlapped, want 1 at a time", rel.most)
	}
}

func TestPoolReportsActivity(t *testing.T) {
	p := &Pool{Store: store.NewMemStore(), Concurrency: 1, PollInterval: 20 * time.Millisecond}
	if last, busy := p.Activity(); !last.IsZero() || busy != 0 {
		t.Fatalf("before Run: %v, %d", last, busy)
	}
	if got := p.IdleLimit(); got != 2*20*time.Millisecond+10*time.Second {
		t.Fatalf("IdleLimit = %v", got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { p.Run(ctx); close(done) }()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if last, _ := p.Activity(); !last.IsZero() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no poll recorded")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
}

func TestIdleLimitDefaultsTheInterval(t *testing.T) {
	if got := (&Pool{}).IdleLimit(); got != 70*time.Second {
		t.Fatalf("IdleLimit = %v, want 2×30s+10s", got)
	}
}

// gateExecutor blocks every build until release is closed.
type gateExecutor struct {
	started chan struct{}
	release chan struct{}
}

func (g *gateExecutor) Run(ctx context.Context, _ BuildSpec, _ io.Writer) error {
	close(g.started)
	select {
	case <-g.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestPoolActivityCountsRunningBuilds(t *testing.T) {
	f := newPool(t, nodeApp)
	g := &gateExecutor{started: make(chan struct{}), release: make(chan struct{})}
	f.pool.Executor = g
	f.start(t)
	f.queue(t, "dep_1", models.TriggerPush, time.Now())
	f.pool.Notify()

	waitBusy := func(want int) time.Time {
		deadline := time.Now().Add(5 * time.Second)
		for {
			last, busy := f.pool.Activity()
			if busy == want {
				return last
			}
			if time.Now().After(deadline) {
				t.Fatalf("busy = %d, want %d", busy, want)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	during := waitBusy(1)
	select {
	case <-g.started:
	case <-time.After(5 * time.Second):
		t.Fatal("build never started")
	}
	close(g.release)
	after := waitBusy(0)
	if !after.After(during) {
		t.Fatalf("last poll did not advance: %v then %v", during, after)
	}
}

func TestPoolLeavesPnpmStoreOutOfBundle(t *testing.T) {
	for name, tc := range map[string]struct {
		left string
		want bool
	}{
		"store":                {".pnpm-store/v10/files/00/a", false},
		"global virtual store": {".pnpm-store/v10/links/ms/index.js", true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newPool(t, map[string]string{"package.json": `{"scripts":{"start":"node server.js"}}`, "pnpm-lock.yaml": "", "server.js": "listen(process.env.PORT)"})
			f.exe.after = func(dir string) error {
				p := filepath.Join(dir, filepath.FromSlash(tc.left))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					return err
				}
				return os.WriteFile(p, []byte("x"), 0o644)
			}
			f.start(t)
			f.queue(t, "dep_1", models.TriggerPush, time.Now())
			f.pool.Notify()
			d := f.waitFor(t, "dep_1")
			zr, err := zip.OpenReader(filepath.Join(f.artifacts.Dir, filepath.FromSlash(d.S3ArtifactKey)))
			if err != nil {
				t.Fatalf("%v\n%s", err, d.BuildLog)
			}
			defer zr.Close()
			found := false
			for _, file := range zr.File {
				found = found || file.Name == tc.left
			}
			if found != tc.want {
				t.Errorf("%s in the bundle = %v, want %v", tc.left, found, tc.want)
			}
		})
	}
}

func TestPoolReleasesNothingForADisabledApp(t *testing.T) {
	ctx := context.Background()
	f := newPool(t, nodeApp)
	releaser := &fakeReleaser{}
	f.pool.Releaser = releaser
	f.queue(t, "dep_1", models.TriggerPush, time.Now()) // queued just before
	if err := f.st.SetDisabled(ctx, "prj_1", &models.Outage{Reason: "x"}, false, nil); err != nil {
		t.Fatal(err)
	}
	f.start(t)
	f.pool.Notify()
	d := f.waitFor(t, "dep_1")
	if d.Status != models.StatusFailed || !strings.Contains(d.ErrorMessage, "the app is disabled") || len(f.exe.Builds()) != 0 {
		t.Fatalf("deployment = %+v", d)
	}
}
