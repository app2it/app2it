package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/app2it/app2it/internal/ids"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/pages"
	"github.com/app2it/app2it/pkg/store"
)

// pageUploadTime is how long an upload may take: 10 MB at about 1 Mbit/s.
// pageCheckTime is for checking and storing it, including a wait for others.
const (
	pageUploadTime = 90 * time.Second
	pageCheckTime  = 100 * time.Second
)

// publishPage is PUT /api/pages/{name}, whose body is an HTML file. The page's
// slug is the name with models.PageSuffix, which the caller may leave out. It updates
// the caller's page of that name, or creates it. For a new page, ?org names
// its organization, ?new=1 refuses to update a page, and ?public=1 with an optional ?reason publishes it for
// anyone instead of only its owner.
func (h *handler) publishPage(w http.ResponseWriter, r *http.Request) {
	if h.opts.pages == nil {
		writeJSON(w, http.StatusConflict, apiError{"this installation can't publish pages; ask a platform admin to upgrade its AWS resources"})
		return
	}
	name, query := models.PageSlug(r.PathValue("name")), r.URL.Query()
	public := query.Get("public") == "1"
	p := h.pageNamed(w, r, name)
	if p == nil {
		return
	}
	isNew := p.ID == ""
	if query.Get("new") == "1" && !isNew {
		// The console's "New page" must not replace a page by accident.
		writeJSON(w, http.StatusConflict, apiError{fmt.Sprintf("you already have a page named %s; choose another name, or open that page to update it", name)})
		return
	}
	var plan pagePlan
	if isNew {
		if plan = h.planPage(w, r, p, public, strings.TrimSpace(query.Get("reason"))); !plan.ok {
			return
		}
	} else if public && !h.isPublic(w, r, p) {
		return
	}

	// The server's usual 15 seconds are too short for a slow connection.
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(time.Now().Add(pageUploadTime))
	_ = controller.SetWriteDeadline(time.Now().Add(pageUploadTime + pageCheckTime))
	ctx, cancel := context.WithTimeout(r.Context(), pageUploadTime+pageCheckTime-5*time.Second)
	defer cancel()
	page, err := h.opts.pages.Prepare(ctx, r.Body, r.ContentLength)
	defer page.Close()
	if err != nil && !isNew {
		// A new page has nothing to attach the attempt to.
		if _, e := h.opts.pages.Refuse(ctx, p, page, err, CurrentUser(r.Context()).ID); e != nil {
			log.Printf("[api] %s: %v", p.Slug, e)
		}
	}
	if h.pageRefused(w, r, p, err) {
		return
	}

	if isNew {
		if p = h.createPage(w, r, p, plan); p == nil {
			return
		}
	}
	dep, err := h.opts.pages.Publish(ctx, p, page, CurrentUser(r.Context()).ID)
	if h.pageRefused(w, r, p, err) {
		return
	}
	h.record(r, models.AuditPagePublish, "project", p.ID, map[string]string{"slug": p.Slug, "deployment": dep.ID, "commit": dep.CommitSHA})
	h.pagePublished(w, r, p, dep, isNew)
}

// pageNamed is the page a publication updates, or one without an ID when the
// name is free. It answers the request and returns nil if the caller can't
// publish there. A name used by something the caller can't see is only "taken".
func (h *handler) pageNamed(w http.ResponseWriter, r *http.Request, name string) *models.Project {
	p, err := h.store.GetProjectBySlug(r.Context(), name)
	if errors.Is(err, store.ErrNotFound) {
		short := strings.TrimSuffix(name, models.PageSuffix)
		if len(short) > models.MaxPageName {
			writeJSON(w, http.StatusBadRequest, apiError{fmt.Sprintf("the name %q is too long; a page's name can have up to %d characters", short, models.MaxPageName)})
			return nil
		}
		problem := slugProblem(name, "--name")
		if !models.ValidSlug(short) {
			problem = slugProblem(short, "--name")
		}
		if problem != "" {
			writeJSON(w, http.StatusBadRequest, apiError{problem})
			return nil
		}
		return &models.Project{Slug: name, Name: short, Kind: models.KindPage}
	}
	if err != nil {
		internalError(w, "look up page", err)
		return nil
	}
	role, err := callerRole(r, h.store, p)
	switch {
	case err != nil:
		internalError(w, "resolve project role", err)
	case role == models.RoleNone:
		writeJSON(w, http.StatusConflict, apiError{fmt.Sprintf("the name %q is already taken; choose another (--name in the CLI)", name)})
	case !p.IsPage():
		writeJSON(w, http.StatusConflict, apiError{fmt.Sprintf("%s is an app, not a page; choose another name (--name in the CLI)", name)})
	case role < models.RoleBuilder:
		writeJSON(w, http.StatusForbidden, apiError{fmt.Sprintf("your role on %s is %s; publishing needs builder", name, role)})
	case disabled(w, p):
	default:
		return p
	}
	return nil
}

// isPublic answers the request and returns false for a page that needs
// sign-in. Publishing an update never changes who can open a page.
func (h *handler) isPublic(w http.ResponseWriter, r *http.Request, p *models.Project) bool {
	policy, err := h.store.GetAppAuthPolicy(r.Context(), p.ID)
	if err != nil {
		internalError(w, "get app auth policy", err)
		return false
	}
	if policy.Protected {
		writeJSON(w, http.StatusConflict, apiError{fmt.Sprintf("%s needs sign-in, and publishing doesn't change that; to let anyone open it, run: app2it protect off --project %s", p.Slug, p.Slug)})
		return false
	}
	return true
}

// pagePlan is what creating a page will do, decided before the upload.
type pagePlan struct {
	ok      bool
	orgSlug string
	protect bool
	allow   bool   // record the caller's reason as an admin's permission
	request bool   // publish it private, and ask the admins to allow it public
	reason  string // why it should be public
}

func (h *handler) planPage(w http.ResponseWriter, r *http.Request, p *models.Project, public bool, reason string) pagePlan {
	u := CurrentUser(r.Context())
	if tok := CurrentToken(r.Context()); tok != nil && tok.Scoped() {
		writeJSON(w, http.StatusForbidden, apiError{"this token is scoped to projects, so it can't create a page; use an unscoped token"})
		return pagePlan{}
	}
	org, refusal, err := h.projectOrg(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org")))
	if err != nil {
		internalError(w, "resolve organization", err)
		return pagePlan{}
	}
	if refusal != "" {
		writeJSON(w, http.StatusForbidden, apiError{refusal})
		return pagePlan{}
	}
	p.OrgID, p.OwnerID = org.ID, u.ID
	canProtect := h.opts.protection != nil && h.opts.tokens.SSO
	plan := pagePlan{ok: true, orgSlug: org.Slug, protect: !public, reason: reason}
	if public && h.opts.signInRequired {
		switch {
		case reason == "":
			writeJSON(w, http.StatusBadRequest, apiError{"this installation requires sign-in, so a public page needs a reason (--reason in the CLI)"})
			return pagePlan{}
		case len(reason) > maxPublicReason:
			writeJSON(w, http.StatusBadRequest, apiError{fmt.Sprintf("keep the reason under %d characters", maxPublicReason)})
			return pagePlan{}
		case u.IsAdmin:
			plan.allow = true
		default:
			plan.protect, plan.request = true, true
		}
	}
	if plan.protect && !canProtect {
		msg := "pages are private by default, but this installation has no single sign-on to check who opens them. To let anyone with the link open it, publish it as public (--public in the CLI)"
		if plan.request {
			msg = "this installation requires sign-in but has no single sign-on, so only a platform admin can publish a page here"
		}
		writeJSON(w, http.StatusConflict, apiError{msg})
		return pagePlan{}
	}
	return plan
}

// createPage stores a planned page with its sign-in setting, before anything
// is published at its address.
func (h *handler) createPage(w http.ResponseWriter, r *http.Request, p *models.Project, plan pagePlan) *models.Project {
	p.ID, p.DefaultBranch = ids.New("prj"), "main"
	created := h.addProject(w, r, p, "--name")
	if created == nil {
		return nil
	}
	log.Printf("[api] %s created page %s", created.OwnerID, created.Slug)
	h.record(r, models.AuditProjectCreate, "project", p.ID, map[string]string{"slug": p.Slug, "name": p.Name, "org": plan.orgSlug, "kind": string(models.KindPage)})
	if plan.protect && !h.protectNewProject(r, created) {
		writeJSON(w, http.StatusInternalServerError, apiError{fmt.Sprintf("page %s was created, but turning on its sign-in failed, so nothing was published; run: app2it protect on --project %s, then publish again", p.Slug, p.Slug)})
		return nil
	}
	ctx, detail := context.WithoutCancel(r.Context()), map[string]string{"slug": p.Slug, "reason": plan.reason}
	var err error
	switch {
	case plan.allow:
		err = h.store.SetProjectPublic(ctx, p.ID, true, plan.reason, auditEvent(r, models.AuditProjectPublicAllow, "project", p.ID, detail))
	case plan.request:
		err = h.store.SetPublicRequest(ctx, p.ID, plan.reason, auditEvent(r, models.AuditProjectPublicRequest, "project", p.ID, detail))
	}
	if err == nil {
		created, err = h.store.GetProjectByID(ctx, p.ID)
	}
	if err != nil {
		internalError(w, "set up page "+p.Slug, err)
		return nil
	}
	return created
}

// pageRefused answers the request if err is not nil.
func (h *handler) pageRefused(w http.ResponseWriter, r *http.Request, p *models.Project, err error) bool {
	var invalid *pages.InvalidError
	var blocked *pages.BlockedError
	switch {
	case err == nil:
		return false
	case errors.As(err, &invalid):
		writeJSON(w, http.StatusUnprocessableEntity, apiError{invalid.Reason})
	case errors.As(err, &blocked):
		var reasons []string
		for _, c := range blocked.Outcome.Results {
			if c.Result == models.CheckBlocked {
				reasons = append(reasons, c.Message)
			}
		}
		if p.ID != "" {
			h.record(r, models.AuditDeployChecksFailed, "project", p.ID, map[string]string{"slug": p.Slug, "summary": blocked.Outcome.Summary()})
		}
		writeJSON(w, http.StatusUnprocessableEntity, apiError{"nothing was published: " + strings.Join(reasons, "; ")})
	case errors.Is(err, pages.ErrDeleted):
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("page %q was deleted", p.Slug)})
	default:
		internalError(w, "publish page "+p.Slug, err)
	}
	return true
}

// pagePublished answers a publication or a rollback.
func (h *handler) pagePublished(w http.ResponseWriter, r *http.Request, p *models.Project, dep *models.Deployment, created bool) {
	ctx := context.WithoutCancel(r.Context())
	deps, err := h.store.ListDeploymentsByProject(ctx, p.ID)
	if err != nil {
		internalError(w, "list page versions", err)
		return
	}
	version := 0
	for _, d := range deps {
		if d.Status == models.StatusReady {
			version++
		}
	}
	role, err := callerRole(r, h.store, p)
	if err != nil {
		internalError(w, "resolve project role", err)
		return
	}
	policy, err := h.store.GetAppAuthPolicy(ctx, p.ID)
	if err != nil {
		internalError(w, "get app auth policy", err)
		return
	}
	info := h.info(p, role)
	info.AppProtected = policy.Protected
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, models.PublishResponse{Project: info, Deployment: dep, URL: dep.DeployedURL, Version: version, Created: created})
}

// restorePage makes an earlier version live at once. There is no build to
// queue and no auto-deploy to pause.
func (h *handler) restorePage(w http.ResponseWriter, r *http.Request, p *models.Project, target *models.Deployment) {
	if h.opts.pages == nil {
		writeJSON(w, http.StatusConflict, apiError{"this installation can't publish pages"})
		return
	}
	dep, err := h.opts.pages.Restore(r.Context(), p, target, CurrentUser(r.Context()).ID)
	if h.pageRefused(w, r, p, err) {
		return
	}
	h.record(r, models.AuditDeployRollback, "project", p.ID,
		map[string]string{"slug": p.Slug, "deployment": dep.ID, "target": target.ID, "commit": target.CommitSHA, "auto_deploy_paused": strconv.FormatBool(false)})
	writeJSON(w, http.StatusOK, models.RollbackResponse{Deployment: dep, Target: target})
}
