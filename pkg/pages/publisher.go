package pages

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/app2it/app2it/internal/ids"
	"github.com/app2it/app2it/pkg/checks"
	"github.com/app2it/app2it/pkg/models"
)

// MaxBytes is the largest page, the most that CloudFront compresses.
const MaxBytes = 10_000_000

// scansAtOnce bounds how many pages are read into memory and checked at a time,
// so that many uploads can't exhaust a small server.
const scansAtOnce = 2

// Store is what publishing reads and records.
type Store interface {
	CreateDeployment(ctx context.Context, d *models.Deployment) error
	UpdateDeploymentStatus(ctx context.Context, id string, status models.DeploymentStatus, errMsg string) error
	ListDeploymentsByProject(ctx context.Context, projectID string) ([]*models.Deployment, error)
	ListProjects(ctx context.Context) ([]*models.Project, error)
	GetProjectByID(ctx context.Context, id string) (*models.Project, error)
}

// Routes makes a page's address serve it. The router implements it, and
// retries a publication that failed.
type Routes interface {
	PublishPage(ctx context.Context, p *models.Project) error
	HostURL(slug string) string
}

// Checker runs the deploy checks that apply to a page.
type Checker interface {
	Secrets(ctx context.Context, dir string) checks.Outcome
	RunMetadata(ctx context.Context, p *models.Project, d *models.Deployment) checks.Outcome
}

// Publisher publishes pages and restores earlier versions. One control plane
// runs at a time, so its locks are enough to keep two updates apart.
type Publisher struct {
	Store   Store
	Storage Storage
	Routes  Routes
	Checks  Checker
	// WorkDir holds uploads being checked; "" is the system's.
	WorkDir string

	once  sync.Once
	scans chan struct{}

	mu    sync.Mutex
	locks map[string]*pageLock
}

type pageLock struct {
	sync.Mutex
	users int
}

// ErrDeleted is a change to a page that was deleted meanwhile.
var ErrDeleted = errors.New("the page was deleted")

// InvalidError is a file that can't be published as a page.
type InvalidError struct{ Reason string }

func (e *InvalidError) Error() string { return e.Reason }

// BlockedError is a page that a deploy check stopped.
type BlockedError struct{ Outcome checks.Outcome }

func (e *BlockedError) Error() string { return e.Outcome.Summary() }

// Page is a file that passed the checks of its content. Close it.
type Page struct {
	dir     string
	sum     string
	results []models.CheckResult
}

// Close removes the page's temporary copy.
func (p *Page) Close() error { return os.RemoveAll(p.dir) }

func (p *Page) file() string { return filepath.Join(p.dir, "page.html") }

// Prepare saves an uploaded page and runs the checks that need no project, so
// that a refused file never creates one. The page stays on disk, not in memory.
func (p *Publisher) Prepare(ctx context.Context, upload io.Reader) (*Page, error) {
	dir, err := os.MkdirTemp(p.WorkDir, "app2it-page-")
	if err != nil {
		return nil, fmt.Errorf("save page: %w", err)
	}
	page := &Page{dir: dir}
	if err := p.prepare(ctx, upload, page); err != nil {
		_ = page.Close()
		return nil, err
	}
	return page, nil
}

func (p *Publisher) prepare(ctx context.Context, upload io.Reader, page *Page) error {
	file, err := os.OpenFile(page.file(), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("save page: %w", err)
	}
	sum := sha256.New()
	_, err = io.Copy(io.MultiWriter(file, sum), io.LimitReader(upload, MaxBytes+1))
	if err := errors.Join(err, file.Close()); err != nil {
		return fmt.Errorf("save page: %w", err)
	}
	page.sum = hex.EncodeToString(sum.Sum(nil))

	p.once.Do(func() { p.scans = make(chan struct{}, scansAtOnce) })
	select {
	case p.scans <- struct{}{}:
		defer func() { <-p.scans }()
	case <-ctx.Done():
		return ctx.Err()
	}
	body, err := os.ReadFile(page.file())
	if err != nil {
		return fmt.Errorf("check page: %w", err)
	}
	if err := validate(body); err != nil {
		return err
	}
	outcome := p.Checks.Secrets(ctx, page.dir)
	if outcome.Blocked() {
		return &BlockedError{outcome}
	}
	page.results = outcome.Results
	return nil
}

func validate(body []byte) error {
	switch {
	case len(body) > MaxBytes:
		return &InvalidError{fmt.Sprintf("the page is larger than %d MB, the limit", MaxBytes/1_000_000)}
	case !utf8.Valid(body) || bytes.IndexByte(body, 0) >= 0:
		return &InvalidError{"the file isn't UTF-8 text; publish an HTML file"}
	}
	if start := bytes.TrimSpace(bytes.TrimPrefix(body, []byte("\ufeff"))); len(start) == 0 || start[0] != '<' {
		return &InvalidError{"the file doesn't look like HTML: it should start with a tag, such as <!doctype html>"}
	}
	return nil
}

// Publish makes page the project's live version.
func (p *Publisher) Publish(ctx context.Context, project *models.Project, page *Page, by string) (*models.Deployment, error) {
	defer p.lock(project.ID)()
	dep := &models.Deployment{ID: ids.New("dep"), ProjectID: project.ID, CommitSHA: page.sum, Trigger: models.TriggerPublish, TriggeredBy: by}
	outcome := p.Checks.RunMetadata(ctx, project, dep)
	if outcome.Blocked() {
		return nil, &BlockedError{outcome}
	}
	dep.Checks = append(append([]models.CheckResult{}, page.results...), outcome.Results...)
	dep.S3ArtifactKey = VersionKey(project.ID, dep.ID)
	file, err := os.Open(page.file())
	if err != nil {
		return nil, fmt.Errorf("read page: %w", err)
	}
	defer file.Close()
	if err := p.Storage.PutVersion(ctx, dep.S3ArtifactKey, file); err != nil {
		return nil, err
	}
	return dep, p.release(ctx, project.ID, dep)
}

// Restore makes an earlier version live again, as a new deployment.
func (p *Publisher) Restore(ctx context.Context, project *models.Project, target *models.Deployment, by string) (*models.Deployment, error) {
	defer p.lock(project.ID)()
	dep := &models.Deployment{ID: ids.New("dep"), ProjectID: project.ID, CommitSHA: target.CommitSHA, Trigger: models.TriggerRollback, TriggeredBy: by,
		SourceDeploymentID: target.ID, S3ArtifactKey: target.S3ArtifactKey}
	return dep, p.release(ctx, project.ID, dep)
}

// release records dep and then makes its version live. The record comes first
// because it decides what is live: Reconcile finishes a release that a crash
// cut short, and a failed copy is recorded as failed. The caller holds the
// page's lock.
func (p *Publisher) release(ctx context.Context, projectID string, dep *models.Deployment) error {
	// A caller who hangs up must not leave it half done.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	// The caller read the project before waiting for the lock.
	project, err := p.Store.GetProjectByID(ctx, projectID)
	if err != nil {
		return fmt.Errorf("load page: %w", err)
	}
	if project.DeletedAt != nil {
		return ErrDeleted
	}
	now := time.Now().UTC()
	dep.Status, dep.DeployedURL, dep.StartedAt, dep.CompletedAt = models.StatusReady, p.Routes.HostURL(project.Slug), &now, &now
	if err := p.Store.CreateDeployment(ctx, dep); err != nil {
		return fmt.Errorf("record page version: %w", err)
	}
	if err := p.Storage.SetLive(ctx, projectID, dep.S3ArtifactKey); err != nil {
		dep.Status = models.StatusFailed
		failCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if e := p.Store.UpdateDeploymentStatus(failCtx, dep.ID, models.StatusFailed, "the page could not be made live"); e != nil {
			log.Printf("[pages] record the failure of %s: %v", dep.ID, e)
		}
		return err
	}
	if err := p.Routes.PublishPage(ctx, project); err != nil {
		log.Printf("[pages] publish the address of %s, which will be retried: %v", project.Slug, err)
	}
	return nil
}

// Reconcile makes every page serve its recorded version. Run it at startup: a
// crash can leave a version recorded but not live, and a restored database can
// name an earlier version than the one that is live.
func (p *Publisher) Reconcile(ctx context.Context) error {
	projects, err := p.Store.ListProjects(ctx)
	if err != nil {
		return fmt.Errorf("list pages: %w", err)
	}
	var errs []error
	for _, project := range projects {
		if !project.IsPage() {
			continue
		}
		if err := p.reconcile(ctx, project.ID); err != nil {
			errs = append(errs, fmt.Errorf("page %s: %w", project.Slug, err))
		}
	}
	return errors.Join(errs...)
}

func (p *Publisher) reconcile(ctx context.Context, projectID string) error {
	defer p.lock(projectID)()
	deps, err := p.Store.ListDeploymentsByProject(ctx, projectID)
	if err != nil {
		return err
	}
	want := Live(deps)
	if want == nil {
		return nil
	}
	have, err := p.Storage.LiveVersion(ctx, projectID)
	if err != nil || have == want.S3ArtifactKey {
		return err
	}
	log.Printf("[pages] %s should serve %s; correcting it", projectID, want.S3ArtifactKey)
	return p.Storage.SetLive(ctx, projectID, want.S3ArtifactKey)
}

// Live is the deployment a page serves, from its deployments newest first, or
// nil if it was never published.
func Live(deps []*models.Deployment) *models.Deployment {
	for _, d := range deps {
		if d.Status == models.StatusReady {
			return d
		}
	}
	return nil
}

// lock serializes changes to one page. Call the result to unlock.
func (p *Publisher) lock(projectID string) func() {
	p.mu.Lock()
	if p.locks == nil {
		p.locks = map[string]*pageLock{}
	}
	l := p.locks[projectID]
	if l == nil {
		l = &pageLock{}
		p.locks[projectID] = l
	}
	l.users++
	p.mu.Unlock()
	l.Lock()
	return func() {
		l.Unlock()
		p.mu.Lock()
		defer p.mu.Unlock()
		if l.users--; l.users == 0 {
			delete(p.locks, projectID)
		}
	}
}
