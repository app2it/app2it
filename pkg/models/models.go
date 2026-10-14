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
)

// Terminal reports whether no further transitions happen from this status.
func (s DeploymentStatus) Terminal() bool {
	return s == StatusReady || s == StatusFailed || s == StatusSkipped || s == StatusBuilt
}

// DeployOutcome is what the deployer records when a release finishes.
type DeployOutcome struct {
	Status      DeploymentStatus // StatusReady or StatusFailed
	FunctionARN string           // revision ARN on success
	URL         string           // endpoint URL on success
	Log         string           // full log: build output plus deploy steps
	Error       string           // set on failure
}

// BuildResult is what the builder records when a build finishes.
type BuildResult struct {
	Status          DeploymentStatus // StatusDeploying or StatusBuilt on success, StatusFailed otherwise
	Log             string
	ArtifactKey     string // set on success
	ArtifactVersion string // S3 object version, when the store is versioned
	Error           string // set on failure
}

// User is a developer account. Admins can manage users and access every project.
type User struct {
	ID        string    `json:"id" db:"id"`
	Email     string    `json:"email" db:"email"`
	Name      string    `json:"name" db:"name"`
	IsAdmin   bool      `json:"is_admin" db:"is_admin"`
	CreatedAt time.Time `json:"created_at" db:"created_at"`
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
}

// Project represents an application registered on the appit PaaS.
type Project struct {
	ID              string `json:"id" db:"id"`
	OwnerID         string `json:"owner_id" db:"owner_id"` // empty for projects created before auth
	Slug            string `json:"slug" db:"slug"`
	Name            string `json:"name" db:"name"`
	GitRepoPath     string `json:"git_repo_path" db:"git_repo_path"`
	DefaultBranch   string `json:"default_branch" db:"default_branch"`
	DatabaseEnabled bool   `json:"database_enabled" db:"database_enabled"`
	// ManualDeploy turns off deploy-on-push; deployments then only start from
	// an explicit deploy request. The zero value keeps auto-deploy on.
	ManualDeploy bool      `json:"manual_deploy" db:"manual_deploy"`
	CreatedAt    time.Time `json:"created_at" db:"created_at"`
	UpdatedAt    time.Time `json:"updated_at" db:"updated_at"`
}

// DeploymentTrigger records what started a deployment.
type DeploymentTrigger string

const (
	TriggerPush   DeploymentTrigger = "push"   // git push to the default branch
	TriggerManual DeploymentTrigger = "manual" // explicit deploy request (CLI, API, rollback)
)

// Deployment represents an immutable build and deployment event for a specific commit.
type Deployment struct {
	ID            string            `json:"id" db:"id"`
	ProjectID     string            `json:"project_id" db:"project_id"`
	CommitSHA     string            `json:"commit_sha" db:"commit_sha"`
	Branch        string            `json:"branch" db:"branch"` // empty when deployed by commit SHA
	Trigger       DeploymentTrigger `json:"trigger" db:"trigger"`
	Status        DeploymentStatus  `json:"status" db:"status"`
	BuildLog      string            `json:"build_log,omitempty" db:"build_log"`
	S3ArtifactKey string            `json:"s3_artifact_key,omitempty" db:"s3_artifact_key"`
	// ArtifactVersion is the S3 object version of the bundle (Web Functions
	// require versioned code).
	ArtifactVersion string     `json:"artifact_version,omitempty" db:"artifact_version"`
	FunctionARN     string     `json:"function_arn,omitempty" db:"function_arn"`
	DeployedURL     string     `json:"deployed_url" db:"deployed_url"`
	ErrorMessage    string     `json:"error_message,omitempty" db:"error_message"`
	CreatedAt       time.Time  `json:"created_at" db:"created_at"`
	StartedAt       *time.Time `json:"started_at,omitempty" db:"started_at"` // when a worker claimed it
	CompletedAt     *time.Time `json:"completed_at,omitempty" db:"completed_at"`
}

// EnvVar represents an environment variable attached to a project.
type EnvVar struct {
	ID        string `json:"id" db:"id"`
	ProjectID string `json:"project_id" db:"project_id"`
	Key       string `json:"key" db:"key"`
	Value     string `json:"value" db:"value"`
	IsSecret  bool   `json:"is_secret" db:"is_secret"`
}

// DatabaseResource represents a logical database provisioned in Amazon Aurora Serverless v2.
type DatabaseResource struct {
	ID            string    `json:"id" db:"id"`
	ProjectID     string    `json:"project_id" db:"project_id"`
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
}

// EnvVarView is how the API shows a variable: secret values are never
// returned (DECISIONS.md D16).
type EnvVarView struct {
	Key    string `json:"key"`
	Value  string `json:"value,omitempty"`
	Secret bool   `json:"secret"`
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
}

// CreateProjectRequest is the body of POST /api/projects. Slug defaults to
// one derived from Name.
type CreateProjectRequest struct {
	Name string `json:"name"`
	Slug string `json:"slug,omitempty"`
}

// ProjectInfo is a project as returned by the API, with its git remote URL.
type ProjectInfo struct {
	Project
	GitURL string `json:"git_url"`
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

// AppitManifest models the optional `appit.toml` project manifest file
// (DECISIONS.md D11).
type AppitManifest struct {
	Project struct {
		Name string `toml:"name"` // informational
	} `toml:"project"`
	Build struct {
		Command string `toml:"command"` // replaces the package manager's "run build"
	} `toml:"build"`
	Run struct {
		Entry string `toml:"entry"` // file the Web Functions runtime imports
	} `toml:"run"`
	Database struct {
		Enabled bool `toml:"enabled"` // Phase 5
	} `toml:"database"`
}
