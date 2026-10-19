package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/models"
)

var rollbackBase = time.Date(2026, 10, 18, 9, 0, 0, 0, time.UTC)

// release is a deployment created and completed i minutes after rollbackBase.
// A source makes it a rollback that reused that deployment's bundle.
func release(id string, i int, status models.DeploymentStatus, source string) *models.Deployment {
	created := rollbackBase.Add(time.Duration(i) * time.Minute)
	completed := created.Add(30 * time.Second)
	d := &models.Deployment{ID: id, ProjectID: "prj_1", CommitSHA: strings.Repeat(id[len(id)-1:], 40), Branch: "main",
		Trigger: models.TriggerPush, Status: status, S3ArtifactKey: "prj_1/" + id + ".zip", CreatedAt: created, CompletedAt: &completed}
	if source != "" {
		d.Trigger, d.SourceDeploymentID, d.S3ArtifactKey = models.TriggerRollback, source, "prj_1/"+source+".zip"
	}
	if status == models.StatusFailed {
		d.S3ArtifactKey = ""
	}
	return d
}

// newestFirst orders deployments as the store lists them.
func newestFirst(deps ...*models.Deployment) []*models.Deployment {
	out := make([]*models.Deployment, len(deps))
	for i, d := range deps {
		out[len(deps)-1-i] = d
	}
	return out
}

func TestRollbackTarget(t *testing.T) {
	a, b := release("dep_a", 0, models.StatusReady, ""), release("dep_b", 1, models.StatusReady, "")
	c := release("dep_c", 2, models.StatusReady, "")
	failed := release("dep_f", 3, models.StatusFailed, "")
	rb := release("dep_r", 4, models.StatusReady, "dep_b")  // rolled back C to B
	rb2 := release("dep_s", 5, models.StatusReady, "dep_a") // and then to A
	d := release("dep_d", 6, models.StatusReady, "")        // a fix deployed afterwards
	queued := &models.Deployment{ID: "dep_q", ProjectID: "prj_1", Status: models.StatusQueued, CreatedAt: rollbackBase.Add(time.Hour)}

	tests := []struct {
		name      string
		deps      []*models.Deployment
		requested string
		want      string
		status    int
	}{
		{"previous release", newestFirst(a, b, c), "", "dep_b", 0},
		{"failed deployments are skipped", newestFirst(a, b, c, failed), "", "dep_b", 0},
		{"repeated rollback walks back", newestFirst(a, b, c, rb), "", "dep_a", 0},
		{"no release before the first", newestFirst(a, b, c, rb, rb2), "", "", http.StatusConflict},
		{"after a new release, its predecessor", newestFirst(a, b, c, rb, rb2, d), "", "dep_a", 0},
		{"requested rollback resolves to its source", newestFirst(a, b, c, rb, rb2, d), "dep_r", "dep_b", 0},
		{"requested", newestFirst(a, b, c), "dep_a", "dep_a", 0},
		{"requested already live", newestFirst(a, b, c), "dep_c", "", http.StatusConflict},
		{"requested live bundle via a rollback", newestFirst(a, b, c, rb), "dep_b", "", http.StatusConflict},
		{"requested failed", newestFirst(a, b, c, failed), "dep_f", "", http.StatusConflict},
		{"requested queued", newestFirst(a, b, c, queued), "dep_q", "", http.StatusConflict},
		{"requested unknown", newestFirst(a, b, c), "dep_x", "", http.StatusNotFound},
		{"nothing deployed", newestFirst(failed, queued), "", "", http.StatusConflict},
		{"only one release", newestFirst(a), "", "", http.StatusConflict},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := rollbackTarget(tt.deps, tt.requested)
			if tt.status != 0 {
				re, ok := err.(*rollbackError)
				if !ok || re.status != tt.status {
					t.Fatalf("got %v, %v; want status %d", got, err, tt.status)
				}
				return
			}
			if err != nil || got.ID != tt.want {
				t.Fatalf("got %v, %v; want %s", got, err, tt.want)
			}
		})
	}
}

func TestRollbackEndpoint(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, &fakeResolver{})
	h := withToken(f.h, f.owner)
	if rec := do(h, http.MethodPatch, "/api/projects/demo", `{"manual_deploy":false}`); rec.Code != http.StatusOK {
		t.Fatalf("enable auto-deploy: %d %s", rec.Code, rec.Body)
	}
	for _, d := range []*models.Deployment{release("dep_a", 0, models.StatusReady, ""), release("dep_b", 1, models.StatusReady, "")} {
		d.BuildLog = "secret-free but long build log"
		if err := f.st.CreateDeployment(ctx, d); err != nil {
			t.Fatal(err)
		}
	}

	// A dry run names the target and changes nothing.
	rec := do(h, http.MethodPost, "/api/projects/demo/rollback", `{"dry_run":true}`)
	var plan models.RollbackResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &plan); rec.Code != http.StatusOK || err != nil || plan.Deployment != nil || plan.Target.ID != "dep_a" {
		t.Fatalf("dry run: %d %s", rec.Code, rec.Body)
	}
	if p, _ := f.st.GetProjectByID(ctx, "prj_1"); p.ManualDeploy {
		t.Fatal("a dry run must not pause auto-deploy")
	}

	rec = do(h, http.MethodPost, "/api/projects/demo/rollback", "")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	var resp models.RollbackResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	dep := resp.Deployment
	if !resp.AutoDeployPaused || resp.Target.ID != "dep_a" || resp.Target.BuildLog != "" ||
		dep.Trigger != models.TriggerRollback || dep.SourceDeploymentID != "dep_a" || dep.CommitSHA != resp.Target.CommitSHA || dep.Status != models.StatusQueued {
		t.Fatalf("response = %+v", resp)
	}
	if p, _ := f.st.GetProjectByID(ctx, "prj_1"); !p.ManualDeploy {
		t.Error("auto-deploy should be paused")
	}
	if stored, err := f.st.GetDeploymentByID(ctx, dep.ID); err != nil || stored.SourceDeploymentID != "dep_a" {
		t.Fatalf("stored rollback = %+v, %v", stored, err)
	}
	events, _ := f.st.ListAuditEvents(ctx, 0, 100)
	last := events[len(events)-1]
	if last.Action != models.AuditDeployRollback || last.Detail["target"] != "dep_a" || last.Detail["auto_deploy_paused"] != "true" || last.ActorEmail != "owner@example.com" {
		t.Fatalf("audit event = %+v", last)
	}

	// Explicit targets are checked.
	for body, want := range map[string]int{`{"deployment_id":"dep_b"}`: http.StatusConflict, `{"deployment_id":"dep_x"}`: http.StatusNotFound, "{": http.StatusBadRequest} {
		if rec := do(h, http.MethodPost, "/api/projects/demo/rollback", body); rec.Code != want {
			t.Errorf("%s: status = %d, want %d: %s", body, rec.Code, want, rec.Body)
		}
	}
	// Users without access to the project cannot roll it back.
	if rec := do(withToken(f.h, f.other), http.MethodPost, "/api/projects/demo/rollback", ""); rec.Code < 400 {
		t.Errorf("other user: status = %d", rec.Code)
	}
	if deps, _ := f.st.ListDeploymentsByProject(ctx, "prj_1"); len(deps) != 3 {
		t.Errorf("deployments = %d, want 3 (one rollback)", len(deps))
	}
}
