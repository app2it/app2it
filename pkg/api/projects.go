package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/app2it/app2it/internal/ids"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
	"github.com/app2it/app2it/pkg/usage"
)

// apiError is the JSON body of every public API error response.
type apiError struct {
	Error string `json:"error"`
}

// ProjectSettings is the body of PATCH /api/projects/{slug}. Nil fields are
// left unchanged.
type ProjectSettings struct {
	ManualDeploy *bool   `json:"manual_deploy,omitempty"`
	VerifyFirst  *bool   `json:"verify_first,omitempty"`
	RootDir      *string `json:"root_dir,omitempty"` // "" builds from the repository root
}

// NewHandler returns the builder-facing API used by the app2it CLI. Every
// route requires a bearer token. gitPublicURL is the git server origin that
// builders push to, e.g. https://git.apps.example.com.
func NewHandler(st store.Store, commits CommitResolver, gitPublicURL string, opts ...Option) http.Handler {
	h := &handler{store: st, commits: commits, gitURL: strings.TrimSuffix(gitPublicURL, "/"), opts: buildOptions(opts)}
	if h.opts.usage == nil {
		h.opts.usage = &usage.Service{Store: st}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/projects", h.createProject)
	mux.HandleFunc("GET /api/projects", h.listProjects)
	mux.HandleFunc("PUT /api/pages/{name}", h.publishPage)
	mux.HandleFunc("GET /api/projects/{slug}", h.getProject)
	mux.HandleFunc("GET /api/projects/{slug}/usage", h.projectUsage)
	mux.HandleFunc("GET /api/admin/usage", h.adminUsage)
	mux.HandleFunc("GET /api/orgs/{org}/usage", h.orgUsage)
	mux.HandleFunc("GET /api/admin/usage-prices", h.getUsagePrices)
	mux.HandleFunc("PUT /api/admin/usage-prices", h.setUsagePrices)
	mux.HandleFunc("DELETE /api/admin/usage-prices", h.resetUsagePrices)
	mux.HandleFunc("GET /api/me", h.me)
	mux.HandleFunc("POST /api/tokens", h.createToken)
	mux.HandleFunc("GET /api/tokens", h.listTokens)
	mux.HandleFunc("DELETE /api/tokens/{id}", h.deleteToken)
	mux.HandleFunc("POST /api/admin/users", h.createUser)
	mux.HandleFunc("GET /api/admin/users", h.listUsers)
	mux.HandleFunc("GET /api/admin/users/{user}", h.showUser)
	mux.HandleFunc("POST /api/admin/users/{user}/disable", h.setDisabled(true))
	mux.HandleFunc("POST /api/admin/users/{user}/enable", h.setDisabled(false))
	mux.HandleFunc("POST /api/admin/users/{user}/delete", h.deleteUser)
	mux.HandleFunc("POST /api/admin/users/{user}/erase", h.eraseUser)
	mux.HandleFunc("POST /api/admin/users/{user}/tokens/reset", h.resetTokens)
	mux.HandleFunc("POST /api/admin/users/{user}/sso-subject", h.linkSSO)
	mux.HandleFunc("GET /api/admin/tokens", h.listAllTokens)
	mux.HandleFunc("DELETE /api/admin/tokens/{id}", h.revokeAnyToken)
	mux.HandleFunc("GET /api/admin/projects", h.listAdminProjects)
	mux.HandleFunc("GET /api/admin/projects/deleted", h.listDeletedProjects)
	mux.HandleFunc("GET /api/admin/apps", h.adminApps)
	mux.HandleFunc("POST /api/admin/projects/{slug}/transfer", h.transferProject)
	mux.HandleFunc("GET /api/admin/audit", h.listAudit)
	mux.HandleFunc("GET /api/admin/activity", h.adminActivity)
	mux.HandleFunc("GET /api/admin/status", h.adminStatus)
	mux.HandleFunc("POST /api/admin/status/refresh", h.refreshStatus)
	mux.HandleFunc("GET /api/capabilities", h.capabilities)
	mux.HandleFunc("GET /api/orgs", h.listOrgs)
	mux.HandleFunc("POST /api/orgs", h.createOrg)
	mux.HandleFunc("GET /api/orgs/{org}", h.showOrg)
	mux.HandleFunc("PUT /api/orgs/{org}/members/{user}", h.setOrgMember)
	mux.HandleFunc("DELETE /api/orgs/{org}/members/{user}", h.removeOrgMember)
	mux.HandleFunc("GET /api/orgs/{org}/quota", h.getOrgQuota)
	mux.HandleFunc("GET /api/orgs/{org}/allowance", h.getAllowance)
	mux.HandleFunc("PUT /api/orgs/{org}/quota", h.setOrgQuota)
	mux.HandleFunc("PUT /api/orgs/{org}/quota/members/{user}", h.setMemberQuota(false))
	mux.HandleFunc("DELETE /api/orgs/{org}/quota/members/{user}", h.setMemberQuota(true))
	mux.HandleFunc("GET /api/admin/quotas", h.adminQuotas)
	mux.HandleFunc("PUT /api/admin/quotas/defaults", h.setQuotaDefaults)
	mux.HandleFunc("GET /api/orgs/{org}/teams", h.listTeams)
	mux.HandleFunc("GET /api/orgs/{org}/scim-groups", h.listOrgSCIMGroups)
	mux.HandleFunc("POST /api/orgs/{org}/teams", h.createTeam)
	mux.HandleFunc("DELETE /api/orgs/{org}/teams/{team}", h.deleteTeam)
	mux.HandleFunc("PUT /api/orgs/{org}/teams/{team}/members/{user}", h.setTeamMember(true))
	mux.HandleFunc("DELETE /api/orgs/{org}/teams/{team}/members/{user}", h.setTeamMember(false))
	mux.HandleFunc("PUT /api/orgs/{org}/teams/{team}/scim-group", h.linkTeam(true))
	mux.HandleFunc("DELETE /api/orgs/{org}/teams/{team}/scim-group", h.linkTeam(false))
	mux.HandleFunc("GET /api/orgs/{org}/service-accounts", h.listServiceAccounts)
	mux.HandleFunc("POST /api/orgs/{org}/service-accounts", h.createServiceAccount)
	mux.HandleFunc("POST /api/orgs/{org}/service-accounts/{name}/tokens", h.issueServiceToken)
	mux.HandleFunc("DELETE /api/orgs/{org}/service-accounts/{name}", h.deleteServiceAccount)
	mux.HandleFunc("GET /api/projects/{slug}/access", h.listAccess)
	mux.HandleFunc("PUT /api/projects/{slug}/access/{team}", h.setAccess(true))
	mux.HandleFunc("DELETE /api/projects/{slug}/access/{team}", h.setAccess(false))
	mux.HandleFunc("GET /api/projects/{slug}/app-auth", h.getAppAuth)
	mux.HandleFunc("PUT /api/projects/{slug}/app-auth", h.setAppAuth)
	mux.HandleFunc("POST /api/projects/{slug}/app-auth/grants", h.setAppGrant(true))
	mux.HandleFunc("DELETE /api/projects/{slug}/app-auth/grants", h.setAppGrant(false))
	mux.HandleFunc("GET /api/admin/identity", h.adminIdentity)
	mux.HandleFunc("POST /api/admin/scim/token", h.rotateSCIMToken)
	mux.HandleFunc("DELETE /api/admin/scim/token", h.revokeSCIMToken)
	mux.HandleFunc("PATCH /api/projects/{slug}", h.updateProject)
	mux.HandleFunc("DELETE /api/projects/{slug}", h.deleteProject)
	mux.HandleFunc("POST /api/projects/{slug}/deployments", h.createDeployment)
	mux.HandleFunc("POST /api/projects/{slug}/rollback", h.rollback)
	mux.HandleFunc("POST /api/projects/{slug}/deployments/{id}/override-checks", h.overrideChecks)
	mux.HandleFunc("POST /api/admin/projects/{slug}/public", h.setProjectPublic)
	mux.HandleFunc("POST /api/projects/{slug}/promote", h.promote)
	mux.HandleFunc("POST /api/projects/{slug}/maintenance", h.setMaintenance(true))
	mux.HandleFunc("DELETE /api/projects/{slug}/maintenance", h.setMaintenance(false))
	mux.HandleFunc("POST /api/projects/{slug}/disable", h.setAppDisabled(true))
	mux.HandleFunc("POST /api/projects/{slug}/enable", h.setAppDisabled(false))
	mux.HandleFunc("GET /api/projects/{slug}/previews", h.listPreviews)
	mux.HandleFunc("POST /api/projects/{slug}/previews/link", h.previewLink)
	mux.HandleFunc("DELETE /api/projects/{slug}/previews", h.removePreview)
	mux.HandleFunc("PUT /api/projects/{slug}/github", h.connectGitHub)
	mux.HandleFunc("DELETE /api/projects/{slug}/github", h.disconnectGitHub)
	mux.HandleFunc("GET /api/projects/{slug}/jobs", h.listJobs)
	mux.HandleFunc("POST /api/projects/{slug}/jobs/{name}/run", h.runJob)
	mux.HandleFunc("GET /api/projects/{slug}/tasks", h.listTasks)
	mux.HandleFunc("POST /api/projects/{slug}/tasks/{name}/run", h.runTask)
	mux.HandleFunc("GET /api/projects/{slug}/task-runs/{id}", h.getTaskRun)
	mux.HandleFunc("POST /api/projects/{slug}/task-runs/{id}/cancel", h.cancelTaskRun)
	mux.HandleFunc("GET /api/projects/{slug}/activity", h.projectActivity)
	mux.HandleFunc("GET /api/projects/{slug}/checks", h.projectChecks)
	mux.HandleFunc("GET /api/projects/{slug}/deployments", h.listDeployments)
	mux.HandleFunc("GET /api/projects/{slug}/deployments/{id}", h.getDeployment)
	mux.HandleFunc("GET /api/projects/{slug}/deployments/{id}/logs", h.streamLogs)
	mux.HandleFunc("GET /api/projects/{slug}/deployments/{id}/logs/history", h.logHistory)
	mux.HandleFunc("GET /api/projects/{slug}/env", h.listEnv)
	mux.HandleFunc("POST /api/projects/{slug}/env", h.setEnv)
	mux.HandleFunc("DELETE /api/projects/{slug}/env/{key}", h.deleteEnv)
	mux.HandleFunc("POST /api/projects/{slug}/database", h.createDatabase)
	mux.HandleFunc("GET /api/projects/{slug}/database", h.getDatabase)
	mux.HandleFunc("POST /api/projects/{slug}/database/export", h.exportDatabase)
	mux.HandleFunc("POST /api/projects/{slug}/export", h.exportProject)
	mux.HandleFunc("DELETE /api/projects/{slug}/database", h.deleteDatabase)
	return requireUser(st, h.opts.browser, mux)
}

type handler struct {
	store   store.Store
	commits CommitResolver
	gitURL  string
	opts    options
}

func (h *handler) info(p *models.Project, role models.ProjectRole) models.ProjectInfo {
	info := models.ProjectInfo{Project: *p, Role: role.String()}
	if !p.IsPage() {
		info.GitURL = h.gitURL + "/git/" + p.Slug + ".git"
	}
	return info
}

// projectOrg resolves the organization a new project goes into: the
// requested one (by slug) or the default. The caller must be a member,
// unless they are a platform admin.
func (h *handler) projectOrg(ctx context.Context, u *models.User, slug string) (*models.Organization, string, error) {
	var org *models.Organization
	var err error
	if slug == "" {
		org, err = h.store.GetOrgByID(ctx, models.DefaultOrgID)
	} else {
		org, err = h.store.GetOrgBySlug(ctx, slug)
	}
	if errors.Is(err, store.ErrNotFound) {
		return nil, fmt.Sprintf("organization %q not found", slug), nil
	}
	if err != nil || u.IsAdmin {
		return org, "", err
	}
	orgs, err := h.store.ListUserOrgs(ctx, u.ID)
	if err != nil {
		return nil, "", err
	}
	for _, m := range orgs {
		if m.OrgID == org.ID {
			return org, "", nil
		}
	}
	return nil, fmt.Sprintf("you are not a member of the organization %q", org.Slug), nil
}

// createProject registers a project owned by the caller.
func (h *handler) createProject(w http.ResponseWriter, r *http.Request) {
	var req models.CreateProjectRequest
	if !decodeBody(w, r, &req) {
		return
	}
	name := strings.TrimSpace(req.Name)
	slug := strings.TrimSpace(req.Slug)
	if slug == "" {
		slug = models.DeriveSlug(name)
	}
	if name == "" {
		writeJSON(w, http.StatusBadRequest, apiError{"project name is required"})
		return
	}
	if problem := slugProblem(slug, "--slug"); problem != "" {
		writeJSON(w, http.StatusBadRequest, apiError{problem})
		return
	}
	if models.IsPageSlug(slug) {
		writeJSON(w, http.StatusBadRequest, apiError{fmt.Sprintf("invalid name %q: only pages can have a name that ends in %q; choose another (--slug in the CLI)", slug, models.PageSuffix)})
		return
	}

	rootDir, err := models.CleanRootDir(req.RootDir)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, apiError{err.Error()})
		return
	}
	org, refusal, err := h.projectOrg(r.Context(), CurrentUser(r.Context()), strings.TrimSpace(req.Org))
	if err != nil {
		internalError(w, "resolve organization", err)
		return
	}
	if refusal != "" {
		writeJSON(w, http.StatusForbidden, apiError{refusal})
		return
	}
	p := &models.Project{
		ID:            ids.New("prj"),
		OwnerID:       CurrentUser(r.Context()).ID,
		OrgID:         org.ID,
		Slug:          slug,
		Name:          name,
		DefaultBranch: "main",
		RootDir:       rootDir,
	}
	created := h.addProject(w, r, p, "--slug")
	if created == nil {
		return
	}
	log.Printf("[api] %s created project %s", CurrentUser(r.Context()).ID, slug)
	h.record(r, models.AuditProjectCreate, "project", p.ID, map[string]string{"slug": slug, "name": name, "org": org.Slug, "root_dir": rootDir})
	info := h.info(created, models.RoleOwner)
	info.AppProtected = h.protectNewProject(r, created)
	if !info.AppProtected && h.opts.protection != nil && h.opts.tokens.SSO {
		// Don't let its owner push an app they think is private.
		writeJSON(w, http.StatusInternalServerError, apiError{fmt.Sprintf("project %s was created, but turning on its sign-in failed; run: app2it protect on --project %s", slug, slug)})
		return
	}
	writeJSON(w, http.StatusCreated, info)
}

// slugProblem says why slug can't name a new project, or is "". flag is the
// CLI option that chooses another.
func slugProblem(slug, flag string) string {
	switch {
	case !models.ValidSlug(slug):
		return fmt.Sprintf("invalid name %q: use 1-63 lowercase letters, digits, or dashes, not starting or ending with a dash", slug)
	case strings.Contains(slug, "--"):
		return fmt.Sprintf("invalid name %q: \"--\" is reserved for preview hostnames", slug)
	case models.IsReservedSlug(slug):
		return fmt.Sprintf("the name %q is reserved; choose another (%s in the CLI)", slug, flag)
	}
	return ""
}

// addProject stores p and returns it as stored, or answers the request and
// returns nil.
func (h *handler) addProject(w http.ResponseWriter, r *http.Request, p *models.Project, flag string) *models.Project {
	err := h.store.CreateProject(r.Context(), p)
	if writeQuotaError(w, err) {
		return nil
	}
	if errors.Is(err, store.ErrAlreadyExists) {
		writeJSON(w, http.StatusConflict, apiError{fmt.Sprintf("the name %q is already taken; choose another (%s in the CLI)", p.Slug, flag)})
		return nil
	}
	if errors.Is(err, store.ErrNameInCleanup) {
		writeJSON(w, http.StatusConflict, apiError{fmt.Sprintf("something deleted that was named %q is still being cleaned up, usually for about 10 minutes; try again later or choose another name (%s in the CLI). If it stays like this, ask an administrator", p.Slug, flag)})
		return nil
	}
	if err != nil {
		internalError(w, "create project "+p.Slug, err)
		return nil
	}
	created, err := h.store.GetProjectByID(r.Context(), p.ID)
	if err != nil {
		internalError(w, "read created project "+p.Slug, err)
		return nil
	}
	return created
}

// protectNewProject turns on app sign-in for a project just created, so only
// its owner can open the app until it's shared, and reports whether it's on.
// Without single sign-on, or a way to enforce sign-in, nobody could open it.
// A new project has no routes to update.
func (h *handler) protectNewProject(r *http.Request, p *models.Project) bool {
	if h.opts.protection == nil || !h.opts.tokens.SSO {
		return false
	}
	ev := auditEvent(r, models.AuditAppProtect, "project", p.ID, map[string]string{"slug": p.Slug, "reason": "new project"})
	if err := h.store.SetAppProtection(context.WithoutCancel(r.Context()), p.ID, true, ev); err != nil {
		log.Printf("[api] turn on sign-in for new project %s: %v", p.Slug, err)
		return false
	}
	return true
}

// listProjects returns the projects the caller has a role on. Platform
// admins see their own projects here and every project with ?all=1.
func (h *handler) listProjects(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r.Context())
	projects, err := h.store.ListProjects(r.Context())
	if err != nil {
		log.Printf("[api] list projects: %v", err)
		writeJSON(w, http.StatusInternalServerError, apiError{"internal error"})
		return
	}
	protectedIDs, err := h.store.ListAppProtectedProjects(r.Context())
	if err != nil {
		internalError(w, "list protected projects", err)
		return
	}
	protected := make(map[string]bool, len(protectedIDs))
	for _, id := range protectedIDs {
		protected[id] = true
	}
	all := u.IsAdmin && r.URL.Query().Get("all") == "1"
	out := make([]models.ProjectInfo, 0, len(projects))
	for _, p := range projects {
		role, err := projectRole(r.Context(), h.store, u, p)
		if err != nil {
			internalError(w, "resolve project role", err)
			return
		}
		// An admin's implicit owner role on everything would make every
		// project "theirs"; without ?all=1 list what they own or are granted.
		if u.IsAdmin && !all && p.OwnerID != u.ID {
			asMember := *u
			asMember.IsAdmin = false
			if role, err = projectRole(r.Context(), h.store, &asMember, p); err != nil {
				internalError(w, "resolve project role", err)
				return
			}
		}
		if role = capRole(role, CurrentToken(r.Context()), p); role > models.RoleNone {
			info := h.info(p, role)
			info.ProjectActivity = h.activity(r.Context(), p.ID)
			info.AppProtected = protected[p.ID]
			out = append(out, info)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) getProject(w http.ResponseWriter, r *http.Request) {
	if p := h.projectAs(w, r, models.RoleViewer); p != nil {
		role, err := callerRole(r, h.store, p)
		if err != nil {
			internalError(w, "resolve project role", err)
			return
		}
		info := h.info(p, role)
		info.ProjectActivity = h.activity(r.Context(), p.ID)
		policy, err := h.store.GetAppAuthPolicy(r.Context(), p.ID)
		if err != nil {
			internalError(w, "get app auth policy", err)
			return
		}
		info.AppProtected = policy.Protected
		writeJSON(w, http.StatusOK, info)
	}
}

// projectAs loads the project named in the URL if the caller has at least
// role min on it, writing an error response and returning nil otherwise.
// Projects the caller has no role on are reported as not found, so other
// teams' slugs are not revealed; a lower role is 403.
func (h *handler) projectAs(w http.ResponseWriter, r *http.Request, min models.ProjectRole) *models.Project {
	slug := r.PathValue("slug")
	p, err := h.store.GetProjectBySlug(r.Context(), slug)
	role := models.RoleNone
	if err == nil {
		role, err = callerRole(r, h.store, p)
	}
	if err == nil && role == models.RoleNone {
		err = store.ErrNotFound
	}
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("project %q not found", slug)})
		return nil
	}
	if err != nil {
		log.Printf("[api] look up project %q: %v", slug, err)
		writeJSON(w, http.StatusInternalServerError, apiError{"internal error"})
		return nil
	}
	if role < min {
		writeJSON(w, http.StatusForbidden, apiError{fmt.Sprintf("your role on %s is %s; this needs %s", slug, role, min)})
		return nil
	}
	return p
}

// appAs is projectAs for what only apps have, which a page is refused.
func (h *handler) appAs(w http.ResponseWriter, r *http.Request, min models.ProjectRole) *models.Project {
	p := h.projectAs(w, r, min)
	if p != nil && p.IsPage() {
		writeJSON(w, http.StatusConflict, apiError{p.Slug + " is a page, which is one HTML file; this works only on apps"})
		return nil
	}
	return p
}

// maxBodyBytes bounds public API request bodies; it leaves room for a full
// set of environment variables (maxEnvTotalBytes) plus JSON overhead.
const maxBodyBytes = 256 << 10

// decodeBody decodes an optional JSON body into v; an empty body is allowed.
func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(v)
	if err != nil && !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, apiError{"invalid JSON body"})
		return false
	}
	return true
}

func (h *handler) updateProject(w http.ResponseWriter, r *http.Request) {
	p := h.appAs(w, r, models.RoleMaintainer)
	if p == nil {
		return
	}
	var req ProjectSettings
	if !decodeBody(w, r, &req) {
		return
	}
	if req.ManualDeploy != nil {
		p.ManualDeploy = *req.ManualDeploy
	}
	if req.VerifyFirst != nil {
		p.VerifyFirst = *req.VerifyFirst
	}
	if req.RootDir != nil {
		dir, err := models.CleanRootDir(*req.RootDir)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, apiError{err.Error()})
			return
		}
		p.RootDir = dir
	}
	if err := h.store.UpdateProject(r.Context(), p); err != nil {
		log.Printf("[api] update project %q: %v", p.Slug, err)
		writeJSON(w, http.StatusInternalServerError, apiError{"failed to update project"})
		return
	}
	h.record(r, models.AuditProjectUpdate, "project", p.ID,
		map[string]string{"slug": p.Slug, "manual_deploy": strconv.FormatBool(p.ManualDeploy), "verify_first": strconv.FormatBool(p.VerifyFirst), "root_dir": p.RootDir})
	writeJSON(w, http.StatusOK, p)
}

// createDeployment deploys a commit explicitly, regardless of the project's
// auto-deploy setting. It serves `app2it deploy`, redeploys after config
// changes, and rollbacks to an earlier commit.
func (h *handler) createDeployment(w http.ResponseWriter, r *http.Request) {
	p := h.appAs(w, r, models.RoleBuilder)
	if p == nil || disabled(w, p) {
		return
	}
	var req models.DeployRequest
	if !decodeBody(w, r, &req) {
		return
	}
	ref := req.Ref
	if ref == "" {
		ref = defaultBranch(p)
	}

	commit, err := h.commits.ResolveCommit(r.Context(), p.Slug, ref)
	if errors.Is(err, ErrCommitNotFound) {
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("%q not found in %s; push it first", ref, p.Slug)})
		return
	}
	if err != nil {
		log.Printf("[api] resolve %s@%s: %v", p.Slug, ref, err)
		writeJSON(w, http.StatusBadGateway, apiError{"could not reach the git server"})
		return
	}

	target := models.TargetLive
	if req.NoTraffic || p.VerifyFirst {
		target = models.TargetNext
	}
	dep, err := queueDeployment(r.Context(), h.store, h.opts, p, commit.SHA, commit.Branch, models.TriggerManual, CurrentUser(r.Context()).ID, target)
	if err != nil {
		log.Printf("[api] %s: %v", p.Slug, err)
		writeJSON(w, http.StatusInternalServerError, apiError{"failed to queue deployment"})
		return
	}
	h.record(r, models.AuditDeployRequest, "project", p.ID,
		map[string]string{"slug": p.Slug, "ref": ref, "commit": dep.CommitSHA, "deployment": dep.ID, "target": target})
	writeJSON(w, http.StatusAccepted, dep)
}

// maxListedDeployments bounds GET /api/projects/{slug}/deployments.
const maxListedDeployments = 50

// listDeployments returns the project's most recent deployments, newest
// first, without build logs.
func (h *handler) listDeployments(w http.ResponseWriter, r *http.Request) {
	p := h.projectAs(w, r, models.RoleViewer)
	if p == nil {
		return
	}
	deps, err := h.store.ListDeploymentsByProject(r.Context(), p.ID)
	if err != nil {
		log.Printf("[api] list deployments for %s: %v", p.Slug, err)
		writeJSON(w, http.StatusInternalServerError, apiError{"internal error"})
		return
	}
	if len(deps) > maxListedDeployments {
		deps = deps[:maxListedDeployments]
	}
	out := make([]*models.Deployment, 0, len(deps))
	for _, d := range deps {
		d.BuildLog = ""
		out = append(out, d)
	}
	h.waitReasons(r.Context(), out)
	h.fillTriggeredBy(r.Context(), out...)
	h.fillTasks(r.Context(), p.ID, out...)
	writeJSON(w, http.StatusOK, out)
}

// getDeployment returns one deployment of the project, including its build log.
func (h *handler) getDeployment(w http.ResponseWriter, r *http.Request) {
	p := h.projectAs(w, r, models.RoleViewer)
	if p == nil {
		return
	}
	d, err := h.store.GetDeploymentByID(r.Context(), r.PathValue("id"))
	if err == nil && d.ProjectID != p.ID {
		err = store.ErrNotFound
	}
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("deployment %q not found in %s", r.PathValue("id"), p.Slug)})
		return
	}
	if err != nil {
		log.Printf("[api] get deployment: %v", err)
		writeJSON(w, http.StatusInternalServerError, apiError{"internal error"})
		return
	}
	h.waitReasons(r.Context(), []*models.Deployment{d})
	h.fillTriggeredBy(r.Context(), d)
	h.fillTasks(r.Context(), p.ID, d)
	writeJSON(w, http.StatusOK, d)
}
