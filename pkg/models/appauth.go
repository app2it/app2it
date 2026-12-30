package models

import (
	"regexp"
	"time"
)

// App2it-managed authentication (
// docs/design/app2it-managed-authentication.md).

// DefaultAppRole is the role of a grant without one, and of a visitor whose
// access comes only from a project management role.
const DefaultAppRole = "user"

// App grant subjects.
const (
	AppGrantTeam = "team"
	AppGrantUser = "user"
)

var appRolePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,39}$`)

// ValidAppRole reports whether s is an app role name: a lowercase letter,
// then up to 39 lowercase letters, digits, "_" or "-".
func ValidAppRole(s string) bool { return appRolePattern.MatchString(s) }

// AppGrant gives a team (of the project's organization) or a user access to
// a protected project, with an app-defined role name.
type AppGrant struct {
	ProjectID   string    `json:"project_id"`
	SubjectType string    `json:"subject_type"` // AppGrantTeam or AppGrantUser
	SubjectID   string    `json:"subject_id"`
	Role        string    `json:"role"`
	CreatedAt   time.Time `json:"created_at"`
}

// AppAuthPolicy is a project's protection setting and its grants, ordered by
// subject type, subject ID and role.
type AppAuthPolicy struct {
	ProjectID string      `json:"project_id"`
	Protected bool        `json:"protected"`
	Grants    []*AppGrant `json:"grants"`
}

// AppAuthRequest is one sign-in to a protected host. /_app2it/start creates
// it; /auth/app/authorize binds it to a user and a one-time code;
// /_app2it/callback consumes the code. Only hashes of the state value and
// the code are stored.
type AppAuthRequest struct {
	ID               string
	ProjectID        string
	Host             string
	Next             string
	StateHash        string
	CreatedAt        time.Time
	ExpiresAt        time.Time // the whole transaction
	UserID           string    // set by authorize
	SessionID        string
	SessionExpiresAt time.Time // the app2it session's absolute expiry
	CodeHash         string
	CodeExpiresAt    time.Time
}

// AppAuthKey is an ES256 token-signing key. PrivateKey is a PKCS#8 PEM
// block. A key signs tokens from ActiveFrom until a newer key is active.
type AppAuthKey struct {
	ID         string // the JWT "kid"
	PrivateKey string
	CreatedAt  time.Time
	ActiveFrom time.Time
}

// Audit actions of app2it-managed authentication.
const (
	AuditDeployChecksFailed     = "deploy.checks_failed"
	AuditDeployChecksOverridden = "deploy.checks_overridden"
	AuditProjectPublicAllow     = "project.public_allow"
	AuditProjectPublicRevoke    = "project.public_revoke"
	AuditProjectPublicRequest   = "project.public_request"
	AuditProjectPublicDecline   = "project.public_decline"
	AuditAppProtect             = "app.protect"
	AuditAppUnprotect           = "app.unprotect"
	AuditAppGrantSet            = "app.grant.set"
	AuditAppGrantRemove         = "app.grant.remove"
	AuditAppSignIn              = "app.signin"
	AuditAppSignInDenied        = "app.signin.denied"
	AuditAppLogout              = "app.logout"
	AuditAppKeyRotate           = "app.key.rotate"
	AuditAppSealKeyRotate       = "app.sealkey.rotate"
)
