package models

import "time"

// SCIM provisioning records (DECISIONS.md D33). appit users are SCIM Users;
// SCIM Groups are stored and listed but grant nothing until teams exist.

// SCIMProfile is what the identity provider manages about a user beyond
// appit's own record: its userName (which need not be the email address),
// its own ID for the user, and name parts.
type SCIMProfile struct {
	UserID     string
	UserName   string
	ExternalID string
	GivenName  string
	FamilyName string
}

// SCIMGroup is a group pushed by the identity provider.
type SCIMGroup struct {
	ID          string
	DisplayName string
	ExternalID  string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	MemberIDs   []string // user IDs, sorted
}

// Settings keys (store.GetSetting).
const (
	SettingSCIMTokenHash  = "scim_token_hash"
	SettingAuditExportSeq = "audit_export_seq" // last audit event exported
)

// Audit actions of provisioning. Admin actions on users reuse the user.*
// actions with the actor "scim".
const (
	AuditUserUpdate      = "user.update"
	AuditSCIMTokenRotate = "scim.token.rotate"
	AuditSCIMTokenRevoke = "scim.token.revoke"
	AuditGroupCreate     = "group.create"
	AuditGroupUpdate     = "group.update"
	AuditGroupDelete     = "group.delete"
)

// SCIMTokenResponse is returned once by POST /api/admin/scim/token.
type SCIMTokenResponse struct {
	Token   string `json:"token"`
	BaseURL string `json:"base_url"`
}
