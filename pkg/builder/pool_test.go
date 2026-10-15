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

	"github.com/appit-platform/appit/pkg/deployer"
	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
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
	return &deployer.Result{RevisionARN: "arn:rev:1", URL: "https://demo.on.aws"}, nil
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

type fakeDatabases struct{ creates int }

func (f *fakeDatabases) Create(_ context.Context, id string) (*models.DatabaseResource, error) {
	f.creates++
	return &models.DatabaseResource{ID: "db_1", ProjectID: id, DBName: "appit_" + id, ConnectionURL: "postgres://appit_" + id + ":pw@cluster/appit_" + id}, nil
}

func (f *fakeDatabases) Destroy(context.Context, string) error { return nil }

func TestPoolProvisionsDatabaseFromManifest(t *testing.T) {
	files := map[string]string{"appit.toml": "[database]\nenabled = true\n"}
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
		if r.Env["DATABASE_URL"] != "postgres://appit_prj_1:pw@cluster/appit_prj_1" {
			t.Errorf("release env DATABASE_URL = %q", r.Env["DATABASE_URL"])
		}
		for _, k := range []string{"NODE_EXTRA_CA_CERTS", "PGSSLROOTCERT"} {
			if r.Env[k] != "/var/task/.appit/database-ca.pem" {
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
	files := map[string]string{"appit.toml": "[database]\nenabled = true\n"}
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
	files := map[string]string{"appit.toml": "[database]\nenabled = true\n"}
	for k, v := range nodeApp {
		files[k] = v
	}
	for name, plant := range map[string]func(dir, outside string) error{
		"directory": func(dir, outside string) error {
			return os.Symlink(outside, filepath.Join(dir, ".appit"))
		},
		"file": func(dir, outside string) error {
			if err := os.MkdirAll(filepath.Join(dir, ".appit"), 0o755); err != nil {
				return err
			}
			if err := os.Symlink(filepath.Join(outside, "victim"), filepath.Join(dir, ".appit", "build.json")); err != nil {
				return err
			}
			return os.Symlink(filepath.Join(outside, "victim2"), filepath.Join(dir, ".appit", "database-ca.pem"))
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
	if got := workspaceSize(dir, 1<<30); got > 4096 {
		t.Errorf("size %d counted the symlink target", got)
	}
}
