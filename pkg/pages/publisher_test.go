package pages

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"

	"github.com/app2it/app2it/pkg/checks"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

var ctx = context.Background()

type fakeRoutes struct {
	calls atomic.Int32
	err   error
}

func (f *fakeRoutes) PublishPage(context.Context, *models.Project) error {
	f.calls.Add(1)
	return f.err
}
func (f *fakeRoutes) HostURL(slug string) string { return "https://" + slug + ".example.test" }

// failing is a Dir whose SetLive can be made to fail, as if S3 was down.
type failing struct {
	Dir
	fail bool
}

func (f *failing) SetLive(ctx context.Context, projectID, key string) error {
	if f.fail {
		return errors.New("S3 is down")
	}
	return f.Dir.SetLive(ctx, projectID, key)
}

type scanner struct{}

func (scanner) Scan(_ context.Context, dir string) ([]models.CheckFinding, error) {
	raw, err := os.ReadFile(dir + "/page.html")
	if err != nil {
		return nil, err
	}
	if strings.Contains(string(raw), "SECRET") {
		return []models.CheckFinding{{File: "page.html", Line: 1, Rule: "test-key"}}, nil
	}
	return nil, nil
}

func newPublisher(t *testing.T) (*Publisher, *store.MemStore, *failing, *fakeRoutes, *models.Project) {
	t.Helper()
	st, files, routes := store.NewMemStore(), &failing{Dir: Dir{Path: t.TempDir()}}, &fakeRoutes{}
	project := &models.Project{ID: "prj_1", Slug: "report", Kind: models.KindPage}
	if err := st.CreateProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	checker := &checks.Checker{Policy: checks.Policy{Secrets: checks.Block, SignIn: checks.Off, Owner: checks.Off}, Scanner: scanner{}, Store: st}
	return &Publisher{WorkDir: t.TempDir(), Store: st, Storage: files, Routes: routes, Checks: checker}, st, files, routes, project
}

func publish(t *testing.T, p *Publisher, project *models.Project, html string) *models.Deployment {
	t.Helper()
	page, err := p.Prepare(ctx, strings.NewReader(html), int64(len(html)))
	if err != nil {
		t.Fatal(err)
	}
	defer page.Close()
	dep, err := p.Publish(ctx, project, page, "usr_1")
	if err != nil {
		t.Fatal(err)
	}
	return dep
}

func wantLive(t *testing.T, files *failing, want string) {
	t.Helper()
	got, err := os.ReadFile(files.Path + "/prj_1/live.html")
	if err != nil || string(got) != want {
		t.Fatalf("live page = %q, %v; want %q", got, err, want)
	}
}

func TestPublishAndRestore(t *testing.T) {
	p, st, files, routes, project := newPublisher(t)
	first := publish(t, p, project, "<h1>one</h1>")
	publish(t, p, project, "<h1>two</h1>")
	wantLive(t, files, "<h1>two</h1>")
	if first.DeployedURL != "https://report.example.test" || first.Status != models.StatusReady || routes.calls.Load() != 2 {
		t.Fatalf("deployment = %+v, %d route updates", first, routes.calls.Load())
	}
	restored, err := p.Restore(ctx, project, first, "usr_1")
	if err != nil {
		t.Fatal(err)
	}
	wantLive(t, files, "<h1>one</h1>")
	deps, _ := st.ListDeploymentsByProject(ctx, project.ID)
	if len(deps) != 3 || Live(deps).ID != restored.ID || restored.SourceDeploymentID != first.ID || restored.Trigger != models.TriggerRollback {
		t.Fatalf("after a restore: %d deployments, live %+v", len(deps), Live(deps))
	}
}

func TestPrepareRefuses(t *testing.T) {
	p, _, _, _, _ := newPublisher(t)
	for name, body := range map[string]string{
		"empty": "", "text": "hello", "binary": "<\x00>", "latin-1": "<p>caf\xe9</p>",
		"too large": "<" + strings.Repeat("a", MaxBytes),
	} {
		var invalid *InvalidError
		if _, err := p.Prepare(ctx, strings.NewReader(body), -1); !errors.As(err, &invalid) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	var blocked *BlockedError
	if _, err := p.Prepare(ctx, strings.NewReader("<p>SECRET</p>"), -1); !errors.As(err, &blocked) || !strings.Contains(blocked.Outcome.Results[0].Message, "Remove it from the page") {
		t.Errorf("secret: err = %v", err)
	}
	for name, body := range map[string]string{"byte order mark": "\ufeff\n<!doctype html>", "exact limit": "<" + strings.Repeat("a", MaxBytes-1)} {
		page, err := p.Prepare(ctx, strings.NewReader(body), -1)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		page.Close()
	}
	if left, _ := os.ReadDir(p.WorkDir); len(left) != 0 {
		t.Errorf("%d temporary files were left", len(left))
	}
}

func TestFailedCopyKeepsTheLivePage(t *testing.T) {
	p, st, files, _, project := newPublisher(t)
	first := publish(t, p, project, "<h1>one</h1>")
	files.fail = true
	page, err := p.Prepare(ctx, strings.NewReader("<h1>two</h1>"), -1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Publish(ctx, project, page, "usr_1"); err == nil {
		t.Fatal("a failed copy was reported as published")
	}
	files.fail = false
	deps, _ := st.ListDeploymentsByProject(ctx, project.ID)
	if deps[0].Status != models.StatusFailed || Live(deps).ID != first.ID {
		t.Fatalf("deployments = %+v", deps)
	}
	if err := p.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	wantLive(t, files, "<h1>one</h1>")
}

// A crash after the version is recorded but before it is live, and a database
// restored to an earlier version, are both corrected at startup.
func TestReconcileServesTheRecordedVersion(t *testing.T) {
	p, st, files, _, project := newPublisher(t)
	first := publish(t, p, project, "<h1>one</h1>")
	second := &models.Deployment{ID: "dep_crash", ProjectID: project.ID, Trigger: models.TriggerPublish, Status: models.StatusReady, S3ArtifactKey: VersionKey(project.ID, "dep_crash")}
	if err := files.PutVersion(ctx, second.S3ArtifactKey, strings.NewReader("<h1>two</h1>")); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateDeployment(ctx, second); err != nil {
		t.Fatal(err)
	}
	if err := p.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	wantLive(t, files, "<h1>two</h1>")

	if err := st.UpdateDeploymentStatus(ctx, second.ID, models.StatusFailed, "as if the database was restored"); err != nil {
		t.Fatal(err)
	}
	if err := p.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	wantLive(t, files, "<h1>one</h1>")
	if v, _ := files.LiveVersion(ctx, project.ID); v != first.S3ArtifactKey {
		t.Fatalf("live version = %q", v)
	}
}

// An upload that breaks off is recorded, though its request is over.
func TestInterruptedUploadIsRecorded(t *testing.T) {
	p, st, _, _, project := newPublisher(t)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	page, err := p.Prepare(ctx, io.MultiReader(strings.NewReader("<p>"), iotest.ErrReader(io.ErrUnexpectedEOF)), -1)
	if err == nil {
		t.Fatal("half an upload was accepted")
	}
	dep, err := p.Refuse(canceled, project, page, err, "usr_1")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := st.GetDeploymentByID(ctx, dep.ID); err != nil || got.Status != models.StatusFailed || got.ErrorMessage != "the upload was interrupted" || !strings.HasSuffix(got.BuildLog, "# nothing was published\n") {
		t.Fatalf("recorded %+v, %v", got, err)
	}
}

func TestConcurrentPublishesAgreeWithTheRecord(t *testing.T) {
	p, st, files, _, project := newPublisher(t)
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			page, err := p.Prepare(ctx, strings.NewReader(fmt.Sprintf("<h1>%d</h1>", i)), -1)
			if err == nil {
				_, err = p.Publish(ctx, project, page, "usr_1")
				page.Close()
			}
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	deps, _ := st.ListDeploymentsByProject(ctx, project.ID)
	version, err := files.LiveVersion(ctx, project.ID)
	if len(deps) != 20 || err != nil || version != Live(deps).S3ArtifactKey {
		t.Fatalf("%d versions; live is %q (%v), the record says %q", len(deps), version, err, Live(deps).S3ArtifactKey)
	}
	if len(p.locks) != 0 {
		t.Fatalf("%d page locks were kept", len(p.locks))
	}
}

func TestDeletedPageIsNotPublished(t *testing.T) {
	p, st, _, routes, project := newPublisher(t)
	if _, err := st.SoftDeleteProject(ctx, project.ID, "usr_1", "test", true, nil); err != nil {
		t.Fatal(err)
	}
	page, err := p.Prepare(ctx, strings.NewReader("<h1>one</h1>"), -1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Publish(ctx, project, page, "usr_1"); !errors.Is(err, ErrDeleted) || routes.calls.Load() != 0 {
		t.Fatalf("err = %v, %d route updates", err, routes.calls.Load())
	}
	if err := (&Dir{Path: t.TempDir()}).DeleteProject(ctx, "../x"); err == nil {
		t.Fatal("an unsafe project ID was accepted")
	}
}
