package models

import "time"

// Organizations, teams and roles (DECISIONS.md D36,
// docs/design/organizations.md).

// DefaultOrgID is the organization every user and project starts in.
const DefaultOrgID = "org_default"

// Org roles.
const (
	OrgRoleOwner  = "owner"
	OrgRoleMember = "member"
)

// Organization is a business unit inside the installation.
type Organization struct {
	ID        string    `json:"id"`
	Slug      string    `json:"slug"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

// OrgMembership is a user's role in an organization.
type OrgMembership struct {
	OrgID  string `json:"org_id"`
	UserID string `json:"user_id"`
	Email  string `json:"email,omitempty"` // filled by the API
	Role   string `json:"role"`
}

// Team is a group of users in one organization. A team linked to a SCIM
// group takes its members from that group.
type Team struct {
	ID          string    `json:"id"`
	OrgID       string    `json:"org_id"`
	Slug        string    `json:"slug"`
	Name        string    `json:"name"`
	SCIMGroupID string    `json:"scim_group_id,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	MemberIDs   []string  `json:"member_ids"` // effective members, sorted
}

// ProjectRole is a user's or team's role on a project, from least to most.
type ProjectRole int

const (
	RoleNone ProjectRole = iota
	RoleViewer
	RoleBuilder
	RoleMaintainer
	RoleOwner
)

var roleNames = []string{"none", "viewer", "builder", "maintainer", "owner"}

func (r ProjectRole) String() string {
	if int(r) < len(roleNames) {
		return roleNames[r]
	}
	return "unknown"
}

// ParseGrantRole parses a role a team may be granted (not owner).
func ParseGrantRole(s string) (ProjectRole, bool) {
	switch s {
	case "viewer":
		return RoleViewer, true
	case "builder", "developer": // the role's earlier name, for existing scripts (D96)
		return RoleBuilder, true
	case "maintainer":
		return RoleMaintainer, true
	}
	return RoleNone, false
}

// ProjectGrant gives a team a role on a project.
type ProjectGrant struct {
	ProjectID string `json:"project_id"`
	TeamID    string `json:"team_id"`
	Role      string `json:"role"`
}

// Audit actions of organizations and access.
const (
	AuditOrgCreate       = "org.create"
	AuditOrgMemberSet    = "org.member.set"
	AuditOrgMemberRemove = "org.member.remove"
	AuditTeamCreate      = "team.create"
	AuditTeamDelete      = "team.delete"
	AuditTeamMemberAdd   = "team.member.add"
	AuditTeamMemberRm    = "team.member.remove"
	AuditTeamLink        = "team.link"
	AuditAccessGrant     = "access.grant"
	AuditServiceCreate   = "service.create"
	AuditAccessRevoke    = "access.revoke"
)

// ServiceAccountRequest is the body of POST /api/orgs/{org}/service-accounts.
type ServiceAccountRequest struct {
	Name string `json:"name"`
}
