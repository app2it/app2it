package builder

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/appit-platform/appit/pkg/dbprov"
	"github.com/appit-platform/appit/pkg/deployer"
	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

// Source fetches the files of a commit as a tar stream.
type Source interface {
	Archive(ctx context.Context, slug, sha string) (io.ReadCloser, error)
}

// Releaser deploys a built bundle; *deployer.Deployer implements it.
type Releaser interface {
	Deploy(ctx context.Context, req deployer.Request, log io.Writer) (*deployer.Result, error)
}

// Pool runs builds for QUEUED deployments and, when a Releaser is set,
// releases them (DECISIONS.md D7, D8, D9).
type Pool struct {
	Store     store.Store
	Source    Source
	Executor  Executor
	Artifacts ArtifactStore
	// Releaser deploys successful builds. Nil means builds end as BUILT.
	Releaser  Releaser
	LogOutput func(projectID, deploymentID string, fragment []byte)
	// Databases provisions databases for projects whose appit.toml enables
	// one. Nil means such builds fail with an explanation.
	Databases dbprov.Manager
	// MaxWorkspaceBytes stops a build whose workspace (source, dependencies
	// and output) grows beyond it, so one tenant cannot fill the host's
	// disk. Zero disables the check.
	MaxWorkspaceBytes int64
	// DatabaseCA, when set, is shipped as DatabaseCAPath in releases of
	// projects with a database, with NODE_EXTRA_CA_CERTS and PGSSLROOTCERT
	// pointing at it (dbprov.RDSCABundle on Aurora).
	DatabaseCA []byte
	// DeployTimeout bounds one release. Default 10m.
	DeployTimeout time.Duration

	// Concurrency is the number of builds run at once. Default 2.
	Concurrency int
	// Timeout bounds one build, including packaging and upload. Default 15m.
	Timeout time.Duration
	// PollInterval is how often idle workers check for work. Default 2s.
	PollInterval time.Duration
	// WorkDir holds temporary build directories. Default os.TempDir().
	WorkDir string

	wakeOnce sync.Once
	wake     chan struct{}
}

// ManifestPath is where each bundle records how it was built and how to
// start it, for the deployer.
const ManifestPath = ".appit/build.json"

// DatabaseCAPath is where releases with a database carry the certificate
// authorities for verifying it (Pool.DatabaseCA), under ReleaseRoot, the
// directory Lambda Web Functions run release code from.
const (
	DatabaseCAPath = ".appit/database-ca.pem"
	ReleaseRoot    = "/var/task"
)

// maxLogBytes caps the build log kept on the deployment.
const maxLogBytes = 1 << 20

func (p *Pool) wakeChan() chan struct{} {
	p.wakeOnce.Do(func() { p.wake = make(chan struct{}, 1) })
	return p.wake
}

// Notify wakes an idle worker immediately, e.g. when a deployment is queued.
// It never blocks.
func (p *Pool) Notify() {
	select {
	case p.wakeChan() <- struct{}{}:
	default:
	}
}

func (p *Pool) defaults() {
	if p.Concurrency <= 0 {
		p.Concurrency = 2
	}
	if p.Timeout <= 0 {
		p.Timeout = 15 * time.Minute
	}
	if p.PollInterval <= 0 {
		p.PollInterval = 2 * time.Second
	}
	if p.DeployTimeout <= 0 {
		p.DeployTimeout = 10 * time.Minute
	}
	if p.WorkDir == "" {
		p.WorkDir = os.TempDir()
	}
}

// Run processes deployments until ctx is cancelled, then waits for running
// builds to stop. Builds interrupted by cancellation are marked FAILED.
func (p *Pool) Run(ctx context.Context) {
	p.defaults()
	wake := p.wakeChan()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		p.reapStaleBuilds(ctx)
	}()
	for i := range p.Concurrency {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p.worker(ctx, i, wake)
		}()
	}
	wg.Wait()
}

func (p *Pool) worker(ctx context.Context, id int, wake chan struct{}) {
	ticker := time.NewTicker(p.PollInterval)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		dep, err := p.Store.ClaimNextDeployment(ctx)
		switch {
		case err == nil:
			p.build(ctx, dep)
			p.Notify() // other projects may be waiting behind this one
			continue
		case errors.Is(err, store.ErrNotFound):
		case ctx.Err() != nil:
			return
		default:
			log.Printf("[builder] worker %d: claim: %v", id, err)
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-ticker.C:
		}
	}
}

// reapStaleBuilds fails builds and releases whose worker died (e.g. a
// crash), so their project is not blocked forever. One older than the build
// and deploy timeouts plus a grace period cannot still be running.
func (p *Pool) reapStaleBuilds(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		cutoff := time.Now().Add(-(p.Timeout + p.DeployTimeout + 5*time.Minute))
		n, err := p.Store.FailStaleBuilds(ctx, cutoff, "build interrupted: the builder stopped before it finished")
		if err != nil && ctx.Err() == nil {
			log.Printf("[builder] reap stale builds: %v", err)
		}
		if n > 0 {
			log.Printf("[builder] marked %d stale build(s) as failed", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// build runs one claimed deployment to BUILT, READY, or FAILED.
func (p *Pool) build(ctx context.Context, dep *models.Deployment) {
	buildCtx, cancel := context.WithTimeout(ctx, p.Timeout)
	defer cancel()

	logBuf := &tailBuffer{max: maxLogBytes}
	if p.LogOutput != nil {
		logBuf.output = func(fragment []byte) { p.LogOutput(dep.ProjectID, dep.ID, fragment) }
	}
	started := time.Now()
	fmt.Fprintf(logBuf, "# appit build %s for commit %s\n", dep.ID, dep.CommitSHA)
	log.Printf("[builder] building %s (%s)", dep.ID, shortSHA(dep.CommitSHA))

	art, err := p.runBuild(buildCtx, dep, logBuf)
	var result models.BuildResult
	if err == nil {
		result = models.BuildResult{Status: models.StatusBuilt, ArtifactKey: art.Key, ArtifactVersion: art.Version}
		if p.Releaser != nil {
			result.Status = models.StatusDeploying
		}
	}
	if err != nil {
		if errors.Is(buildCtx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("build timed out after %s", p.Timeout)
		} else if ctx.Err() != nil {
			err = errors.New("build cancelled: the control plane is shutting down")
		}
		fmt.Fprintf(logBuf, "\n# build failed: %v\n", err)
		result = models.BuildResult{Status: models.StatusFailed, Error: err.Error()}
	} else {
		fmt.Fprintf(logBuf, "\n# build succeeded in %s; artifact %s\n", time.Since(started).Round(time.Second), art.Key)
	}
	result.Log = logBuf.String()

	// Record the outcome even if ctx was cancelled.
	saveCtx, cancelSave := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelSave()
	if err := p.Store.FinishBuild(saveCtx, dep.ID, result); err != nil {
		log.Printf("[builder] record result of %s: %v", dep.ID, err)
		return
	}
	log.Printf("[builder] %s %s in %s", dep.ID, strings.ToLower(string(result.Status)), time.Since(started).Round(100*time.Millisecond))
	if result.Status == models.StatusDeploying {
		p.release(ctx, dep, art, logBuf)
	}
}

// release deploys a built artifact and records the outcome.
func (p *Pool) release(ctx context.Context, dep *models.Deployment, art *Artifact, logBuf *tailBuffer) {
	deployCtx, cancel := context.WithTimeout(ctx, p.DeployTimeout)
	defer cancel()
	started := time.Now()
	res, err := func() (*deployer.Result, error) {
		project, err := p.Store.GetProjectByID(deployCtx, dep.ProjectID)
		if err != nil {
			return nil, fmt.Errorf("load project for release: %w", err)
		}
		return p.Releaser.Deploy(deployCtx, deployer.Request{
			ProjectSlug:     project.Slug,
			ProjectID:       dep.ProjectID,
			DeploymentID:    dep.ID,
			CommitSHA:       dep.CommitSHA,
			ArtifactKey:     art.Key,
			ArtifactVersion: art.Version,
			Entry:           art.Plan.Entry,
			Env:             art.Env,
		}, logBuf)
	}()
	if err != nil {
		switch {
		case errors.Is(deployCtx.Err(), context.DeadlineExceeded):
			err = fmt.Errorf("deploy timed out after %s: %w", p.DeployTimeout, err)
		case ctx.Err() != nil:
			err = errors.New("deploy cancelled: the control plane is shutting down")
		}
		fmt.Fprintf(logBuf, "\n# deploy failed: %v\n", err)
	} else {
		fmt.Fprintf(logBuf, "\n# deployed in %s: %s\n", time.Since(started).Round(time.Second), res.URL)
	}
	outcome := deployer.Outcome(res, err)
	outcome.Log = logBuf.String()

	saveCtx, cancelSave := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelSave()
	if err := p.Store.FinishDeploy(saveCtx, dep.ID, outcome); err != nil {
		log.Printf("[builder] record release of %s: %v", dep.ID, err)
		return
	}
	log.Printf("[builder] %s %s", dep.ID, strings.ToLower(string(outcome.Status)))
}

// Artifact is a built, stored bundle.
type Artifact struct {
	Key     string
	Version string // S3 object version; "" for unversioned stores
	Plan    *Plan
	Env     map[string]string // project environment variables, for the release
}

func (p *Pool) runBuild(ctx context.Context, dep *models.Deployment, logw io.Writer) (*Artifact, error) {
	project, err := p.Store.GetProjectByID(ctx, dep.ProjectID)
	if err != nil {
		return nil, fmt.Errorf("load project: %w", err)
	}
	vars, err := p.Store.GetEnvVarsByProject(ctx, project.ID)
	if err != nil {
		return nil, fmt.Errorf("load environment variables: %w", err)
	}

	dir, err := os.MkdirTemp(p.WorkDir, "appit-build-"+dep.ID+"-")
	if err != nil {
		return nil, fmt.Errorf("create build dir: %w", err)
	}
	defer os.RemoveAll(dir)
	src := filepath.Join(dir, "src")
	if err := os.Mkdir(src, 0o755); err != nil {
		return nil, err
	}

	fmt.Fprintf(logw, "# fetching source\n")
	archive, err := p.Source.Archive(ctx, project.Slug, dep.CommitSHA)
	if err != nil {
		return nil, fmt.Errorf("fetch source: %w", err)
	}
	err = ExtractTar(archive, src)
	archive.Close()
	if err != nil {
		return nil, err
	}

	plan, err := Detect(src)
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(logw, "# detected %s app (%s); entry file: %s\n", plan.Runtime, plan.PackageManager, plan.Entry)
	if plan.Database {
		if p.Databases == nil {
			return nil, errors.New("appit.toml enables a database, but this appit server has no database provisioner configured")
		}
		db, created, err := dbprov.Ensure(ctx, p.Store, p.Databases, project)
		if err != nil {
			return nil, err
		}
		if created {
			fmt.Fprintf(logw, "# provisioned database %s (from [database] enabled in appit.toml)\n", db.DBName)
		}
	}
	for _, w := range plan.Warnings {
		fmt.Fprintf(logw, "# warning: %s\n", w)
	}

	env := make([]string, 0, len(vars))
	for _, v := range vars {
		env = append(env, v.Key+"="+v.Value)
	}
	buildCtx, stopBuild := context.WithCancelCause(ctx)
	watched := make(chan struct{})
	if p.MaxWorkspaceBytes > 0 {
		go func() {
			defer close(watched)
			watchWorkspace(buildCtx, src, p.MaxWorkspaceBytes, workspaceCheckInterval, stopBuild)
		}()
	} else {
		close(watched)
	}
	err = p.Executor.Run(buildCtx, BuildSpec{Dir: src, Steps: plan.Steps, Env: env}, logw)
	cause := context.Cause(buildCtx)
	stopBuild(nil)
	<-watched
	if errors.Is(cause, errWorkspaceTooLarge) {
		return nil, fmt.Errorf("%w (limit %d MiB)", errWorkspaceTooLarge, p.MaxWorkspaceBytes>>20)
	}
	if err != nil {
		return nil, err
	}
	if err := CheckEntry(src, plan); err != nil {
		return nil, err
	}

	if err := writeManifest(src, plan); err != nil {
		return nil, err
	}
	// The release (not the build) gets DATABASE_URL: build containers can't
	// reach the database's VPC in production (D19).
	vals := make(map[string]string, len(vars)+3)
	for _, v := range vars {
		vals[v.Key] = v.Value
	}
	db, err := p.Store.GetDatabaseResourceByProject(ctx, project.ID)
	switch {
	case err == nil:
		vals[dbprov.EnvKey] = db.ConnectionURL
		fmt.Fprintf(logw, "# %s will be set for database %s\n", dbprov.EnvKey, db.DBName)
		if len(p.DatabaseCA) > 0 {
			if err := writeBuildFile(src, DatabaseCAPath, p.DatabaseCA); err != nil {
				return nil, err
			}
			// Point common clients at it unless the project chose its own.
			for _, k := range []string{"NODE_EXTRA_CA_CERTS", "PGSSLROOTCERT"} {
				if _, set := vals[k]; !set {
					vals[k] = ReleaseRoot + "/" + DatabaseCAPath
				}
			}
		}
	case !errors.Is(err, store.ErrNotFound):
		return nil, fmt.Errorf("load database: %w", err)
	}

	key := fmt.Sprintf("%s/%s.zip", project.ID, dep.ID)
	fmt.Fprintf(logw, "\n# packaging and uploading %s\n", key)
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(WriteZip(src, pw)) }()
	version, err := p.Artifacts.Put(ctx, key, pr)
	pr.CloseWithError(err) // unblock the zip writer if the upload stopped early
	if err != nil {
		return nil, fmt.Errorf("upload artifact: %w", err)
	}
	return &Artifact{Key: key, Version: version, Plan: plan, Env: vals}, nil
}

func writeManifest(src string, plan *Plan) error {
	b, err := json.MarshalIndent(plan, "", "  ")
	if err != nil {
		return err
	}
	return writeBuildFile(src, ManifestPath, b)
}

// writeBuildFile creates rel (slash-separated) in a finished build's
// directory. The build controlled that directory, so whatever it left at rel
// or its parent (a symlink to another tenant's repository, say) is replaced,
// and os.Root keeps every operation inside src.
func writeBuildFile(src, rel string, data []byte) error {
	root, err := os.OpenRoot(src)
	if err != nil {
		return err
	}
	defer root.Close()
	dir := path.Dir(rel)
	if info, err := root.Lstat(dir); err == nil && !info.IsDir() {
		if err := root.Remove(dir); err != nil {
			return fmt.Errorf("replace %s: %w", dir, err)
		}
	}
	if err := root.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := root.Remove(rel); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("replace %s: %w", rel, err)
	}
	f, err := root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// tailBuffer keeps the last max bytes written, so a runaway build log
// cannot exhaust memory or bloat the deployment record.
type tailBuffer struct {
	output    func([]byte)
	mu        sync.Mutex
	max       int
	buf       []byte
	truncated bool
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.output != nil {
		t.output(p)
	}
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.max {
		t.buf = append(t.buf[:0], t.buf[len(t.buf)-t.max:]...)
		t.truncated = true
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.truncated {
		return "[... earlier output truncated ...]\n" + string(t.buf)
	}
	return string(t.buf)
}

// errWorkspaceTooLarge ends a build that exceeded Pool.MaxWorkspaceBytes.
var errWorkspaceTooLarge = errors.New("build workspace exceeded its disk limit")

// workspaceCheckInterval is how often a running build's disk use is measured.
var workspaceCheckInterval = 5 * time.Second

// watchWorkspace cancels the build with errWorkspaceTooLarge once dir holds
// more than limit bytes, checking every interval until ctx ends.
func watchWorkspace(ctx context.Context, dir string, limit int64, interval time.Duration, cancel context.CancelCauseFunc) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if workspaceSize(dir, limit) > limit {
			cancel(errWorkspaceTooLarge)
			return
		}
	}
}

// workspaceSize sums the sizes of everything under dir without following
// symlinks, stopping early once it passes limit.
func workspaceSize(dir string, limit int64) int64 {
	var total int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // files vanish while a build runs
		}
		if info, err := d.Info(); err == nil {
			total += info.Size()
		}
		if total > limit {
			return filepath.SkipAll
		}
		return nil
	})
	return total
}
