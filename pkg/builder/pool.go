package builder

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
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
	Releaser Releaser
	// Databases provisions databases for projects whose appit.toml enables
	// one. Nil means such builds fail with an explanation.
	Databases dbprov.Manager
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
	res, err := p.Releaser.Deploy(deployCtx, deployer.Request{
		ProjectID:       dep.ProjectID,
		DeploymentID:    dep.ID,
		CommitSHA:       dep.CommitSHA,
		ArtifactKey:     art.Key,
		ArtifactVersion: art.Version,
		Entry:           art.Plan.Entry,
		Env:             art.Env,
	}, logBuf)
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
	if err := p.Executor.Run(ctx, BuildSpec{Dir: src, Steps: plan.Steps, Env: env}, logw); err != nil {
		return nil, err
	}
	if err := CheckEntry(src, plan); err != nil {
		return nil, err
	}

	if err := writeManifest(src, plan); err != nil {
		return nil, err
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
	// The release (not the build) gets DATABASE_URL: build containers can't
	// reach the database's VPC in production (D19).
	vals := make(map[string]string, len(vars)+1)
	for _, v := range vars {
		vals[v.Key] = v.Value
	}
	db, err := p.Store.GetDatabaseResourceByProject(ctx, project.ID)
	switch {
	case err == nil:
		vals[dbprov.EnvKey] = db.ConnectionURL
		fmt.Fprintf(logw, "# %s will be set for database %s\n", dbprov.EnvKey, db.DBName)
	case !errors.Is(err, store.ErrNotFound):
		return nil, fmt.Errorf("load database: %w", err)
	}
	return &Artifact{Key: key, Version: version, Plan: plan, Env: vals}, nil
}

func writeManifest(src string, plan *Plan) error {
	b, err := json.MarshalIndent(plan, "", "  ")
	if err != nil {
		return err
	}
	p := filepath.Join(src, filepath.FromSlash(ManifestPath))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, b, 0o644)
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
	mu        sync.Mutex
	max       int
	buf       []byte
	truncated bool
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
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
