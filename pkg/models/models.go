package models

import "time"

// DeploymentStatus represents the current state of a deployment pipeline.
type DeploymentStatus string

const (
	StatusQueued    DeploymentStatus = "QUEUED"
	StatusBuilding  DeploymentStatus = "BUILDING"
	StatusDeploying DeploymentStatus = "DEPLOYING"
	StatusReady     DeploymentStatus = "READY"
	StatusFailed    DeploymentStatus = "FAILED"
	StatusSkipped   DeploymentStatus = "SKIPPED" // superseded by a newer queued deployment
	StatusBuilt     DeploymentStatus = "BUILT"   // artifact built; no deployer configured
	// StatusChecksFailed means a deploy check blocked the build.
	StatusChecksFailed DeploymentStatus = "CHECKS_FAILED"
)

// Terminal reports whether no further transitions happen from this status.
func (s DeploymentStatus) Terminal() bool {
	return s == StatusReady || s == StatusFailed || s == StatusSkipped || s == StatusBuilt || s == StatusChecksFailed
}

// DeployOutcome is what the deployer records when a release finishes.
type DeployOutcome struct {
	Status      DeploymentStatus // StatusReady or StatusFailed
	FunctionARN string           // revision ARN on success
	RevisionID  string           // set on success
	// ColdResponseMS and WarmResponseMS: see Deployment.
	ColdResponseMS, WarmResponseMS int64
	URL                            string // endpoint URL on success
	Log                            string // full log: build output plus deploy steps
	Error                          string // set on failure
}

// BuildResult is what the builder records when a build finishes.
type BuildResult struct {
	Status          DeploymentStatus // StatusDeploying or StatusBuilt on success, StatusFailed otherwise
	Log             string
	ArtifactKey     string // set on success
	ArtifactVersion string // S3 object version, when the store is versioned
	Entry           string // detected entry file, set on success
	Runtime         string // Web Functions runtime, such as "nodejs24.x", set on success
	Jobs            []Job  // scheduled jobs from app2it.toml, set on success
	Tasks           []Task // tasks from app2it.toml, set on success
	Error           string // set on failure
	Checks          []CheckResult
}

// Deploy check names and results.
const (
	CheckSecrets      = "secrets"
	CheckDependencies = "dependencies"
	CheckSignIn       = "sign-in"
	CheckOwner        = "owner"

	CheckPassed  = "passed"
	CheckFailed  = "failed"
	CheckNotRun  = "not_run"
	CheckBlocked = "blocked"
)

// OverrideChecksRequest asks to run a failed deployment past its checks.
type OverrideChecksRequest struct {
	Reason string `json:"reason"`
}

// ProjectPublicRequest grants or revokes the sign-in exemption. Granting one
// the owner asked for makes the app public, and Reason defaults to theirs.
type ProjectPublicRequest struct {
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason"`
}

// CheckFinding locates one finding. It never holds the matched text, so a
// secret cannot reach the database, a log or an API response.
type CheckFinding struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Rule string `json:"rule"` // the scanner's rule, or an advisory such as GHSA-…

	// Set for a package. Severity is malicious, critical, high, moderate, low
	// or unknown; Fixed is the version to update to, when there is one.
	Package  string `json:"package,omitempty"`
	Version  string `json:"version,omitempty"`
	Severity string `json:"severity,omitempty"`
	Fixed    string `json:"fixed,omitempty"`
	Dev      bool   `json:"dev,omitempty"` // used only in development
}

// CheckResult is one check's outcome on one deployment. Result is CheckBlocked
// when it failed in block mode, and CheckFailed when it was only reported.
type CheckResult struct {
	Check    string         `json:"check"`
	Result   string         `json:"result"`
	Message  string         `json:"message,omitempty"`
	Findings []CheckFinding `json:"findings,omitempty"`
}

// User is a builder account. Admins can manage users and access every project.
// Users are never removed: a disabled user can be enabled again, and a
// soft-deleted one keeps its record (who deleted it, when and why). Erasing a
// deleted user clears their personal data and keeps the ID.
type User struct {
	ID        string    `json:"id" db:"id"`
	Email     string    `json:"email" db:"email"`
	Name      string    `json:"name" db:"name"`
	IsAdmin   bool      `json:"is_admin" db:"is_admin"`
	CreatedAt time.Time `json:"created_at" db:"created_at"`
	// DisabledAt is set while the user is disabled.
	DisabledAt *time.Time `json:"disabled_at,omitempty" db:"disabled_at"`
	// DeletedAt, DeletedBy (a user ID) and DeleteReason record a soft delete.
	DeletedAt    *time.Time `json:"deleted_at,omitempty" db:"deleted_at"`
	DeletedBy    string     `json:"deleted_by,omitempty" db:"deleted_by"`
	DeleteReason string     `json:"delete_reason,omitempty" db:"delete_reason"`
	// ErasedAt is set once a deleted user's personal data is erased.
	ErasedAt *time.Time `json:"erased_at,omitempty" db:"erased_at"`
	// SSOSubject is the identity provider's "sub" for this user, linked on
	// their first single sign-on.
	SSOSubject string `json:"sso_subject,omitempty" db:"sso_subject"`
	// IsService marks a service account (CI and other automation): it signs
	// in only with tokens, belongs to one organization, and is never matched
	// by single sign-on or provisioning.
	IsService bool `json:"is_service,omitempty" db:"is_service"`
}

// ErasedEmail is what replaces an erased user's email address, so that every
// page and command that names the user shows it. It isn't a valid address, so
// nobody can sign in or be looked up by it.
func ErasedEmail(id string) string { return "erased user (" + id + ")" }

// Active reports whether the user may sign in: neither disabled nor deleted.
func (u *User) Active() bool { return u.DisabledAt == nil && u.DeletedAt == nil }

// Status is "active", "disabled", "deleted" or "erased".
func (u *User) Status() string {
	switch {
	case u.ErasedAt != nil:
		return "erased"
	case u.DeletedAt != nil:
		return "deleted"
	case u.DisabledAt != nil:
		return "disabled"
	}
	return "active"
}

// APIToken is a personal access token. Only the SHA-256 hash of the token is
// stored; Prefix identifies it in listings.
type APIToken struct {
	ID         string     `json:"id" db:"id"`
	UserID     string     `json:"user_id" db:"user_id"`
	Name       string     `json:"name" db:"name"`
	Prefix     string     `json:"prefix" db:"prefix"`
	TokenHash  string     `json:"-" db:"token_hash"`
	CreatedAt  time.Time  `json:"created_at" db:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty" db:"last_used_at"`
	// ExpiresAt is when the token stops working; nil means never.
	ExpiresAt *time.Time `json:"expires_at,omitempty" db:"expires_at"`
	// ScopeProjects limits the token to these project IDs, and ScopeRole caps
	// its role on them. A token with either set is scoped:
	// it may only use project endpoints. Unscoped tokens act as their user.
	ScopeProjects []string `json:"scope_projects,omitempty" db:"scope_projects"`
	ScopeRole     string   `json:"scope_role,omitempty" db:"scope_role"`
}

// Scoped reports whether the token is limited to some projects or a role.
func (t *APIToken) Scoped() bool { return len(t.ScopeProjects) > 0 || t.ScopeRole != "" }

// Project represents an application registered on the app2it PaaS.
type Project struct {
	ID      string `json:"id" db:"id"`
	OwnerID string `json:"owner_id" db:"owner_id"` // empty for projects created before auth
	OrgID   string `json:"org_id" db:"org_id"`     // the organization it belongs to
	Slug    string `json:"slug" db:"slug"`
	Name    string `json:"name" db:"name"`
	// Kind is KindApp, or KindPage for a single HTML file served from S3.
	Kind            ProjectKind `json:"kind" db:"kind"`
	GitRepoPath     string      `json:"git_repo_path" db:"git_repo_path"`
	DefaultBranch   string      `json:"default_branch" db:"default_branch"`
	DatabaseEnabled bool        `json:"database_enabled" db:"database_enabled"`
	// ManualDeploy turns off deploy-on-push; deployments then only start from
	// an explicit deploy request. The zero value keeps auto-deploy on.
	ManualDeploy bool `json:"manual_deploy" db:"manual_deploy"`
	// VerifyFirst makes every default-branch deploy wait at the private
	// <slug>--next host until promoted.
	VerifyFirst bool `json:"verify_first" db:"verify_first"`
	// GitHubRepo ("owner/name") makes GitHub the project's source:
	// webhooks deploy it and `git push app2it` is refused.
	GitHubRepo           string `json:"github_repo,omitempty" db:"github_repo"`
	GitHubInstallationID int64  `json:"github_installation_id,omitempty" db:"github_installation_id"`
	// GitHubConfirmed is true when the repository named this project in its
	// app2it.toml. Connections from before that was required are false.
	GitHubConfirmed bool `json:"github_confirmed,omitempty" db:"github_confirmed"`
	// RootDir is the repository subdirectory the project builds from
	// ("" = the root), so several projects can share one repository.
	RootDir string `json:"root_dir,omitempty" db:"root_dir"`
	// PublicAllowed exempts the project from the sign-in check, with a reason
	// a platform admin gave.
	PublicAllowed bool   `json:"public_allowed,omitempty" db:"public_allowed"`
	PublicReason  string `json:"public_reason,omitempty" db:"public_reason"`
	// PublicRequest is the reason its owner gave when asking a platform admin
	// to make the app public, until that is answered.
	PublicRequest string `json:"public_request,omitempty" db:"public_request"`
	// Maintenance and Disabled are set while the app is out of service.
	Maintenance *Outage `json:"maintenance,omitempty" db:"maintenance"`
	Disabled    *Outage `json:"disabled,omitempty" db:"disabled"`
	// DeletedAt, DeletedBy (a user ID), DeleteReason and DeletedSlug record a
	// deleted project's tombstone; its Slug is then "<slug>--deleted-<id>",
	// freeing the original. CleanedAt is set once its resources are gone.
	DeletedAt    *time.Time `json:"deleted_at,omitempty" db:"deleted_at"`
	DeletedBy    string     `json:"deleted_by,omitempty" db:"deleted_by"`
	DeleteReason string     `json:"delete_reason,omitempty" db:"delete_reason"`
	DeletedSlug  string     `json:"deleted_slug,omitempty" db:"deleted_slug"`
	CleanedAt    *time.Time `json:"cleaned_at,omitempty" db:"cleaned_at"`
	CreatedAt    time.Time  `json:"created_at" db:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at" db:"updated_at"`
}

// ProjectKind says what a project's address serves.
type ProjectKind string

const (
	KindApp ProjectKind = "app"
	// KindPage is one HTML file, with no repository, build or function.
	KindPage ProjectKind = "page"
)

// IsPage reports whether the project is a single page. The zero Kind is an app.
func (p *Project) IsPage() bool { return p.Kind == KindPage }

// DeploymentTrigger records what started a deployment.
type DeploymentTrigger string

const (
	TriggerPush   DeploymentTrigger = "push"   // git push to the default branch
	TriggerManual DeploymentTrigger = "manual" // explicit deploy request (CLI, API)
	// TriggerRollback reuses an earlier deployment's bundle without building.
	TriggerRollback DeploymentTrigger = "rollback"
	// TriggerPromote moves live traffic to the revision serving at next.
	TriggerPromote DeploymentTrigger = "promote"
	// TriggerPublish is a new version of a page.
	TriggerPublish DeploymentTrigger = "publish"
)

// Deployment targets: which endpoint a deployment serves from.
const (
	TargetLive    = "live"    // the project's public URL
	TargetNext    = "next"    // private <slug>--next, awaiting promote
	TargetPreview = "preview" // private <slug>--<branch>
)

// Deployment represents an immutable build and deployment event for a specific commit.
type Deployment struct {
	ID        string            `json:"id" db:"id"`
	ProjectID string            `json:"project_id" db:"project_id"`
	CommitSHA string            `json:"commit_sha" db:"commit_sha"`
	Branch    string            `json:"branch" db:"branch"` // empty when deployed by commit SHA
	Trigger   DeploymentTrigger `json:"trigger" db:"trigger"`
	// TriggeredBy is the user ID of who started it, or "github:<login>" for a
	// push to GitHub. TriggeredByEmail is that user's, filled by the API.
	TriggeredBy      string           `json:"triggered_by,omitempty" db:"triggered_by"`
	TriggeredByEmail string           `json:"triggered_by_email,omitempty" db:"-"`
	Status           DeploymentStatus `json:"status" db:"status"`
	BuildLog         string           `json:"build_log,omitempty" db:"build_log"`
	S3ArtifactKey    string           `json:"s3_artifact_key,omitempty" db:"s3_artifact_key"`
	// ArtifactVersion is the S3 object version of the bundle (Web Functions
	// require versioned code).
	ArtifactVersion string `json:"artifact_version,omitempty" db:"artifact_version"`
	// Entry is the app entry file the build detected; a rollback needs it to
	// release the bundle again. Empty for deployments built before it was kept.
	Entry string `json:"entry,omitempty" db:"entry"`
	// Runtime is the Web Functions runtime the bundle was built for, such as
	// "nodejs24.x". Empty for older deployments, which all used nodejs24.x.
	Runtime string `json:"runtime,omitempty" db:"runtime"`
	// SourceDeploymentID is the deployment whose bundle a rollback reuses,
	// or whose revision a promote moves live.
	SourceDeploymentID string `json:"source_deployment_id,omitempty" db:"source_deployment_id"`
	// Target is TargetLive, TargetNext or TargetPreview ("" reads as live).
	Target     string `json:"target,omitempty" db:"target"`
	RevisionID string `json:"revision_id,omitempty" db:"revision_id"`
	// ColdResponseMS and WarmResponseMS time the first request to the new
	// revision before traffic moved, and the first one after (0 = unknown).
	// Jobs are the scheduled jobs the build found in app2it.toml; they take
	// effect when the deployment goes live.
	Jobs []Job `json:"jobs,omitempty" db:"jobs"`
	// Checks are this deployment's deploy check results.
	Checks []CheckResult `json:"checks,omitempty" db:"checks"`
	// DeclaredTasks are the tasks in its app2it.toml.
	DeclaredTasks []Task `json:"-" db:"tasks"`
	// Tasks are the runs of its deploy tasks, in order. Filled by the API.
	Tasks []*TaskRun `json:"tasks,omitempty" db:"-"`
	// ChecksOverride is an admin's reason for running it past failed checks.
	ChecksOverride string `json:"checks_override,omitempty" db:"checks_override"`
	// WaitReason says why a QUEUED deployment has not started, when a build
	// limit holds it back. Filled by the API; not stored.
	WaitReason     string     `json:"wait_reason,omitempty" db:"-"`
	ColdResponseMS int64      `json:"cold_response_ms,omitempty" db:"cold_response_ms"`
	WarmResponseMS int64      `json:"warm_response_ms,omitempty" db:"warm_response_ms"`
	FunctionARN    string     `json:"function_arn,omitempty" db:"function_arn"`
	DeployedURL    string     `json:"deployed_url" db:"deployed_url"`
	ErrorMessage   string     `json:"error_message,omitempty" db:"error_message"`
	CreatedAt      time.Time  `json:"created_at" db:"created_at"`
	StartedAt      *time.Time `json:"started_at,omitempty" db:"started_at"` // when a worker claimed it
	CompletedAt    *time.Time `json:"completed_at,omitempty" db:"completed_at"`
}

// Live reports whether the deployment served (or serves) the public URL.
func (d *Deployment) Live() bool { return d.Target == "" || d.Target == TargetLive }

// Preview is a branch served at a private <label>.<domain> host.
type Preview struct {
	ProjectID    string    `json:"project_id"`
	Branch       string    `json:"branch"`
	Label        string    `json:"label"`    // DNS label, e.g. shop--feature-x
	Endpoint     string    `json:"endpoint"` // Web Function endpoint name
	DeploymentID string    `json:"deployment_id,omitempty"`
	CommitSHA    string    `json:"commit_sha,omitempty"`
	URL          string    `json:"url,omitempty"`
	LastPushAt   time.Time `json:"last_push_at"`
	CreatedAt    time.Time `json:"created_at"`
	// RemoveRequested marks a preview whose branch was deleted or that a user
	// removed; the reaper tears it down.
	RemoveRequested bool `json:"remove_requested,omitempty"`
	// Database is the database its release uses: "", PreviewDatabaseOwn or
	// PreviewDatabaseProduction.
	Database string `json:"database,omitempty"`
}

// The values of Preview.Database.
const (
	PreviewDatabaseOwn        = "own"
	PreviewDatabaseProduction = "production"
)

// EnvVar represents an environment variable attached to a project.
type EnvVar struct {
	ID        string `json:"id" db:"id"`
	ProjectID string `json:"project_id" db:"project_id"`
	Key       string `json:"key" db:"key"`
	Value     string `json:"value" db:"value"`
	IsSecret  bool   `json:"is_secret" db:"is_secret"`
	// Target is where the variable goes: EnvForBuild, EnvForApp or EnvForBoth.
	// Empty means both.
	Target string `json:"target" db:"target"`
}

// Where a variable goes.
const (
	EnvForBuild = "build" // the build only
	EnvForApp   = "app"   // the running app only
	EnvForBoth  = "both"
)

// MinHiddenSecret is the shortest secret value that app2it hides in build
// logs and looks for in releases. Shorter ones would match ordinary text.
const MinHiddenSecret = 8

// ForBuild reports whether builds get the variable.
func (v *EnvVar) ForBuild() bool { return v.Target != EnvForApp }

// ForApp reports whether the running app gets the variable.
func (v *EnvVar) ForApp() bool { return v.Target != EnvForBuild }

// DatabaseResource represents a logical database provisioned in Amazon Aurora Serverless v2.
type DatabaseResource struct {
	ID        string `json:"id" db:"id"`
	ProjectID string `json:"project_id" db:"project_id"`
	// Branch is set for a branch preview's own database.
	Branch        string    `json:"branch,omitempty" db:"branch"`
	Engine        string    `json:"engine" db:"engine"` // "AURORA_POSTGRESQL"
	Host          string    `json:"host" db:"host"`     // RDS Proxy endpoint
	Port          int       `json:"port" db:"port"`
	DBName        string    `json:"db_name" db:"db_name"`
	DBUser        string    `json:"db_user" db:"db_user"`
	ConnectionURL string    `json:"connection_url" db:"connection_url"`
	CreatedAt     time.Time `json:"created_at" db:"created_at"`
}

// PushEvent represents a Git push notification dispatched to the control plane.
// The git server only knows the repository slug; the control plane resolves
// ProjectID from it.
type PushEvent struct {
	ProjectID   string `json:"project_id,omitempty"`
	ProjectSlug string `json:"project_slug"`
	CommitSHA   string `json:"commit_sha"`
	Branch      string `json:"branch"`
	PushedBy    string `json:"pushed_by"`
	Message     string `json:"message,omitempty"`
	// Deleted reports a branch deletion; CommitSHA is then empty.
	Deleted bool `json:"deleted,omitempty"`
}

// PushOutcome values describe how the control plane handled a PushEvent.
const (
	PushQueued  = "queued"
	PushIgnored = "ignored"
	PushError   = "error"
)

// PushResult is the control plane's response to a PushEvent.
type PushResult struct {
	Status       string `json:"status"` // PushQueued, PushIgnored, or PushError
	DeploymentID string `json:"deployment_id,omitempty"`
	Message      string `json:"message"`
}

// CommitInfo describes a commit resolved from a project's repository.
type CommitInfo struct {
	SHA     string `json:"sha"`
	Branch  string `json:"branch,omitempty"` // set when resolved from a branch name
	Message string `json:"message"`
	Author  string `json:"author"`
}

// DeployRequest asks the control plane to deploy a commit explicitly.
type DeployRequest struct {
	// Ref is a branch name or full commit SHA. Empty means the tip of the
	// project's default branch.
	Ref string `json:"ref,omitempty"`
	// NoTraffic serves the release only at the private next host until
	// promoted.
	NoTraffic bool `json:"no_traffic,omitempty"`
}

// RollbackRequest is the body of POST /api/projects/{slug}/rollback. An empty
// DeploymentID means the release that was live before the current one.
type RollbackRequest struct {
	DeploymentID string `json:"deployment_id,omitempty"`
	// DryRun reports the target without queuing anything.
	DryRun bool `json:"dry_run,omitempty"`
}

// RollbackResponse describes a queued rollback, or for a dry run (no
// Deployment) the release it would restore.
type RollbackResponse struct {
	Deployment *Deployment `json:"deployment,omitempty"`
	// Target is the deployment whose bundle is restored.
	Target *Deployment `json:"target"`
	// AutoDeployPaused is true when this rollback turned auto-deploy off.
	AutoDeployPaused bool `json:"auto_deploy_paused"`
}

// PublishResponse is the reply to PUT /api/pages/{name}.
type PublishResponse struct {
	Project    ProjectInfo `json:"project"`
	Deployment *Deployment `json:"deployment"`
	URL        string      `json:"url"`
	// Version counts the page's successful publications, including this one.
	Version int `json:"version"`
	// Created is true for a page's first publication.
	Created bool `json:"created"`
}

// CreateUserRequest is the body of POST /api/admin/users.
type CreateUserRequest struct {
	Email string `json:"email"`
	Name  string `json:"name,omitempty"`
	Admin bool   `json:"admin,omitempty"`
}

// CreateUserResponse returns the new user and their first token, shown once.
type CreateUserResponse struct {
	User  User   `json:"user"`
	Token string `json:"token"`
}

// CreateTokenRequest is the body of POST /api/tokens.
type CreateTokenRequest struct {
	Name string `json:"name"`
	// Optional scope: project slugs, a role cap (viewer, builder or
	// maintainer), and a lifetime such as "720h", or "never". Without a
	// lifetime the installation's default applies.
	Projects  []string `json:"projects,omitempty"`
	Role      string   `json:"role,omitempty"`
	ExpiresIn string   `json:"expires_in,omitempty"`
}

// UnusedTokenAfter is how long a token goes unused before the administrator's
// list points it out.
const UnusedTokenAfter = 90 * 24 * time.Hour

// AdminToken is a token in the administrator's list, with its owner.
type AdminToken struct {
	APIToken
	UserEmail string `json:"user_email"`
	IsService bool   `json:"is_service,omitempty"`
	// Attention says why an administrator should look at the token.
	Attention []string `json:"attention,omitempty"`
}

// CreateTokenResponse returns a new token's plaintext, shown once.
type CreateTokenResponse struct {
	Token    string   `json:"token"`
	APIToken APIToken `json:"api_token"`
}

// EnvVarInput is one variable in POST /api/projects/{slug}/env.
type EnvVarInput struct {
	Key    string `json:"key"`
	Value  string `json:"value"`
	Secret bool   `json:"secret,omitempty"`
	// For is "build", "app" or "both". Empty keeps an existing variable's
	// place; a new secret then goes to the app, and a new plain one to both.
	For string `json:"for,omitempty"`
	// KeepValue changes only where an existing variable goes.
	KeepValue bool `json:"keep_value,omitempty"`
}

// EnvVarView is how the API shows a variable: secret values are never
// returned.
type EnvVarView struct {
	Key    string `json:"key"`
	Value  string `json:"value,omitempty"`
	Secret bool   `json:"secret"`
	For    string `json:"for"` // "build", "app" or "both"
}

// DatabaseInfo describes a project's database. ConnectionURL (which holds
// the password) is included only when explicitly requested.
type DatabaseInfo struct {
	Engine        string    `json:"engine"`
	Host          string    `json:"host"`
	Port          int       `json:"port"`
	DBName        string    `json:"db_name"`
	DBUser        string    `json:"db_user"`
	CreatedAt     time.Time `json:"created_at"`
	ConnectionURL string    `json:"connection_url,omitempty"`
	// Stats is set when requested and the provisioner can read them.
	Stats *DatabaseStats `json:"stats,omitempty"`
}

// DatabaseStats is a project database's usage (catalog data only).
type DatabaseStats struct {
	SizeBytes       int64        `json:"size_bytes"`
	Connections     int          `json:"connections"`
	ConnectionLimit int          `json:"connection_limit"` // -1: no limit
	Tables          int          `json:"tables"`
	Largest         []TableStats `json:"largest,omitempty"`
}

// TableStats is one table's total size (with indexes and TOAST) and its
// estimated rows (as of the last ANALYZE or autovacuum).
type TableStats struct {
	Name      string `json:"name"`
	SizeBytes int64  `json:"size_bytes"`
	Rows      int64  `json:"rows"`
}

// CreateProjectRequest is the body of POST /api/projects. Slug defaults to
// one derived from Name.
type CreateProjectRequest struct {
	Name string `json:"name"`
	Slug string `json:"slug,omitempty"`
	// Org is the organization's slug; empty means the default one.
	Org string `json:"org,omitempty"`
	// RootDir is the repository subdirectory to build (see Project.RootDir).
	RootDir string `json:"root_dir,omitempty"`
}

// ProjectInfo is a project as returned by the API, with its git remote URL.
type ProjectInfo struct {
	Project
	GitURL string `json:"git_url,omitempty"` // empty for a page
	// Role is the caller's role on the project (viewer to owner).
	Role string `json:"role,omitempty"`
	// AppProtected reports app2it sign-in protection; every member
	// sees it, only owners change it. Response-only: never stored.
	AppProtected bool `json:"app_protected"`
	ProjectActivity
}

// ProjectActivity summarizes a project's deployments for lists and headers.
type ProjectActivity struct {
	// Latest is the newest deployment, without its log.
	Latest *DeploymentSummary `json:"latest,omitempty"`
	// LiveURL is the public URL of the release serving live traffic.
	LiveURL string `json:"live_url,omitempty"`
}

// DeploymentSummary is a deployment without its log and timings.
type DeploymentSummary struct {
	ID        string           `json:"id"`
	Status    DeploymentStatus `json:"status"`
	CommitSHA string           `json:"commit_sha"`
	Branch    string           `json:"branch"`
	Target    string           `json:"target,omitempty"`
	CreatedAt time.Time        `json:"created_at"`
}

// Git access levels checked by POST /internal/authorize.
const (
	GitRead  = "read"  // clone and fetch
	GitWrite = "write" // push
)

// AuthorizeRequest asks the control plane whether token may access a repository.
type AuthorizeRequest struct {
	Token  string `json:"token"`
	Slug   string `json:"slug"`
	Action string `json:"action"` // GitRead or GitWrite
}

// AuthorizeResponse identifies the user an authorized request belongs to.
type AuthorizeResponse struct {
	UserID string `json:"user_id"`
	Email  string `json:"email"`
}

// App2itManifest models the optional `app2it.toml` project manifest file.
type App2itManifest struct {
	Project struct {
		Name string `toml:"name"` // informational
	} `toml:"project"`
	Build struct {
		Command string `toml:"command"` // replaces the package manager's "run build"
		// Secrets are variables the build can't do without. It stops before
		// installing when one is missing.
		Secrets []string `toml:"secrets"`
	} `toml:"build"`
	Run struct {
		Entry string `toml:"entry"` // file the runtime imports, or module:callable for Python
		// Node is the Node major version, "24" (default) or "26".
		Node string `toml:"node"`
		// Type is "node", "python", "static" or "binary" (default: from the
		// project's files).
		Type string `toml:"type"`
		// Binary is the linux-arm64 executable for type "binary", relative to
		// the project root; it must listen on 0.0.0.0:$PORT.
		Binary string `toml:"binary"`
	} `toml:"run"`
	Static struct {
		Dir string `toml:"dir"` // directory to serve, e.g. "dist" (default: the root)
		SPA bool   `toml:"spa"` // serve index.html for unknown HTML paths
	} `toml:"static"`
	Database struct {
		Enabled bool `toml:"enabled"`
		// Preview is "separate" (the default: each branch preview gets its own
		// empty database) or "shared" (previews use the production database).
		Preview string `toml:"preview"`
	} `toml:"database"`
	GitHub struct {
		// Projects are the IDs of the projects that may deploy from this
		// repository. Only someone who can change the repository can add one.
		Projects []string `toml:"projects"`
	} `toml:"github"`
	// Jobs are scheduled HTTP calls to the live app ([[jobs]]).
	Jobs []JobSpec `toml:"jobs"`
	// Tasks are calls made to a new release before visitors reach it, or when
	// someone starts them ([[tasks]]).
	Tasks []TaskSpec `toml:"tasks"`
}

// TaskTriggerDeploy runs a task on each new release, before it goes live.
const TaskTriggerDeploy = "deploy"

// TaskTriggerManual runs a task only when someone starts it.
const TaskTriggerManual = "manual"

// TaskSpec is one [[tasks]] entry.
type TaskSpec struct {
	Name    string `toml:"name"`
	Trigger string `toml:"trigger"`
	Path    string `toml:"path"`
	// Timeout is a duration such as "2m" (default 1m; at most 5m for deploy
	// tasks and 15m for manual ones).
	Timeout string `toml:"timeout"`
	// Progress shows the answer's lines as they arrive. Its last line must
	// then be "done".
	Progress bool `toml:"progress"`
}

// Task is a validated task.
type Task struct {
	Name           string `json:"name"`
	Trigger        string `json:"trigger"`
	Path           string `json:"path"`
	TimeoutSeconds int    `json:"timeout_seconds"`
	Progress       bool   `json:"progress,omitempty"`
}

// TaskRun is one call of a task.
type TaskRun struct {
	ID           string `json:"id"`
	ProjectID    string `json:"project_id"`
	DeploymentID string `json:"deployment_id"`
	Task         string `json:"task"`
	Trigger      string `json:"trigger"` // how it started: TaskTriggerDeploy or TaskTriggerManual
	// StartedBy is the user who started it by hand, and Branch the preview it
	// ran on ("" for the live app).
	StartedBy      string     `json:"started_by,omitempty"`
	StartedByEmail string     `json:"started_by_email,omitempty"` // filled by the API
	Branch         string     `json:"branch,omitempty"`
	StartedAt      time.Time  `json:"started_at"`
	FinishedAt     *time.Time `json:"finished_at,omitempty"`
	HTTPStatus     int        `json:"http_status,omitempty"`
	Error          string     `json:"error,omitempty"`
	// Output is the kept part of the app's answer: its start or, for a task
	// that reports progress, its end. OutputDropped is how many bytes came
	// before it.
	Output        string `json:"output,omitempty"`
	OutputDropped int64  `json:"output_dropped,omitempty"`
}

// TasksInfo is the live release's tasks and the project's recent runs by hand.
type TasksInfo struct {
	Tasks  []Task     `json:"tasks"`
	Runs   []*TaskRun `json:"runs"`
	Latest []*TaskRun `json:"latest"` // each task's newest run by hand on the live app
}

// RunTaskRequest starts a task on the live app, or on a branch's preview.
type RunTaskRequest struct {
	Branch string `json:"branch,omitempty"`
}

// JobSpec is one [[jobs]] entry: app2it calls POST <path> on the live app at
// each schedule (five-field cron, UTC).
type JobSpec struct {
	Name     string `toml:"name" json:"name"`
	Schedule string `toml:"schedule" json:"schedule"`
	Path     string `toml:"path" json:"path"`
	// Timeout is a duration such as "5m" (default 1m, at most 15m).
	Timeout string `toml:"timeout" json:"timeout,omitempty"`
}

// Job is a scheduled job of a project's live release.
type Job struct {
	ProjectID      string    `json:"project_id"`
	Name           string    `json:"name"`
	Schedule       string    `json:"schedule"`
	Path           string    `json:"path"`
	TimeoutSeconds int       `json:"timeout_seconds"`
	NextRun        time.Time `json:"next_run"`
}

// JobRun is one call of a job.
type JobRun struct {
	ID         string     `json:"id"`
	ProjectID  string     `json:"project_id"`
	Job        string     `json:"job"`
	Trigger    string     `json:"trigger"` // "schedule" or "manual"
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	HTTPStatus int        `json:"http_status,omitempty"`
	Error      string     `json:"error,omitempty"`
}

// Succeeded reports whether a finished run got a 2xx answer.
func (r *JobRun) Succeeded() bool {
	return r.FinishedAt != nil && r.HTTPStatus >= 200 && r.HTTPStatus < 300
}

// UserSummary is a user in the admin listing (GET /api/admin/users).
type UserSummary struct {
	User
	Status       string     `json:"status"` // active, disabled, deleted or erased
	ProjectCount int        `json:"project_count"`
	LastTokenUse *time.Time `json:"last_token_use,omitempty"`
	Projects     []string   `json:"projects,omitempty"` // slugs; only for a single user
}

// DeleteUserRequest is the body of POST /api/admin/users/{user}/delete.
type DeleteUserRequest struct {
	Reason string `json:"reason"`
}

// EraseUserRequest is the body of POST /api/admin/users/{user}/erase. Confirm
// is the user's email address.
type EraseUserRequest struct {
	Confirm string `json:"confirm"`
}

// LinkSSORequest is the body of POST /api/admin/users/{user}/sso-subject: the
// identity provider's user ID (the OIDC subject) to link the account to, so
// its first sign-in needs no verified email. Replace allows changing
// an existing link.
type LinkSSORequest struct {
	Subject string `json:"subject"`
	Replace bool   `json:"replace,omitempty"`
}

// ResetTokensRequest is the body of POST /api/admin/users/{user}/tokens/reset.
// Issue creates a replacement token, returned once.
type ResetTokensRequest struct {
	Issue bool   `json:"issue"`
	Name  string `json:"name,omitempty"`
}

// ResetTokensResponse reports how many tokens were revoked and the
// replacement, if one was issued.
type ResetTokensResponse struct {
	Revoked  int       `json:"revoked"`
	Token    string    `json:"token,omitempty"`
	APIToken *APIToken `json:"api_token,omitempty"`
}

// TransferProjectRequest is the body of POST /api/admin/projects/{slug}/transfer.
// Owner is the new owner's email address or user ID.
type TransferProjectRequest struct {
	Owner string `json:"owner"`
}

// AdminProject is a project in the admin listing (GET /api/admin/projects).
// NeedsOwner is set when the project has no owner, or its owner is deleted.
type AdminProject struct {
	Project
	OwnerEmail  string `json:"owner_email,omitempty"`
	OwnerStatus string `json:"owner_status,omitempty"`
	NeedsOwner  bool   `json:"needs_owner"`
	ProjectActivity
}

// JobsInfo is GET /api/projects/{slug}/jobs: the live release's jobs, the
// recent runs, and each job's last run, which a busier job can push out of Runs.
type JobsInfo struct {
	Jobs   []Job     `json:"jobs"`
	Runs   []*JobRun `json:"runs"`
	Latest []*JobRun `json:"latest"`
}

// AppInventory is GET /api/admin/apps: every app on the installation, with what
// the platform knows about it. People counts distinct signed-in visitors over
// the last PeopleDays days, for apps with app2it sign-in.
type AppInventory struct {
	PeopleDays int                `json:"people_days"`
	Apps       []AppInventoryItem `json:"apps"`
}

// AppInventoryItem is one app in the inventory. People is nil when it could
// not be counted. Checks are the newest deployment's that ran checks, named by
// ChecksDeployment. Attention lists what an admin should look at.
type AppInventoryItem struct {
	Slug             string             `json:"slug"`
	Name             string             `json:"name"`
	OrgID            string             `json:"org_id"`
	OrgSlug          string             `json:"org_slug,omitempty"`
	OrgName          string             `json:"org_name,omitempty"`
	OwnerEmail       string             `json:"owner_email,omitempty"`
	OwnerStatus      string             `json:"owner_status,omitempty"`
	NeedsOwner       bool               `json:"needs_owner"`
	Protected        bool               `json:"protected"`
	PublicAllowed    bool               `json:"public_allowed"`
	PublicRequest    string             `json:"public_request,omitempty"`
	GitHubRepo       string             `json:"github_repo,omitempty"`
	GitHubConfirmed  bool               `json:"github_confirmed,omitempty"`
	Maintenance      *Outage            `json:"maintenance,omitempty"`
	Disabled         *Outage            `json:"disabled,omitempty"`
	LiveURL          string             `json:"live_url,omitempty"`
	LiveSince        *time.Time         `json:"live_since,omitempty"`
	Latest           *DeploymentSummary `json:"latest,omitempty"`
	People           *int               `json:"people"`
	ChecksDeployment string             `json:"checks_deployment,omitempty"`
	Checks           []CheckResult      `json:"checks,omitempty"`
	Packages         *LiveCheckView     `json:"packages,omitempty"` // the daily check of the live app
	Attention        []string           `json:"attention"`
	CreatedAt        time.Time          `json:"created_at"`
}
