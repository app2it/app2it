package models

import "time"

// SCIM provisioning records (DECISIONS.md D33). app2it users are SCIM Users;
// SCIM Groups are stored and listed but grant nothing until teams exist.

// SCIMProfile is what the identity provider manages about a user beyond
// app2it's own record: its userName (which need not be the email address),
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
	Token     string     `json:"token"`
	BaseURL   string     `json:"base_url"`
	ExpiresAt *time.Time `json:"expires_at"` // nil never expires
}

// SCIMToken is one provisioning token's record (D82). Only the hash of the
// secret is stored; Prefix identifies it in lists.
type SCIMToken struct {
	ID         string     `json:"id"`
	Hash       string     `json:"-"`
	Prefix     string     `json:"prefix"`
	CreatedAt  time.Time  `json:"created_at"`
	CreatedBy  string     `json:"created_by"` // the admin's email
	ExpiresAt  *time.Time `json:"expires_at"` // nil never expires
	RevokedAt  *time.Time `json:"revoked_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

// SCIMTokenOverlap is how long earlier tokens keep working after a rotation,
// so the identity provider can be updated without failed pushes (D82).
const SCIMTokenOverlap = 24 * time.Hour

// SCIMTokenLifetimes are the expiry choices in days; 0 means never (D82).
var SCIMTokenLifetimes = []int{30, 90, 180, 365, 0}

// Active reports whether the token authenticates at t.
func (k *SCIMToken) Active(t time.Time) bool {
	return k.RevokedAt == nil && (k.ExpiresAt == nil || t.Before(*k.ExpiresAt))
}
