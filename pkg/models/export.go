package models

import "time"

// ProjectExport is POST /api/projects/{slug}/export: a project's settings and
// history, for taking it elsewhere. It never holds a variable's value, a
// password or a log.
type ProjectExport struct {
	FormatVersion int       `json:"format_version"` // 1
	ExportedAt    time.Time `json:"exported_at"`

	Slug          string    `json:"slug"`
	Name          string    `json:"name"`
	Organization  string    `json:"organization"`
	Owner         string    `json:"owner,omitempty"` // email address
	CreatedAt     time.Time `json:"created_at"`
	DefaultBranch string    `json:"default_branch"`
	RootDir       string    `json:"root_dir,omitempty"`
	GitHubRepo    string    `json:"github_repo,omitempty"`
	ManualDeploy  bool      `json:"manual_deploy"`
	VerifyFirst   bool      `json:"verify_first"`
	PublicReason  string    `json:"public_reason,omitempty"` // why it may be public

	HasDatabase bool               `json:"has_database"`
	Environment []ExportVariable   `json:"environment"`
	Jobs        []ExportJob        `json:"jobs"`
	Previews    []string           `json:"previews"`    // branches
	TeamAccess  []ExportTeamAccess `json:"team_access"` // who can work on the project
	AppSignIn   ExportAppSignIn    `json:"app_sign_in"` // who can use the app
	Deployments []ExportDeployment `json:"deployments"`
}

// ExportVariable is an environment variable's name, without its value.
type ExportVariable struct {
	Key    string `json:"key"`
	Secret bool   `json:"secret"`
	For    string `json:"for"` // "build", "app" or "both"
}

// ExportJob is a scheduled job of the live release.
type ExportJob struct {
	Name           string `json:"name"`
	Schedule       string `json:"schedule"`
	Path           string `json:"path"`
	TimeoutSeconds int    `json:"timeout_seconds"`
}

// ExportTeamAccess is a team's role on the project.
type ExportTeamAccess struct {
	Team string `json:"team"`
	Role string `json:"role"`
}

// ExportAppSignIn is the app's app2it sign-in setting.
type ExportAppSignIn struct {
	Required bool             `json:"required"`
	Grants   []ExportAppGrant `json:"grants"`
}

// ExportAppGrant lets a team (slug) or user (email address) use the app.
type ExportAppGrant struct {
	Type string `json:"type"` // AppGrantTeam or AppGrantUser
	Name string `json:"name"`
	Role string `json:"role"`
}

// ExportDeployment is one deployment, without its log.
type ExportDeployment struct {
	ID          string            `json:"id"`
	Commit      string            `json:"commit"`
	Branch      string            `json:"branch"`
	Trigger     DeploymentTrigger `json:"trigger"`
	Target      string            `json:"target"`
	Status      DeploymentStatus  `json:"status"`
	Runtime     string            `json:"runtime,omitempty"`
	CreatedAt   time.Time         `json:"created_at"`
	CompletedAt *time.Time        `json:"completed_at,omitempty"`
}

// BackupRetentionDays is how long S3 keeps old versions of bundles and
// repository backups (infra/aws/main.tf and backups.tf).
const BackupRetentionDays = 30

// DeletedProject is one entry of GET /api/admin/projects/deleted.
type DeletedProject struct {
	ID        string    `json:"id"`
	Slug      string    `json:"slug"` // the name it had
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
	DeletedAt time.Time `json:"deleted_at"`
	DeletedBy string    `json:"deleted_by,omitempty"` // email address, or the user ID
	Reason    string    `json:"reason,omitempty"`
	// CleanedAt is when everything live was gone; nil while cleanup runs.
	CleanedAt *time.Time `json:"cleaned_at,omitempty"`
	// BackupsExpireAt is about when S3 drops the last backup copies. Nil
	// until cleanup ends.
	BackupsExpireAt *time.Time `json:"backups_expire_at,omitempty"`
}
