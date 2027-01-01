package builder

import (
	"bytes"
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
	"sync/atomic"
	"time"

	"github.com/app2it/app2it/internal/ids"
	"github.com/app2it/app2it/pkg/checks"
	"github.com/app2it/app2it/pkg/dbprov"
	"github.com/app2it/app2it/pkg/deployer"
	"github.com/app2it/app2it/pkg/jobs"
	"github.com/app2it/app2it/pkg/logger"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/previews"
	"github.com/app2it/app2it/pkg/store"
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
// releases them.
type Pool struct {
	Store     store.Store
	Source    Source
	Executor  Executor
	Artifacts ArtifactStore
	// Releaser deploys successful builds. Nil means builds end as BUILT.
	Releaser  Releaser
	LogOutput func(projectID, deploymentID string, fragment []byte)
	// Databases provisions databases for projects whose app2it.toml enables
	// one. Nil means such builds fail with an explanation.
	Databases dbprov.Manager
	// Checks runs the deploy checks before any of the app's code. Nil
	// runs none.
	Checks *checks.Checker
	// AllowPreviewRuntimes permits runtimes AWS still calls a preview
	// (previewRuntimes). Without it, builds for them fail with an explanation.
	AllowPreviewRuntimes bool
	// MaxWorkspaceBytes stops a build whose workspace (source, dependencies
	// and output) grows beyond it, so one tenant cannot fill the host's
	// disk. Zero disables the check.
	MaxWorkspaceBytes int64
	// DatabaseCA, when set, is shipped as DatabaseCAPath in releases of
	// projects with a database, with NODE_EXTRA_CA_CERTS and PGSSLROOTCERT
	// pointing at it (dbprov.RDSCABundle on Aurora).
	DatabaseCA []byte
	// JobKeys, when set, gives releases APP2IT_JOB_SECRET and registers a live
	// release's scheduled jobs.
	JobKeys *jobs.Keys
	// Tasks runs deploy tasks. Nil means builds that declare them fail.
	Tasks *jobs.Tasks
	// Events, when set, is told about each deployment state change (claimed,
	// built, released) with the stored deployment. It must not block.
	Events func(*models.Deployment)
	// DeployTimeout bounds one release, apart from its deploy tasks and the
	// wait for the project's other release. Default 10m.
	DeployTimeout time.Duration

	// Concurrency is the number of builds run at once. Default 2.
	Concurrency int
	// Timeout bounds one build, including packaging and upload. Default 15m.
	Timeout time.Duration
	// PollInterval is how often idle workers check for work when no queue
	// notification arrives. Default 30s: the API calls Notify for every
	// deployment it queues, so this is only a fallback, and a short poll
	// keeps Aurora Serverless from scaling down while idle.
	PollInterval time.Duration

	// WorkDir holds temporary build directories. Default os.TempDir().
	WorkDir string

	wakeOnce sync.Once
	wake     chan struct{}

	lastPoll atomic.Int64 // unix nanoseconds of the latest queue poll
	busy     atomic.Int32 // builds in progress
}

// ManifestPath is where each bundle records how it was built and how to
// start it, for the deployer.
const ManifestPath = ".app2it/build.json"

// DatabaseCAPath is where releases with a database carry the certificate
// authorities for verifying it (Pool.DatabaseCA), under ReleaseRoot, the
// directory Lambda Web Functions run release code from.
const (
	DatabaseCAPath = ".app2it/database-ca.pem"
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
		p.PollInterval = 30 * time.Second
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
	if p.Tasks != nil {
		p.Tasks.Interrupted(ctx)
	}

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
		p.lastPoll.Store(time.Now().UnixNano())
		dep, err := p.Store.ClaimNextDeployment(ctx)
		switch {
		case err == nil:
			p.event(dep.ID)
			func() {
				p.busy.Add(1)
				// Deferred so every exit path from build updates activity.
				defer func() {
					p.lastPoll.Store(time.Now().UnixNano())
					p.busy.Add(-1)
				}()
				p.build(ctx, dep)
			}()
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
// and deploy timeouts, the wait for another release and a grace period cannot
// still be running.
func (p *Pool) reapStaleBuilds(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		cutoff := time.Now().Add(-(p.Timeout + 2*(p.DeployTimeout+MaxDeployTaskTime) + 5*time.Minute))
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

	logBuf := &tailBuffer{max: maxLogBytes, clock: time.Now}
	if p.LogOutput != nil {
		logBuf.output = func(fragment []byte) { p.LogOutput(dep.ProjectID, dep.ID, fragment) }
	}
	started := time.Now()
	fmt.Fprintf(logBuf, "# app2it build %s for commit %s\n", dep.ID, dep.CommitSHA)
	if dep.TriggeredBy != "" {
		fmt.Fprintf(logBuf, "# started by %s (%s)\n", dep.TriggeredBy, dep.Trigger)
	}
	log.Printf("[builder] building %s (%s)", dep.ID, shortSHA(dep.CommitSHA))

	if dep.Target == models.TargetPreview {
		// An earlier preview of the branch may still be going away.
		previews.Lock(dep.ProjectID, dep.Branch)()
	}

	var art *Artifact
	var err error
	var checkResults []models.CheckResult
	if err = p.refuseDisabled(buildCtx, dep); err != nil {
		// Disabled since it was queued.
	} else if dep.SourceDeploymentID != "" {
		// A rollback must always work during an incident, so it skips the
		// checks. Other reuse still reaches them: a promotion must not get past
		// the sign-in check a direct live deploy would meet.
		if dep.Trigger != models.TriggerRollback {
			err = p.runMetadataChecks(buildCtx, dep, logBuf, &checkResults)
		}
		if err == nil {
			art, err = p.reuse(buildCtx, dep, logBuf)
		}
	}
	if art == nil && err == nil {
		art, err = p.runBuild(buildCtx, dep, logBuf, &checkResults)
	}
	var result models.BuildResult
	if err == nil {
		result = models.BuildResult{Status: models.StatusBuilt, ArtifactKey: art.Key, ArtifactVersion: art.Version, Entry: art.Plan.Entry, Runtime: art.Plan.LambdaRuntime, Jobs: art.Plan.Jobs, Tasks: art.Plan.Tasks}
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
		if errors.Is(err, errChecksFailed) {
			fmt.Fprintf(logBuf, "\n# deploy stopped: %v\n", err)
			result = models.BuildResult{Status: models.StatusChecksFailed, Error: err.Error()}
		} else {
			fmt.Fprintf(logBuf, "\n# build failed: %v\n", err)
			result = models.BuildResult{Status: models.StatusFailed, Error: err.Error()}
		}
	} else if !art.Reused {
		fmt.Fprintf(logBuf, "\n# build succeeded in %s; artifact %s\n", time.Since(started).Round(time.Second), art.Key)
	}
	result.Log = logBuf.String()
	result.Checks = checkResults

	// Record the outcome even if ctx was cancelled.
	saveCtx, cancelSave := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelSave()
	if err := p.Store.FinishBuild(saveCtx, dep.ID, result); err != nil {
		log.Printf("[builder] record result of %s: %v", dep.ID, err)
		return
	}
	if result.Status == models.StatusChecksFailed {
		p.auditChecks(saveCtx, dep, models.AuditDeployChecksFailed, checkResults)
	}
	log.Printf("[builder] %s %s in %s", dep.ID, strings.ToLower(string(result.Status)), time.Since(started).Round(100*time.Millisecond))
	p.event(dep.ID)
	if result.Status == models.StatusDeploying {
		p.release(ctx, dep, art, logBuf)
	}
}

var errDisabled = errors.New("the app is disabled, so nothing was released; enable it with app2it enable, then deploy again")

// releasable returns an error for a project that gets no releases.
func releasable(p *models.Project) error {
	switch {
	case p.DeletedAt != nil:
		return errors.New("the project was deleted, so nothing was released")
	case p.Disabled != nil:
		return errDisabled
	}
	return nil
}

// refuseDisabled reads whether dep's project can still get a release.
func (p *Pool) refuseDisabled(ctx context.Context, dep *models.Deployment) error {
	project, err := p.Store.GetProjectByID(ctx, dep.ProjectID)
	if err != nil {
		return fmt.Errorf("load project: %w", err)
	}
	return releasable(project)
}

// releasePoll is how often a built deployment checks whether its project's
// other release has finished.
var releasePoll = 2 * time.Second

// awaitRelease waits for the project's release lease: builds of
// different lanes run in parallel, but only one release per project talks to
// the deployer at a time.
func (p *Pool) awaitRelease(ctx context.Context, id string, logBuf *tailBuffer) error {
	waited := false
	for {
		ok, err := p.Store.AcquireRelease(ctx, id)
		if err != nil {
			return fmt.Errorf("take the release lease: %w", err)
		}
		if ok {
			return nil
		}
		if !waited {
			waited = true
			fmt.Fprintf(logBuf, "# waiting for another release of this project to finish\n")
		}
		select {
		case <-ctx.Done():
			return errors.New("timed out waiting for another release of this project to finish")
		case <-time.After(releasePoll):
		}
	}
}

// release deploys a built artifact and records the outcome.
func (p *Pool) release(ctx context.Context, dep *models.Deployment, art *Artifact, logBuf *tailBuffer) {
	tasks := p.deployTasks(dep, art, logBuf)
	limit := p.DeployTimeout + taskTime(tasks)
	deployCtx, cancel := context.WithCancel(ctx)
	defer func() { cancel() }()
	started := time.Now()
	res, err := func() (*deployer.Result, error) {
		// The release ahead may take its own full time.
		waitCtx, cancelWait := context.WithTimeout(ctx, p.DeployTimeout+MaxDeployTaskTime)
		defer cancelWait()
		if err := p.awaitRelease(waitCtx, dep.ID, logBuf); err != nil {
			return nil, err
		}
		cancel()
		deployCtx, cancel = context.WithTimeout(ctx, limit)
		project, err := p.Store.GetProjectByID(deployCtx, dep.ProjectID)
		if err != nil {
			return nil, fmt.Errorf("load project for release: %w", err)
		}
		if err := releasable(project); err != nil {
			return nil, err
		}
		req := deployer.Request{
			ProjectSlug:     project.Slug,
			ProjectID:       dep.ProjectID,
			DeploymentID:    dep.ID,
			CommitSHA:       dep.CommitSHA,
			ArtifactKey:     art.Key,
			ArtifactVersion: art.Version,
			Entry:           art.Plan.Entry,
			Runtime:         art.Plan.LambdaRuntime,
			Env:             art.Env,
			Target:          dep.Target,
			RevisionID:      art.RevisionID,
		}
		// Every target: a promote reuses the revision made for next.
		for _, j := range art.Plan.Jobs {
			req.TimeoutSeconds = max(req.TimeoutSeconds, int32(j.TimeoutSeconds))
		}
		for _, t := range art.Plan.Tasks { // manual ones too
			req.TimeoutSeconds = max(req.TimeoutSeconds, int32(t.TimeoutSeconds))
		}
		req.InService = func(ctx context.Context) error { return p.refuseDisabled(ctx, dep) }
		if len(tasks) > 0 {
			req.Tasks = func(ctx context.Context, endpoint, url string) error {
				return p.Tasks.RunDeploy(ctx, dep, tasks, endpoint, url, logBuf)
			}
		}
		switch {
		case dep.Target == models.TargetPreview:
			preview, err := p.Store.GetPreview(deployCtx, dep.ProjectID, dep.Branch)
			if err != nil {
				return nil, fmt.Errorf("load preview of %s: %w", dep.Branch, err)
			}
			req.Label, req.Endpoint = preview.Label, preview.Endpoint
		case dep.Live():
			req.FirstLive, err = p.firstLive(deployCtx, dep)
			if err != nil {
				return nil, err
			}
		}
		res, err := p.Releaser.Deploy(deployCtx, req, logBuf)
		if err == nil && dep.Target == models.TargetPreview {
			if err := p.Store.SetPreviewDeployment(deployCtx, dep.ProjectID, dep.Branch, dep.ID, dep.CommitSHA, res.URL, art.Database); err != nil {
				log.Printf("[builder] record preview of %s: %v", dep.ID, err)
			}
		}
		return res, err
	}()
	if err != nil {
		switch {
		case errors.Is(deployCtx.Err(), context.DeadlineExceeded):
			err = fmt.Errorf("deploy timed out after %s: %w", limit, err)
		case ctx.Err() != nil:
			err = errors.New("deploy cancelled: the control plane is shutting down")
		case art.Reused && art.RevisionID == "":
			err = fmt.Errorf("%w (the rollback reused the bundle of %s; if it is no longer stored, deploy commit %s with app2it deploy)",
				err, dep.SourceDeploymentID, shortSHA(dep.CommitSHA))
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
	if outcome.Status == models.StatusReady && dep.Live() && p.JobKeys != nil {
		p.registerJobs(saveCtx, dep.ProjectID, art.Plan.Jobs)
	}
	log.Printf("[builder] %s %s", dep.ID, strings.ToLower(string(outcome.Status)))
	p.event(dep.ID)
}

// deployTasks are the tasks to run on a release before it goes live. A
// rollback runs none, because the database has already moved forward, and a
// promoted release ran its own when it was deployed.
func (p *Pool) deployTasks(dep *models.Deployment, art *Artifact, logw io.Writer) []models.Task {
	var tasks []models.Task
	for _, t := range art.Plan.Tasks {
		if t.Trigger == models.TaskTriggerDeploy {
			tasks = append(tasks, t)
		}
	}
	switch {
	case len(tasks) == 0:
		return nil
	case dep.Trigger == models.TriggerRollback, dep.Trigger == models.TriggerPromote:
		fmt.Fprintf(logw, "# a %s doesn't run deploy tasks\n", dep.Trigger)
		return nil
	case dep.Target == models.TargetPreview && art.Database != models.PreviewDatabaseOwn:
		fmt.Fprintln(logw, "# not running deploy tasks: they run only on previews with their own database")
		return nil
	}
	return tasks
}

// registerJobs makes the live release's jobs the project's schedule.
func (p *Pool) registerJobs(ctx context.Context, projectID string, planned []models.Job) {
	now := time.Now()
	scheduled := make([]models.Job, 0, len(planned))
	for _, j := range planned {
		j.NextRun = jobs.Next(j.Schedule, now)
		if j.NextRun.IsZero() {
			continue
		}
		scheduled = append(scheduled, j)
	}
	if err := p.Store.SetJobs(ctx, projectID, scheduled); err != nil {
		log.Printf("[builder] register jobs of %s: %v", projectID, err)
	}
}

// event reports a deployment's stored state to Events.
func (p *Pool) event(id string) {
	if p.Events == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if dep, err := p.Store.GetDeploymentByID(ctx, id); err == nil {
		p.Events(dep)
	}
}

// Artifact is a built, stored bundle.
type Artifact struct {
	Key     string
	Version string // S3 object version; "" for unversioned stores
	Plan    *Plan
	Env     map[string]string // project environment variables, for the release
	Reused  bool              // an earlier deployment's bundle (rollback), not a new build
	// RevisionID is set for a promote: the existing revision to move live.
	RevisionID string
	// Database is which database the release uses, as in models.Preview.
	Database string
}

// firstLive reports whether no live release precedes dep, so a failed switch
// has nothing to restore.
func (p *Pool) firstLive(ctx context.Context, dep *models.Deployment) (bool, error) {
	deps, err := p.Store.ListDeploymentsByProject(ctx, dep.ProjectID)
	if err != nil {
		return false, fmt.Errorf("list deployments: %w", err)
	}
	for _, d := range deps {
		if d.ID != dep.ID && d.Live() && d.Status == models.StatusReady {
			return false, nil
		}
	}
	return true, nil
}

// reuse prepares a rollback: the source deployment's bundle released with the
// project's current environment. It returns nil and no error when the source
// predates recorded entry files, so the caller rebuilds the commit instead.
func (p *Pool) reuse(ctx context.Context, dep *models.Deployment, logw io.Writer) (*Artifact, error) {
	source, err := p.Store.GetDeploymentByID(ctx, dep.SourceDeploymentID)
	if err != nil {
		return nil, fmt.Errorf("load rollback source %s: %w", dep.SourceDeploymentID, err)
	}
	if source.ProjectID != dep.ProjectID || source.S3ArtifactKey == "" {
		return nil, fmt.Errorf("deployment %s has no bundle in this project to roll back to", source.ID)
	}
	if dep.Trigger == models.TriggerPromote {
		if source.RevisionID == "" || source.Target != models.TargetNext {
			return nil, fmt.Errorf("deployment %s is not a release awaiting promote", source.ID)
		}
		fmt.Fprintf(logw, "# promoting %s: moving its revision %s live (no build)\n", source.ID, source.RevisionID)
		return &Artifact{Key: source.S3ArtifactKey, Version: source.ArtifactVersion, Plan: &Plan{Entry: source.Entry, LambdaRuntime: source.Runtime, Jobs: source.Jobs, Tasks: source.DeclaredTasks},
			Reused: true, RevisionID: source.RevisionID}, nil
	}
	if source.Entry == "" {
		fmt.Fprintf(logw, "# %s was built before app2it recorded entry files; rebuilding commit %s instead\n", source.ID, shortSHA(dep.CommitSHA))
		return nil, nil
	}
	fmt.Fprintf(logw, "# rolling back to %s: reusing its bundle %s (no build)\n", source.ID, source.S3ArtifactKey)
	vars, err := p.Store.GetEnvVarsByProject(ctx, dep.ProjectID)
	if err != nil {
		return nil, fmt.Errorf("load environment variables: %w", err)
	}
	db, err := p.releaseDatabase(ctx, dep, false)
	if err != nil {
		return nil, err
	}
	env, err := p.releaseEnv(ctx, dep, db, source.Runtime, vars, logw)
	if err != nil {
		return nil, err
	}
	return &Artifact{Key: source.S3ArtifactKey, Version: source.ArtifactVersion, Plan: &Plan{Entry: source.Entry, LambdaRuntime: source.Runtime, Jobs: source.Jobs, Tasks: source.DeclaredTasks}, Env: env, Reused: true}, nil
}

// usesOwnDatabase reports whether dep is a branch preview that gets a
// database of its own: the default for a project with an app2it database.
func usesOwnDatabase(dep *models.Deployment, project *models.Project, plan *Plan) bool {
	return dep.Target == models.TargetPreview && !plan.SharedPreviews && plan.StaticDir == "" &&
		(plan.Database || project.DatabaseEnabled)
}

// ensurePreviewDatabase creates the preview's own database on its first build.
func (p *Pool) ensurePreviewDatabase(ctx context.Context, dep *models.Deployment, vars []*models.EnvVar, logw io.Writer) error {
	if p.Databases == nil {
		return errors.New("the project uses a database, but this app2it server has no database provisioner configured")
	}
	for _, v := range vars {
		if v.Key == dbprov.EnvKey {
			return dbprov.ErrEnvConflict
		}
	}
	// An overridden deployment can be older than its preview's removal. Nothing
	// would remove a database made now.
	if _, err := p.Store.GetPreview(ctx, dep.ProjectID, dep.Branch); err != nil {
		return fmt.Errorf("load preview of %s: %w", dep.Branch, err)
	}
	db, created, err := dbprov.EnsurePreview(ctx, p.Store, p.Databases, dep.ProjectID, dep.Branch)
	if err != nil {
		return err
	}
	if created {
		fmt.Fprintf(logw, "# created database %s for this preview. It is empty: create its tables with a deploy task (https://app2it.com/docs/users/deploy-tasks/) or when the app starts\n", db.DBName)
	}
	return nil
}

// releaseDatabase is the database a release uses: the preview's own, the
// project's, or nil.
func (p *Pool) releaseDatabase(ctx context.Context, dep *models.Deployment, own bool) (*models.DatabaseResource, error) {
	if own {
		db, err := p.Store.GetPreviewDatabase(ctx, dep.ProjectID, dep.Branch)
		if err != nil {
			return nil, fmt.Errorf("load the preview's database: %w", err)
		}
		return db, nil
	}
	db, err := p.Store.GetDatabaseResourceByProject(ctx, dep.ProjectID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load database: %w", err)
	}
	return db, nil
}

func databaseKind(db *models.DatabaseResource) string {
	switch {
	case db == nil:
		return ""
	case db.Branch != "":
		return models.PreviewDatabaseOwn
	}
	return models.PreviewDatabaseProduction
}

// PreviewEnv tells a branch preview's release which branch it is. Live
// releases don't have it, so an app can load sample data only in a preview.
const PreviewEnv = "APP2IT_PREVIEW"

// releaseEnv is the environment a release runs with: the project's variables
// plus DATABASE_URL and, with a CA bundle configured, the variables that
// point common clients at it. The release (not the build) gets DATABASE_URL:
// build containers can't reach the database's VPC in production.
func (p *Pool) releaseEnv(ctx context.Context, dep *models.Deployment, db *models.DatabaseResource, runtime string, vars []*models.EnvVar, logw io.Writer) (map[string]string, error) {
	vals := make(map[string]string, len(vars)+5)
	for _, v := range vars {
		if v.ForApp() {
			vals[v.Key] = v.Value
		}
	}
	if p.JobKeys != nil {
		secret, err := p.JobKeys.ProjectSecret(ctx, dep.ProjectID)
		if err != nil {
			return nil, err
		}
		vals[jobs.SecretEnv] = secret // set after project variables: not overridable
	}
	if dep.Target == models.TargetPreview {
		vals[PreviewEnv] = dep.Branch
	}
	if db == nil {
		return vals, nil
	}
	vals[dbprov.EnvKey] = db.ConnectionURL
	fmt.Fprintf(logw, "# %s will be set for database %s\n", dbprov.EnvKey, db.DBName)
	if dep.Target == models.TargetPreview && db.Branch == "" {
		fmt.Fprintln(logw, "# warning: this preview uses the production database")
	}
	if len(p.DatabaseCA) > 0 {
		// Point common clients at it unless the project chose its own.
		for _, k := range []string{"NODE_EXTRA_CA_CERTS", "PGSSLROOTCERT"} {
			if k == "NODE_EXTRA_CA_CERTS" && IsPython(runtime) {
				continue
			}
			if _, set := vals[k]; !set {
				vals[k] = ReleaseRoot + "/" + DatabaseCAPath
			}
		}
	}
	return vals, nil
}

// errChecksFailed marks a build stopped by a deploy check.
var errChecksFailed = errors.New("deploy checks failed")

// applyChecks logs an outcome and decides whether it stops the deployment. An
// admin's override downgrades blocks to warnings for this one deployment.
func (p *Pool) applyChecks(ctx context.Context, dep *models.Deployment, o checks.Outcome, logw io.Writer, results *[]models.CheckResult) error {
	overridden := false
	if dep.ChecksOverride != "" {
		for i := range o.Results {
			if o.Results[i].Result == models.CheckBlocked {
				o.Results[i].Result = models.CheckFailed
				overridden = true
			}
		}
	}
	*results = o.Results
	for _, line := range o.Lines() {
		fmt.Fprintln(logw, line)
	}
	if overridden {
		fmt.Fprintf(logw, "# checks overridden by a platform admin: %s\n", dep.ChecksOverride)
	}
	if o.Blocked() {
		return fmt.Errorf("%w: %s", errChecksFailed, strings.TrimPrefix(o.Summary(), "deploy checks failed: "))
	}
	return nil
}

// runMetadataChecks runs the checks that need no source.
func (p *Pool) runMetadataChecks(ctx context.Context, dep *models.Deployment, logw io.Writer, results *[]models.CheckResult) error {
	if p.Checks == nil {
		return nil
	}
	project, err := p.Store.GetProjectByID(ctx, dep.ProjectID)
	if err != nil {
		return fmt.Errorf("load project: %w", err)
	}
	return p.applyChecks(ctx, dep, p.Checks.RunMetadata(ctx, project, dep), logw, results)
}

// auditChecks records which checks failed, by name and location only.
func (p *Pool) auditChecks(ctx context.Context, dep *models.Deployment, action string, results []models.CheckResult) {
	var failed []string
	for _, r := range results {
		if r.Result == models.CheckBlocked {
			failed = append(failed, r.Check)
		}
	}
	ev := &models.AuditEvent{ID: ids.New("aud"), ActorID: "app2it", Action: action, TargetType: "project", TargetID: dep.ProjectID,
		Detail: map[string]string{"deployment": dep.ID, "commit": dep.CommitSHA, "checks": strings.Join(failed, ",")}}
	if err := p.Store.AppendAuditEvent(ctx, ev); err != nil {
		log.Printf("[builder] ERROR: audit %s of %s: %v", action, dep.ID, err)
	}
}

// requireSecrets fails when the build wouldn't get a variable that app2it.toml
// says it needs.
func requireSecrets(project *models.Project, names []string, vars []*models.EnvVar) error {
	byKey := make(map[string]*models.EnvVar, len(vars))
	for _, v := range vars {
		byKey[v.Key] = v
	}
	for _, name := range names {
		v := byKey[name]
		if v == nil {
			return fmt.Errorf("%s says the build needs %s, and it isn't set. Run: app2it env set --secret --for build %s --project %s", ManifestFile, name, name, project.Slug)
		}
		if !v.ForBuild() {
			return fmt.Errorf("%s says the build needs %s, which is set for the running app only. Run: app2it env set --for both %s --project %s", ManifestFile, name, name, project.Slug)
		}
	}
	return nil
}

func (p *Pool) runBuild(ctx context.Context, dep *models.Deployment, logw io.Writer, results *[]models.CheckResult) (*Artifact, error) {
	project, err := p.Store.GetProjectByID(ctx, dep.ProjectID)
	if err != nil {
		return nil, fmt.Errorf("load project: %w", err)
	}
	vars, err := p.Store.GetEnvVarsByProject(ctx, project.ID)
	if err != nil {
		return nil, fmt.Errorf("load environment variables: %w", err)
	}

	dir, err := os.MkdirTemp(p.WorkDir, "app2it-build-"+dep.ID+"-")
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
	// Before anything from the repository is read for the build or run: a
	// failure costs seconds, and no app code has executed.
	if p.Checks != nil {
		packages := sourcePackages(src, project.RootDir)
		if err := p.applyChecks(ctx, dep, p.Checks.Run(ctx, project, dep, src, packages), logw, results); err != nil {
			return nil, err
		}
	}
	app, err := appDir(src, project.RootDir)
	if err != nil {
		return nil, err
	}
	if app != src {
		fmt.Fprintf(logw, "# building from %s/\n", project.RootDir)
	}

	plan, err := Detect(app)
	if err != nil {
		return nil, err
	}
	if previewRuntimes[plan.LambdaRuntime] {
		if !p.AllowPreviewRuntimes {
			return nil, fmt.Errorf("%w: this is a %s app, and AWS still calls its %s runtime a preview, not for production. An administrator can allow preview runtimes on this installation (configure.sh --preview-runtimes allow)", ErrUnsupported, plan.Runtime, plan.LambdaRuntime)
		}
		plan.Warnings = append(plan.Warnings, fmt.Sprintf("AWS calls the %s runtime a preview: it has no support or uptime commitment and can change", plan.LambdaRuntime))
	}
	fmt.Fprintf(logw, "# detected %s app (%s); entry file: %s; runtime: %s\n", plan.Runtime, plan.PackageManager, plan.Entry, plan.LambdaRuntime)
	if err := requireSecrets(project, plan.Secrets, vars); err != nil {
		return nil, err
	}
	if len(plan.Tasks) > 0 && p.Tasks == nil {
		return nil, errors.New("app2it.toml declares tasks, but this app2it server doesn't run them")
	}
	if plan.Database {
		if p.Databases == nil {
			return nil, errors.New("app2it.toml enables a database, but this app2it server has no database provisioner configured")
		}
	}
	ownDatabase := usesOwnDatabase(dep, project, plan)
	switch {
	case ownDatabase:
		if err := p.ensurePreviewDatabase(ctx, dep, vars, logw); err != nil {
			return nil, err
		}
	case plan.Database:
		db, created, err := dbprov.Ensure(ctx, p.Store, p.Databases, project)
		if err != nil {
			return nil, err
		}
		if created {
			fmt.Fprintf(logw, "# provisioned database %s (from [database] enabled in app2it.toml)\n", db.DBName)
		}
	}
	for _, w := range plan.Warnings {
		fmt.Fprintf(logw, "# warning: %s\n", w)
	}

	var env, secrets, buildOnly, withheld []string
	for _, v := range vars {
		if !v.ForBuild() {
			if v.IsSecret {
				withheld = append(withheld, v.Key)
			}
			continue
		}
		env = append(env, v.Key+"="+v.Value)
		if v.IsSecret {
			secrets = append(secrets, v.Key)
			if !v.ForApp() {
				buildOnly = append(buildOnly, v.Key)
			}
		}
	}
	if len(withheld) > 0 && len(plan.Steps) > 0 {
		fmt.Fprintf(logw, "# secrets the build doesn't get: %s. If it needs one, run app2it env set --for both and its name\n", strings.Join(withheld, ", "))
	}
	buildCtx, stopBuild := context.WithCancelCause(ctx)
	watched := make(chan struct{})
	if p.MaxWorkspaceBytes > 0 {
		go func() {
			defer close(watched)
			watchWorkspace(buildCtx, app, p.MaxWorkspaceBytes, workspaceCheckInterval, stopBuild)
		}()
	} else {
		close(watched)
	}
	if len(plan.Steps) == 0 {
		// A plain static site: nothing to install or build, so no sandbox.
		fmt.Fprintf(logw, "# nothing to build\n")
	} else {
		mask := newSecretMask(logw, env, secrets)
		err = p.Executor.Run(buildCtx, BuildSpec{ProjectID: project.ID, DeploymentID: dep.ID, Runtime: plan.LambdaRuntime, Dir: app, Steps: plan.Steps, Env: env, Secrets: secrets}, mask)
		mask.Flush()
	}
	cause := context.Cause(buildCtx)
	stopBuild(nil)
	<-watched
	if errors.Is(cause, errWorkspaceTooLarge) {
		return nil, fmt.Errorf("%w (limit %d MiB)", errWorkspaceTooLarge, p.MaxWorkspaceBytes>>20)
	}
	if err != nil {
		return nil, err
	}
	if plan.PackageManager == "pnpm" {
		if err := removePnpmStore(app); err != nil {
			return nil, err
		}
	}
	if err := PrepareRuntime(app, plan); err != nil {
		return nil, err
	}
	if err := CheckEntry(app, plan); err != nil {
		return nil, err
	}

	if err := writeManifest(app, plan); err != nil {
		return nil, err
	}
	db, err := p.releaseDatabase(ctx, dep, ownDatabase)
	if err != nil {
		return nil, err
	}
	vals, err := p.releaseEnv(ctx, dep, db, plan.LambdaRuntime, vars, logw)
	if err != nil {
		return nil, err
	}
	if db != nil && len(p.DatabaseCA) > 0 {
		if err := writeBuildFile(app, DatabaseCAPath, p.DatabaseCA); err != nil {
			return nil, err
		}
	}

	if err := checkRelease(app, env, buildOnly); err != nil {
		return nil, err
	}

	key := fmt.Sprintf("%s/%s.zip", project.ID, dep.ID)
	fmt.Fprintf(logw, "\n# packaging and uploading %s\n", key)
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(WriteZip(app, pw)) }()
	version, err := p.Artifacts.Put(ctx, key, pr)
	pr.CloseWithError(err) // unblock the zip writer if the upload stopped early
	if err != nil {
		return nil, fmt.Errorf("upload artifact: %w", err)
	}
	return &Artifact{Key: key, Version: version, Plan: plan, Env: vals, Database: databaseKind(db)}, nil
}

// sourcePackages is what the app in src installs, or nil when the source has a
// problem that Detect reports, with a better message, right after the checks.
func sourcePackages(src, rootDir string) *checks.Packages {
	app, err := appDir(src, rootDir)
	if err != nil {
		return nil
	}
	packages, err := Packages(app)
	if err != nil {
		return nil
	}
	if packages.File != "" {
		packages.File = path.Join(rootDir, packages.File)
	}
	return packages
}

// CommitPackages is what the app in a commit installs. It unpacks the source
// into a temporary directory in workDir and runs nothing.
func CommitPackages(ctx context.Context, source Source, workDir, slug, sha, rootDir string) (*checks.Packages, error) {
	src, err := os.MkdirTemp(workDir, "app2it-packages-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(src)
	archive, err := source.Archive(ctx, slug, sha)
	if err != nil {
		return nil, fmt.Errorf("fetch source: %w", err)
	}
	defer archive.Close()
	if err := ExtractTar(archive, src); err != nil {
		return nil, err
	}
	packages := sourcePackages(src, rootDir)
	if packages == nil {
		return nil, errors.New("the app's files can't be read as when it was deployed")
	}
	return packages, nil
}

// appDir is the directory inside the extracted source that a project builds
// from (its RootDir). Every segment must be a real directory, never a
// symlink, so a repository cannot point the build outside its source.
func appDir(src, rootDir string) (string, error) {
	if rootDir == "" {
		return src, nil
	}
	dir := src
	for _, seg := range strings.Split(rootDir, "/") {
		dir = filepath.Join(dir, seg)
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() {
			return "", fmt.Errorf("the project builds from %s/, which is not a directory in this commit", rootDir)
		}
	}
	return dir, nil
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
	clock     func() time.Time // if set, each line starts with its time
	midLine   bool             // the last write didn't end its line
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := p
	if t.clock != nil {
		out = t.stamp(p)
	}
	if t.output != nil {
		t.output(out)
	}
	t.buf = append(t.buf, out...)
	if len(t.buf) > t.max {
		t.buf = append(t.buf[:0], t.buf[len(t.buf)-t.max:]...)
		t.truncated = true
	}
	return len(p), nil
}

// stamp puts the time before each line that starts in p, except empty ones.
func (t *tailBuffer) stamp(p []byte) []byte {
	prefix := t.clock().UTC().Format(logger.StampLayout) + " "
	out := make([]byte, 0, len(p)+len(prefix))
	for line := range bytes.Lines(p) {
		if !t.midLine && line[0] != '\n' {
			out = append(out, prefix...)
		}
		out = append(out, line...)
		t.midLine = line[len(line)-1] != '\n'
	}
	return out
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

// Activity reports when a worker last polled the queue and how many builds
// are running, for platform health.
func (p *Pool) Activity() (last time.Time, busy int) {
	if n := p.lastPoll.Load(); n != 0 {
		last = time.Unix(0, n).UTC()
	}
	return last, int(p.busy.Load())
}

// IdleLimit is how long workers may go without polling before the build
// executor counts as stopped: two poll intervals plus a margin.
func (p *Pool) IdleLimit() time.Duration {
	interval := p.PollInterval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	return 2*interval + 10*time.Second
}
