package api

import (
	"errors"
	"fmt"
	"log"
	"net/http"

	"github.com/app2it/app2it/internal/ids"
	"github.com/app2it/app2it/pkg/models"
)

// rollback releases an earlier deployment's bundle again without building,
// with the project's current environment, and pauses auto-deploy so the next
// push does not redeploy the release being undone.
func (h *handler) rollback(w http.ResponseWriter, r *http.Request) {
	p := h.projectAs(w, r, models.RoleBuilder)
	if p == nil {
		return
	}
	var req models.RollbackRequest
	if !decodeBody(w, r, &req) {
		return
	}
	deps, err := h.store.ListDeploymentsByProject(r.Context(), p.ID)
	if err != nil {
		log.Printf("[api] list deployments of %s: %v", p.Slug, err)
		writeJSON(w, http.StatusInternalServerError, apiError{"failed to list deployments"})
		return
	}
	target, err := rollbackTarget(deps, req.DeploymentID)
	var reject *rollbackError
	if errors.As(err, &reject) {
		writeJSON(w, reject.status, apiError{reject.msg})
		return
	}

	target.BuildLog = "" // the response describes it; logs have their own endpoint
	if req.DryRun {
		writeJSON(w, http.StatusOK, models.RollbackResponse{Target: target})
		return
	}
	if disabled(w, p) {
		return
	}
	if p.IsPage() {
		h.restorePage(w, r, p, target)
		return
	}
	dep := &models.Deployment{
		ID:                 ids.New("dep"),
		ProjectID:          p.ID,
		CommitSHA:          target.CommitSHA,
		Branch:             target.Branch,
		Trigger:            models.TriggerRollback,
		Status:             models.StatusQueued,
		SourceDeploymentID: target.ID,
		TriggeredBy:        CurrentUser(r.Context()).ID,
	}
	ev := auditEvent(r, models.AuditDeployRollback, "project", p.ID,
		map[string]string{"slug": p.Slug, "deployment": dep.ID, "target": target.ID, "commit": target.CommitSHA})
	paused, err := h.store.QueueRollback(r.Context(), dep, ev)
	if err != nil {
		log.Printf("[api] queue rollback of %s: %v", p.Slug, err)
		writeJSON(w, http.StatusInternalServerError, apiError{"failed to queue rollback"})
		return
	}
	log.Printf("[api] queued rollback %s of %s to %s", dep.ID, p.Slug, target.ID)
	if h.opts.onQueued != nil {
		h.opts.onQueued()
	}
	writeJSON(w, http.StatusAccepted, models.RollbackResponse{Deployment: dep, Target: target, AutoDeployPaused: paused})
}

type rollbackError struct {
	status int
	msg    string
}

func (e *rollbackError) Error() string { return e.msg }

// rollbackTarget picks the deployment whose bundle a rollback restores, from
// a project's deployments listed newest first. The live release is the most
// recently completed READY one. A rollback deployment stands for its source,
// so the returned target is always a built deployment. Without a requested
// ID, the target is the newest READY release created before the live one's
// source with a different bundle: repeated rollbacks walk back through
// history instead of alternating between two releases.
func rollbackTarget(deps []*models.Deployment, requested string) (*models.Deployment, error) {
	byID := make(map[string]*models.Deployment, len(deps))
	for _, d := range deps {
		byID[d.ID] = d
	}
	live := latestReady(deps, (*models.Deployment).Live)
	origin := func(d *models.Deployment) *models.Deployment {
		if s, ok := byID[d.SourceDeploymentID]; ok {
			return s
		}
		return d
	}
	if live == nil {
		return nil, &rollbackError{http.StatusConflict, "nothing has been deployed yet, so there is nothing to roll back"}
	}

	if requested != "" {
		d, ok := byID[requested]
		if !ok {
			return nil, &rollbackError{http.StatusNotFound, fmt.Sprintf("deployment %q not found in this project", requested)}
		}
		if d.Status != models.StatusReady {
			return nil, &rollbackError{http.StatusConflict, fmt.Sprintf("%s is %s; only a READY deployment can be restored", d.ID, d.Status)}
		}
		if d.S3ArtifactKey == live.S3ArtifactKey { // gitleaks:allow (field names, not a key)
			return nil, &rollbackError{http.StatusConflict, fmt.Sprintf("%s is already live", d.ID)}
		}
		if !d.Live() {
			return nil, &rollbackError{http.StatusConflict, fmt.Sprintf("%s never served live traffic; promote it instead", d.ID)}
		}
		return origin(d), nil
	}

	cutoff := origin(live)
	for _, d := range deps {
		if d.Status == models.StatusReady && d.Live() && d.S3ArtifactKey != live.S3ArtifactKey && d.CreatedAt.Before(cutoff.CreatedAt) {
			return origin(d), nil
		}
	}
	return nil, &rollbackError{http.StatusConflict, "there is no earlier release to roll back to"}
}
