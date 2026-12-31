// Package api implements the control plane's HTTP handlers.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/app2it/app2it/internal/ids"
	"github.com/app2it/app2it/pkg/auth"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

var shaPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// NewInternalHandler returns the API called by other app2it services, such as
// the git server's push notifications. When token is non-empty every request
// must present it in InternalTokenHeader.
func NewInternalHandler(st store.Store, token string, opts ...Option) http.Handler {
	h := &internalHandler{store: st, opts: buildOptions(opts)}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /internal/deploy", h.deploy)
	mux.HandleFunc("POST /internal/authorize", h.authorize)
	return RequireToken(token, mux)
}

type internalHandler struct {
	store store.Store
	opts  options
}

// deploy handles a push notification: a push to the default branch
// queues a live deployment while auto-deploy is on (or one awaiting promote
// with verify-first); a push to any other branch updates its private preview,
// and deleting the branch removes the preview.
func (h *internalHandler) deploy(w http.ResponseWriter, r *http.Request) {
	var ev models.PushEvent
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&ev); err != nil {
		writeJSON(w, http.StatusBadRequest, models.PushResult{Status: models.PushError, Message: "invalid push event"})
		return
	}
	if ev.ProjectSlug == "" || ev.Branch == "" || (ev.Deleted && ev.CommitSHA != "") || (!ev.Deleted && !shaPattern.MatchString(ev.CommitSHA)) {
		writeJSON(w, http.StatusBadRequest, models.PushResult{Status: models.PushError, Message: "push event requires project_slug, branch, and a 40-character commit_sha (none for a deleted branch)"})
		return
	}

	ctx := r.Context()
	project, err := h.store.GetProjectBySlug(ctx, ev.ProjectSlug)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, models.PushResult{Status: models.PushError, Message: fmt.Sprintf("project %q is not registered", ev.ProjectSlug)})
		return
	}
	if err != nil {
		log.Printf("[api] look up project %q: %v", ev.ProjectSlug, err)
		writeJSON(w, http.StatusInternalServerError, models.PushResult{Status: models.PushError, Message: "internal error"})
		return
	}

	status, result := handlePush(ctx, h.store, h.opts, project, ev)
	writeJSON(w, status, result)
}

// handlePush applies a push (from the git server or a GitHub webhook) to
// project and returns the HTTP status and result for the pusher.
func handlePush(ctx context.Context, st store.Store, o options, project *models.Project, ev models.PushEvent) (int, models.PushResult) {
	branch := defaultBranch(project)
	ignore := func(msg string) (int, models.PushResult) {
		recordPush(ctx, st, project, ev, models.PushIgnored, "")
		return http.StatusOK, models.PushResult{Status: models.PushIgnored, Message: msg}
	}
	if !ev.Deleted && project.Disabled != nil {
		return ignore("not deployed: " + disabledMessage(project))
	}
	if !ev.Deleted && (ev.Branch != branch || !project.ManualDeploy) {
		if since := unchangedSince(ctx, st, o, project, ev); since != "" {
			if ev.Branch != branch {
				// Keep the preview alive: it still matches this branch.
				if _, err := st.TouchPreview(ctx, project.ID, project.Slug, ev.Branch, time.Now()); err != nil {
					log.Printf("[api] %s: touch preview of %s: %v", project.Slug, ev.Branch, err)
				}
			}
			return ignore(fmt.Sprintf("nothing changed under %s/ since %s; not redeployed", project.RootDir, since))
		}
	}
	switch {
	case ev.Deleted:
		err := st.RequestPreviewRemoval(ctx, project.ID, ev.Branch)
		if errors.Is(err, store.ErrNotFound) {
			return ignore(fmt.Sprintf("deleted %s; it had no preview", ev.Branch))
		}
		if err != nil {
			log.Printf("[api] %s: remove preview of %s: %v", project.Slug, ev.Branch, err)
			return http.StatusInternalServerError, models.PushResult{Status: models.PushError, Message: "failed to remove the preview"}
		}
		return ignore(fmt.Sprintf("deleted %s; its preview will be removed", ev.Branch))
	case ev.Branch != branch:
		return queuePreview(ctx, st, o, project, ev)
	case project.ManualDeploy:
		return ignore(fmt.Sprintf("auto-deploy is off; run `app2it deploy %s` to deploy", shortSHA(ev.CommitSHA)))
	}

	target := models.TargetLive
	if project.VerifyFirst {
		target = models.TargetNext
	}
	dep, err := queueDeployment(ctx, st, o, project, ev.CommitSHA, ev.Branch, models.TriggerPush, pusherID(ctx, st, ev), target)
	if err != nil {
		log.Printf("[api] %s: %v", project.Slug, err)
		return http.StatusInternalServerError, models.PushResult{Status: models.PushError, Message: "failed to queue deployment"}
	}
	recordPush(ctx, st, project, ev, models.PushQueued, dep.ID)
	msg := fmt.Sprintf("deployment %s queued for %s@%s", dep.ID, dep.Branch, shortSHA(dep.CommitSHA))
	if target == models.TargetNext {
		msg += fmt.Sprintf("; verify-first is on: it will wait at %s for `app2it promote`", o.hostURL(models.NextLabel(project.Slug)))
	}
	msg += "\nfollow it with: app2it deployments --watch"
	return http.StatusAccepted, models.PushResult{Status: models.PushQueued, DeploymentID: dep.ID, Message: msg}
}

// unchangedSince returns the deployment of the same branch that already has
// this commit's content under the project's root dir, or "" when the push
// must deploy. Projects at the repository root always deploy; lookup errors
// deploy too.
func unchangedSince(ctx context.Context, st store.Store, o options, project *models.Project, ev models.PushEvent) string {
	if project.RootDir == "" || o.trees == nil {
		return ""
	}
	deps, err := st.ListDeploymentsByProject(ctx, project.ID)
	if err != nil {
		return ""
	}
	var previous *models.Deployment
	for _, d := range deps { // newest first
		if d.Branch == ev.Branch && d.Status != models.StatusFailed && d.Status != models.StatusChecksFailed && d.Status != models.StatusSkipped && d.CommitSHA != "" {
			previous = d
			break
		}
	}
	if previous == nil || previous.CommitSHA == ev.CommitSHA {
		return ""
	}
	before, err := o.trees.TreeHash(ctx, project.Slug, previous.CommitSHA, project.RootDir)
	if err != nil || before == "" {
		return ""
	}
	after, err := o.trees.TreeHash(ctx, project.Slug, ev.CommitSHA, project.RootDir)
	if err != nil || after != before {
		return ""
	}
	return previous.ID
}

// queuePreview records the push to a branch's preview and queues its deployment.
func queuePreview(ctx context.Context, st store.Store, o options, project *models.Project, ev models.PushEvent) (int, models.PushResult) {
	if _, err := st.GetPreview(ctx, project.ID, ev.Branch); errors.Is(err, store.ErrNotFound) {
		existing, err := st.ListPreviews(ctx, project.ID)
		if err == nil && len(existing) >= models.MaxPreviews {
			recordPush(ctx, st, project, ev, models.PushIgnored, "")
			return http.StatusConflict, models.PushResult{Status: models.PushError, Message: fmt.Sprintf(
				"%s already has %d previews, the most it can have; remove one with `app2it preview rm <branch>` (or delete its branch) and push again",
				project.Slug, models.MaxPreviews)}
		}
	}
	preview, err := st.TouchPreview(ctx, project.ID, project.Slug, ev.Branch, time.Now())
	if err == nil {
		var dep *models.Deployment
		if dep, err = queueDeployment(ctx, st, o, project, ev.CommitSHA, ev.Branch, models.TriggerPush, pusherID(ctx, st, ev), models.TargetPreview); err == nil {
			recordPush(ctx, st, project, ev, models.PushQueued, dep.ID)
			return http.StatusAccepted, models.PushResult{Status: models.PushQueued, DeploymentID: dep.ID,
				Message: fmt.Sprintf("preview %s queued for %s@%s at %s (private: get a link with `app2it preview url %s`)",
					dep.ID, ev.Branch, shortSHA(ev.CommitSHA), o.hostURL(preview.Label), ev.Branch)}
		}
	}
	log.Printf("[api] %s: preview of %s: %v", project.Slug, ev.Branch, err)
	return http.StatusInternalServerError, models.PushResult{Status: models.PushError, Message: "failed to queue the preview"}
}

// pusherID is the user ID of who pushed, "github:<login>" for a push to
// GitHub, or "" for a push without a user, when sign-in is off.
func pusherID(ctx context.Context, st store.Store, ev models.PushEvent) string {
	if strings.HasPrefix(ev.PushedBy, "github:") {
		return ev.PushedBy
	}
	if u, err := st.GetUserByEmail(ctx, ev.PushedBy); err == nil {
		return u.ID
	}
	return ""
}

// recordPush audits a push to the project. The git server reports the
// authenticated pusher's email; the push's client address stays with the
// git server, so the source is recorded as "git-server".
func recordPush(ctx context.Context, st store.Store, p *models.Project, ev models.PushEvent, outcome, deploymentID string) {
	actorID := pusherID(ctx, st, ev)
	if actorID == "" {
		actorID = "git-server"
	}
	detail := map[string]string{"slug": p.Slug, "branch": ev.Branch, "commit": ev.CommitSHA, "outcome": outcome}
	if deploymentID != "" {
		detail["deployment"] = deploymentID
	}
	source := "git-server"
	if strings.HasPrefix(ev.PushedBy, "github:") {
		source = "github"
	}
	recordAction(st, &models.AuditEvent{ID: ids.New("aud"), ActorID: actorID,
		Source: source, Action: models.AuditGitPush, TargetType: "project", TargetID: p.ID, Detail: detail})
}

// authorize tells the git server whether a token may read or push a
// repository. In V1 both require owning the project (or being an admin).
// Unknown projects and projects the user cannot access both return 404, so a
// push to an unregistered slug is rejected and never creates a repository.
func (h *internalHandler) authorize(w http.ResponseWriter, r *http.Request) {
	var req models.AuthorizeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, apiError{"invalid authorize request"})
		return
	}
	if req.Action != models.GitRead && req.Action != models.GitWrite {
		writeJSON(w, http.StatusBadRequest, apiError{fmt.Sprintf("unknown action %q", req.Action)})
		return
	}

	ctx := r.Context()
	user, tok, err := auth.Authenticate(ctx, h.store, req.Token)
	if errors.Is(err, auth.ErrInvalidToken) {
		writeJSON(w, http.StatusUnauthorized, apiError{"invalid or revoked token"})
		return
	}
	if err != nil {
		log.Printf("[api] authorize: %v", err)
		writeJSON(w, http.StatusInternalServerError, apiError{"internal error"})
		return
	}

	// Reading needs any role; pushing needs builder.
	need := models.RoleViewer
	if req.Action == models.GitWrite {
		need = models.RoleBuilder
	}
	project, err := h.store.GetProjectBySlug(ctx, req.Slug)
	role := models.RoleNone
	if err == nil {
		role, err = projectRole(ctx, h.store, user, project)
		role = capRole(role, tok, project)
	}
	if err == nil && role == models.RoleNone {
		err = store.ErrNotFound
	}
	if err == nil && role < need {
		writeJSON(w, http.StatusForbidden, apiError{fmt.Sprintf("your role on %s is %s; pushing needs builder", req.Slug, role)})
		return
	}
	if err == nil && project.IsPage() {
		writeJSON(w, http.StatusForbidden, apiError{fmt.Sprintf("%s is a page, which has no repository; update it with: app2it publish <file> --name %s", req.Slug, req.Slug)})
		return
	}
	if err == nil && req.Action == models.GitWrite && project.GitHubRepo != "" {
		writeJSON(w, http.StatusForbidden, apiError{fmt.Sprintf("%s deploys from GitHub (%s); push there instead", req.Slug, project.GitHubRepo)})
		return
	}
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("project %q not found", req.Slug)})
		return
	}
	if err != nil {
		log.Printf("[api] authorize %s: %v", req.Slug, err)
		writeJSON(w, http.StatusInternalServerError, apiError{"internal error"})
		return
	}
	writeJSON(w, http.StatusOK, models.AuthorizeResponse{UserID: user.ID, Email: user.Email})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("[api] write response: %v", err)
	}
}
