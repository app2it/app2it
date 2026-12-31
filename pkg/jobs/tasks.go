package jobs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/app2it/app2it/internal/ids"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

// maxTaskOutput is how much of a task's answer is kept.
const maxTaskOutput = 2 << 10

// Tasks runs a release's deploy tasks: signed calls like a job's, made to the
// release's private address before visitors reach it.
type Tasks struct {
	Store  store.Store
	Keys   *Keys
	HTTP   *http.Client
	Direct Direct // nil calls the release's URL
}

// RunDeploy calls tasks in order on the release that endpoint serves at base,
// and stops at the first failure. Each run is recorded, logged and audited.
func (t *Tasks) RunDeploy(ctx context.Context, dep *models.Deployment, tasks []models.Task, endpoint, base string, logw io.Writer) error {
	secret, err := t.Keys.ProjectSecret(ctx, dep.ProjectID)
	if err != nil {
		return err
	}
	for _, task := range tasks {
		limit := time.Duration(task.TimeoutSeconds) * time.Second
		fmt.Fprintf(logw, "# running task %s (POST %s, up to %s)\n", task.Name, task.Path, limit)
		run := &models.TaskRun{ID: ids.New("trun"), ProjectID: dep.ProjectID, DeploymentID: dep.ID, Task: task.Name,
			Trigger: models.TaskTriggerDeploy, StartedAt: time.Now()}
		if err := t.Store.CreateTaskRun(ctx, run); err != nil {
			return fmt.Errorf("record task %s: %w", task.Name, err)
		}
		status, answer, took, err := post(ctx, t.HTTP, t.Direct, call{ProjectID: dep.ProjectID, Endpoint: endpoint, Base: base,
			Secret: secret, Name: task.Name, Path: task.Path, Timeout: limit, At: time.Now()}, maxTaskOutput)
		run.HTTPStatus, run.Output, run.Error = status, answer, taskFailure(ctx, status, took, limit, err)
		t.finish(ctx, run)
		if run.Error != "" {
			fmt.Fprintf(logw, "# task %s failed after %s: %s\n", task.Name, round(took), run.Error)
			writeAnswer(logw, answer)
			return fmt.Errorf("task %s failed: %s", task.Name, run.Error)
		}
		fmt.Fprintf(logw, "# task %s succeeded in %s\n", task.Name, round(took))
		writeAnswer(logw, answer)
	}
	return nil
}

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
	if err := t.Store.FinishTaskRun(ctx, run.ID, time.Now(), run.HTTPStatus, run.Error, run.Output); err != nil {
		log.Printf("[tasks] record result of %s: %v", run.ID, err)
	}
	result := "succeeded"
	if run.Error != "" {
		result = "failed: " + run.Error
	}
	ev := &models.AuditEvent{ID: ids.New("aud"), ActorID: "app2it", Action: models.AuditDeployTask, TargetType: "project", TargetID: run.ProjectID,
		Detail: map[string]string{"deployment": run.DeploymentID, "task": run.Task, "run": run.ID, "result": result}}
	if err := t.Store.AppendAuditEvent(ctx, ev); err != nil {
		log.Printf("[tasks] ERROR: audit %s: %v", run.ID, err)
	}
}

// taskFailure explains why a call failed, or returns "" if it succeeded.
func taskFailure(ctx context.Context, status int, took, limit time.Duration, err error) string {
	var timeout interface{ Timeout() bool }
	switch {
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
