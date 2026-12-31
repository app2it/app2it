package jobs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/app2it/app2it/internal/ids"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

const (
	maxTaskOutput   = 2 << 10  // kept of a deploy task's answer
	maxManualOutput = 64 << 10 // kept of the answer to a run by hand
	saveOutputEvery = 10 * time.Second
	doneLine        = "done" // how a task that reports progress says it finished
)

// Tasks runs a release's tasks: signed calls like a job's. Deploy tasks are
// made to the release's private address before visitors reach it, and others
// when someone starts them.
type Tasks struct {
	Store  store.Store
	Keys   *Keys
	HTTP   *http.Client
	Direct Direct // nil calls the release's URL

	mu      sync.Mutex
	running map[string]*activeRun // by taskKey
	wg      sync.WaitGroup
}

type activeRun struct {
	id        string
	projectID string
	out       *output
	cancel    context.CancelCauseFunc // nil for a deploy task
}

// Errors of Start and Cancel.
var (
	ErrTaskBusy       = errors.New("this task is still running")
	ErrNotRunning     = errors.New("this run has already ended")
	ErrNothingLive    = errors.New("nothing is live yet")
	ErrNoTask         = errors.New("no such task")
	ErrSharedDatabase = errors.New("tasks run only on previews with their own database")
	errCancelled      = errors.New("cancelled")
)

// taskKey names what may run only once at a time. The live app and a release
// that waits to go live share a database, so they share a key.
func taskKey(projectID, branch, task string) string {
	return projectID + "\x00" + branch + "\x00" + task
}

func (t *Tasks) claim(key string, run *activeRun) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.running[key] != nil {
		return false
	}
	if t.running == nil {
		t.running = map[string]*activeRun{}
	}
	t.running[key] = run
	return true
}

func (t *Tasks) release(key string) {
	t.mu.Lock()
	delete(t.running, key)
	t.mu.Unlock()
}

// RunDeploy calls tasks in order on the release that endpoint serves at base,
// and stops at the first failure. Each run is recorded, logged and audited.
func (t *Tasks) RunDeploy(ctx context.Context, dep *models.Deployment, tasks []models.Task, endpoint, base string, logw io.Writer) error {
	secret, err := t.Keys.ProjectSecret(ctx, dep.ProjectID)
	if err != nil {
		return err
	}
	branch := ""
	if dep.Target == models.TargetPreview {
		branch = dep.Branch
	}
	for _, task := range tasks {
		if err := t.runDeploy(ctx, dep, task, branch, call{ProjectID: dep.ProjectID, Endpoint: endpoint, Base: base, Secret: secret}, logw); err != nil {
			return err
		}
	}
	return nil
}

func (t *Tasks) runDeploy(ctx context.Context, dep *models.Deployment, task models.Task, branch string, c call, logw io.Writer) error {
	limit := time.Duration(task.TimeoutSeconds) * time.Second
	run := &models.TaskRun{ID: ids.New("trun"), ProjectID: dep.ProjectID, DeploymentID: dep.ID, Task: task.Name,
		Trigger: models.TaskTriggerDeploy, Branch: branch, StartedAt: time.Now()}
	out := &output{max: maxTaskOutput, tail: task.Progress}
	key := taskKey(dep.ProjectID, branch, task.Name)
	if !t.claim(key, &activeRun{id: run.ID, projectID: dep.ProjectID, out: out}) {
		return fmt.Errorf("task %s was started by hand and is still running; deploy again when it has ended", task.Name)
	}
	defer t.release(key)
	fmt.Fprintf(logw, "# running task %s (POST %s, up to %s)\n", task.Name, task.Path, limit)
	if err := t.Store.CreateTaskRun(ctx, run); err != nil {
		return fmt.Errorf("record task %s: %w", task.Name, err)
	}
	if task.Progress {
		out.onText = func(s string) { writeAnswer(logw, s) }
	}
	took := t.make(ctx, run, task, c, out)
	t.finish(ctx, run)
	if run.Error != "" {
		fmt.Fprintf(logw, "# task %s failed after %s: %s\n", task.Name, round(took), run.Error)
	} else {
		fmt.Fprintf(logw, "# task %s succeeded in %s\n", task.Name, round(took))
	}
	if !task.Progress {
		writeAnswer(logw, run.Output)
	}
	if run.Error != "" {
		return fmt.Errorf("task %s failed: %s", task.Name, run.Error)
	}
	return nil
}

// make calls the task and fills in the run's result.
func (t *Tasks) make(ctx context.Context, run *models.TaskRun, task models.Task, c call, out *output) time.Duration {
	limit := time.Duration(task.TimeoutSeconds) * time.Second
	c.Name, c.Path, c.Timeout, c.At = task.Name, task.Path, limit, time.Now()
	status, took, err := send(ctx, t.HTTP, t.Direct, c, out)
	run.HTTPStatus, run.Error = status, taskFailure(ctx, status, took, limit, err)
	if run.Error == "" && task.Progress && out.lastLine() != doneLine {
		// Lambda passes on an answer that broke off as a complete one.
		run.Error = fmt.Sprintf("the answer's last line isn't %q, so the task may have stopped halfway", doneLine)
	}
	run.Output, run.OutputDropped = out.kept()
	if !task.Progress {
		run.Output = strings.TrimSpace(run.Output)
	}
	return took
}

// Declared returns the live release and the tasks it declares.
func (t *Tasks) Declared(ctx context.Context, projectID string) (*models.Deployment, error) {
	dep, err := liveDeployment(ctx, t.Store, projectID)
	if err != nil {
		return nil, err
	}
	if dep == nil {
		return nil, ErrNothingLive
	}
	return dep, nil
}

// Start runs a task on the live app, or on branch's preview, and returns
// without waiting for it. The run doesn't depend on ctx.
func (t *Tasks) Start(ctx context.Context, projectID, name, branch, userID string) (*models.TaskRun, error) {
	var dep *models.Deployment
	var endpoint, base string
	if branch == "" {
		var err error
		if dep, err = t.Declared(ctx, projectID); err != nil {
			return nil, err
		}
		base = dep.DeployedURL
	} else {
		preview, err := t.Store.GetPreview(ctx, projectID, branch)
		if err != nil {
			return nil, err
		}
		if preview.DeploymentID == "" || preview.RemoveRequested {
			return nil, store.ErrNotFound
		}
		if preview.Database != models.PreviewDatabaseOwn {
			return nil, ErrSharedDatabase
		}
		if dep, err = t.Store.GetDeploymentByID(ctx, preview.DeploymentID); err != nil {
			return nil, err
		}
		endpoint, base = preview.Endpoint, preview.URL
	}
	i := slices.IndexFunc(dep.DeclaredTasks, func(d models.Task) bool { return d.Name == name })
	if i < 0 {
		return nil, ErrNoTask
	}
	task := dep.DeclaredTasks[i]
	secret, err := t.Keys.ProjectSecret(ctx, projectID)
	if err != nil {
		return nil, err
	}
	run := &models.TaskRun{ID: ids.New("trun"), ProjectID: projectID, DeploymentID: dep.ID, Task: name,
		Trigger: models.TaskTriggerManual, StartedBy: userID, Branch: branch, StartedAt: time.Now().UTC()}
	runCtx, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	out := &output{max: maxManualOutput, tail: task.Progress}
	active := &activeRun{id: run.ID, projectID: projectID, cancel: cancel}
	if task.Progress {
		active.out = out // otherwise the answer shows when the run ends
	}
	key := taskKey(projectID, branch, name)
	if !t.claim(key, active) {
		cancel(nil)
		return nil, ErrTaskBusy
	}
	if err := t.Store.CreateTaskRun(ctx, run); err != nil {
		t.release(key)
		cancel(nil)
		return nil, err
	}
	started := *run
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		defer cancel(nil)
		defer t.release(key)
		saved := t.saveWhileRunning(runCtx, active)
		took := t.make(runCtx, run, task, call{ProjectID: projectID, Endpoint: endpoint, Base: base, Secret: secret}, out)
		cancel(nil)
		<-saved
		t.finish(runCtx, run)
		log.Printf("[tasks] %s %s by hand: HTTP %d after %s %s", projectID, name, run.HTTPStatus, round(took), run.Error)
	}()
	return &started, nil
}

// saveWhileRunning stores the answer so far now and then, so a restart of the
// control plane keeps most of it. The channel closes when it has stopped.
func (t *Tasks) saveWhileRunning(ctx context.Context, run *activeRun) <-chan struct{} {
	done := make(chan struct{})
	if run.out == nil {
		close(done)
		return done
	}
	go func() {
		defer close(done)
		tick := time.NewTicker(saveOutputEvery)
		defer tick.Stop()
		before := int64(0)
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			text, dropped := run.out.kept()
			if n := int64(len(text)) + dropped; n != before {
				before = n
				if err := t.Store.SaveTaskOutput(ctx, run.id, text, dropped); err != nil && ctx.Err() == nil {
					log.Printf("[tasks] save the answer of %s: %v", run.id, err)
				}
			}
		}
	}()
	return done
}

// Cancel ends the call of a run that was started by hand. The app may go on.
func (t *Tasks) Cancel(projectID, runID string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, r := range t.running {
		if r.id == runID && r.projectID == projectID && r.cancel != nil {
			r.cancel(errCancelled)
			return nil
		}
	}
	return ErrNotRunning
}

// Current puts the answer so far into runs that are still going.
func (t *Tasks) Current(runs ...*models.TaskRun) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, r := range runs {
		if r.FinishedAt != nil {
			continue
		}
		for _, a := range t.running {
			if a.id == r.ID && a.out != nil {
				r.Output, r.OutputDropped = a.out.kept()
			}
		}
	}
}

// Wait blocks until runs started by hand end (tests).
func (t *Tasks) Wait() { t.wg.Wait() }

// Interrupted closes the runs that a stopped control plane left open.
func (t *Tasks) Interrupted(ctx context.Context) {
	n, err := t.Store.InterruptTaskRuns(ctx, time.Now(), "interrupted: app2it restarted; the task may have finished")
	if err != nil {
		log.Printf("[tasks] close interrupted runs: %v", err)
	} else if n > 0 {
		log.Printf("[tasks] marked %d interrupted run(s)", n)
	}
}

// finish records and audits a run, even when ctx was cancelled. The audit
// event leaves out the app's answer.
func (t *Tasks) finish(ctx context.Context, run *models.TaskRun) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := t.Store.FinishTaskRun(ctx, run.ID, time.Now(), run.HTTPStatus, run.Error, run.Output, run.OutputDropped); err != nil {
		log.Printf("[tasks] record result of %s: %v", run.ID, err)
	}
	result := "succeeded"
	if run.Error != "" {
		result = "failed: " + run.Error
	}
	action := models.AuditDeployTask
	if run.Trigger == models.TaskTriggerManual {
		action = models.AuditTaskFinish
	}
	ev := &models.AuditEvent{ID: ids.New("aud"), ActorID: "app2it", Action: action, TargetType: "project", TargetID: run.ProjectID,
		Detail: map[string]string{"deployment": run.DeploymentID, "task": run.Task, "run": run.ID, "result": result}}
	if err := t.Store.AppendAuditEvent(ctx, ev); err != nil {
		log.Printf("[tasks] ERROR: audit %s: %v", run.ID, err)
	}
}

// taskFailure explains why a call failed, or returns "" if it succeeded.
func taskFailure(ctx context.Context, status int, took, limit time.Duration, err error) string {
	var timeout interface{ Timeout() bool }
	switch {
	case errors.Is(context.Cause(ctx), errCancelled):
		return "cancelled; the app may go on working if it doesn't check for that"
	case ctx.Err() != nil && !errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "interrupted: app2it is restarting; the task may still finish"
	case errors.As(err, &timeout) && timeout.Timeout() && took >= limit, status == http.StatusGatewayTimeout && took+2*time.Second >= limit:
		return fmt.Sprintf("no answer within its timeout of %s; the task may still be running", limit)
	case err != nil:
		return "could not reach the app: " + err.Error()
	case status >= 200 && status <= 299:
		return ""
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return fmt.Sprintf("the app answered %d: it refused the signature; check the path and the SDK's job check", status)
	case status == http.StatusNotFound || status == http.StatusMethodNotAllowed:
		return fmt.Sprintf("the app answered %d: it has no POST route at the task's path", status)
	}
	return fmt.Sprintf("the app answered %d", status)
}

func writeAnswer(w io.Writer, answer string) {
	if answer == "" {
		return
	}
	for line := range strings.Lines(answer) {
		fmt.Fprintf(w, "  %s\n", strings.TrimRight(line, "\r\n"))
	}
}

func round(d time.Duration) time.Duration {
	if d < 10*time.Second {
		return d.Round(100 * time.Millisecond)
	}
	return d.Round(time.Second)
}
