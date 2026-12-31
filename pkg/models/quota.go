package models

import (
	"fmt"
	"time"
)

// Quotas. A limit is a count, or
// Unlimited. In an override, nil means "inherit".

// Unlimited is the stored value of a limit with no maximum. Only the
// organization-scope kinds may be unlimited.
const Unlimited = -1

// QuotaKind names one of the enforced limits.
type QuotaKind string

const (
	QuotaOrgProjects       QuotaKind = "org_projects"   // non-deleted projects in an organization
	QuotaUserProjects      QuotaKind = "user_projects"  // projects a user owns in an organization
	QuotaUserPages         QuotaKind = "user_pages"     // pages a user owns in an organization
	QuotaOrgBuilds         QuotaKind = "org_builds"     // active builds in an organization
	QuotaProjectBuilds     QuotaKind = "project_builds" // active builds of a project
	DefaultOrgProjects               = 100
	DefaultUserProjects              = 10
	DefaultUserPages                 = 100
	DefaultOrgBuilds                 = 5
	DefaultProjectBuilds             = 2
	maxQuotaValue                    = 1_000_000
	QuotaWaitBuildCapacity           = "waiting for build capacity"
)

// QuotaKinds lists every kind in display order.
var QuotaKinds = []QuotaKind{QuotaOrgProjects, QuotaUserProjects, QuotaUserPages, QuotaOrgBuilds, QuotaProjectBuilds}

// Valid reports whether k is a known kind.
func (k QuotaKind) Valid() bool {
	switch k {
	case QuotaOrgProjects, QuotaUserProjects, QuotaUserPages, QuotaOrgBuilds, QuotaProjectBuilds:
		return true
	}
	return false
}

// AllowsUnlimited reports whether k may be set to Unlimited.
func (k QuotaKind) AllowsUnlimited() bool { return k == QuotaOrgProjects || k == QuotaOrgBuilds }

// CheckValue validates v as a value for k.
func (k QuotaKind) CheckValue(v int) error {
	switch {
	case !k.Valid():
		return fmt.Errorf("unknown quota %q", k)
	case v == Unlimited && !k.AllowsUnlimited():
		return fmt.Errorf("%s cannot be unlimited", k)
	case v < Unlimited || v > maxQuotaValue:
		return fmt.Errorf("%s must be between 0 and %d", k, maxQuotaValue)
	}
	return nil
}

// QuotaValues holds one value per kind.
type QuotaValues struct {
	OrgProjects   int `json:"org_projects"`
	UserProjects  int `json:"user_projects"`
	UserPages     int `json:"user_pages"`
	OrgBuilds     int `json:"org_builds"`
	ProjectBuilds int `json:"project_builds"`
}

// DefaultQuotas are the installation defaults before an admin changes them.
var DefaultQuotas = QuotaValues{DefaultOrgProjects, DefaultUserProjects, DefaultUserPages, DefaultOrgBuilds, DefaultProjectBuilds}

// Get returns the value for k.
func (v QuotaValues) Get(k QuotaKind) int {
	switch k {
	case QuotaOrgProjects:
		return v.OrgProjects
	case QuotaUserProjects:
		return v.UserProjects
	case QuotaUserPages:
		return v.UserPages
	case QuotaOrgBuilds:
		return v.OrgBuilds
	default:
		return v.ProjectBuilds
	}
}

// Check validates every value.
func (v QuotaValues) Check() error {
	for _, k := range QuotaKinds {
		if err := k.CheckValue(v.Get(k)); err != nil {
			return err
		}
	}
	return nil
}

// QuotaOverrides holds optional values; nil inherits.
type QuotaOverrides struct {
	OrgProjects   *int `json:"org_projects"`
	UserProjects  *int `json:"user_projects"`
	UserPages     *int `json:"user_pages"`
	OrgBuilds     *int `json:"org_builds"`
	ProjectBuilds *int `json:"project_builds"`
}

// Get returns the override for k, or nil.
func (o QuotaOverrides) Get(k QuotaKind) *int {
	switch k {
	case QuotaOrgProjects:
		return o.OrgProjects
	case QuotaUserProjects:
		return o.UserProjects
	case QuotaUserPages:
		return o.UserPages
	case QuotaOrgBuilds:
		return o.OrgBuilds
	default:
		return o.ProjectBuilds
	}
}

// Set sets (or, with nil, clears) the override for k.
func (o *QuotaOverrides) Set(k QuotaKind, v *int) {
	switch k {
	case QuotaOrgProjects:
		o.OrgProjects = v
	case QuotaUserProjects:
		o.UserProjects = v
	case QuotaUserPages:
		o.UserPages = v
	case QuotaOrgBuilds:
		o.OrgBuilds = v
	default:
		o.ProjectBuilds = v
	}
}

// Check validates every set value.
func (o QuotaOverrides) Check() error {
	for _, k := range QuotaKinds {
		if v := o.Get(k); v != nil {
			if err := k.CheckValue(*v); err != nil {
				return err
			}
		}
	}
	return nil
}

// OrgQuota is an organization's quota settings: Ceilings are set by platform
// admins (nil inherits the installation default) and Limits by organization
// owners within them.
type OrgQuota struct {
	OrgID     string         `json:"org_id"`
	Ceilings  QuotaOverrides `json:"ceilings"`
	Limits    QuotaOverrides `json:"limits"`
	UpdatedAt time.Time      `json:"updated_at"`
}

// MemberQuota is one member's owned-project limit in an organization.
type MemberQuota struct {
	OrgID    string `json:"org_id"`
	UserID   string `json:"user_id"`
	Email    string `json:"email,omitempty"`
	Projects int    `json:"projects"`
}

// AtMost reports whether used is under limit, so one more is admitted.
func AtMost(used, limit int) bool { return limit == Unlimited || used < limit }

// lower returns the smaller limit, treating Unlimited as infinite.
func lower(a, b int) int {
	switch {
	case a == Unlimited:
		return b
	case b == Unlimited:
		return a
	case a < b:
		return a
	}
	return b
}

// Ceiling is the admin ceiling for k: the organization's, else the default.
func (q *OrgQuota) Ceiling(defaults QuotaValues, k QuotaKind) int {
	if q != nil {
		if v := q.Ceilings.Get(k); v != nil {
			return *v
		}
	}
	return defaults.Get(k)
}

// Effective is the enforced limit for k: the owner's limit, never above the
// ceiling. For QuotaUserProjects it is the organization-wide per-user limit;
// see UserEffective for one member.
func (q *OrgQuota) Effective(defaults QuotaValues, k QuotaKind) int {
	ceiling := q.Ceiling(defaults, k)
	if q != nil {
		if v := q.Limits.Get(k); v != nil {
			return lower(ceiling, *v)
		}
	}
	return ceiling
}

// UserEffective is a member's owned-project limit: their own limit when set,
// else the organization's per-user limit, never above the per-user ceiling.
func (q *OrgQuota) UserEffective(defaults QuotaValues, member *MemberQuota) int {
	if member == nil {
		return q.Effective(defaults, QuotaUserProjects)
	}
	return lower(q.Ceiling(defaults, QuotaUserProjects), member.Projects)
}

// EffectiveValues returns every effective limit.
func (q *OrgQuota) EffectiveValues(defaults QuotaValues) QuotaValues {
	return QuotaValues{
		OrgProjects:   q.Effective(defaults, QuotaOrgProjects),
		UserProjects:  q.Effective(defaults, QuotaUserProjects),
		UserPages:     q.Effective(defaults, QuotaUserPages),
		OrgBuilds:     q.Effective(defaults, QuotaOrgBuilds),
		ProjectBuilds: q.Effective(defaults, QuotaProjectBuilds),
	}
}

// QuotaError reports that an admission would exceed a limit.
type QuotaError struct {
	Kind  QuotaKind `json:"kind"`
	Limit int       `json:"limit"`
	Used  int       `json:"used"`
	Scope string    `json:"scope"` // the organization slug, or the user's email
}

func (e *QuotaError) Error() string {
	switch e.Kind {
	case QuotaUserProjects:
		return fmt.Sprintf("%s already owns %d of %d allowed projects in this organization", e.Scope, e.Used, e.Limit)
	case QuotaUserPages:
		return fmt.Sprintf("%s already owns %d of %d allowed pages in this organization", e.Scope, e.Used, e.Limit)
	case QuotaOrgProjects:
		return fmt.Sprintf("organization %s has %d of %d allowed projects", e.Scope, e.Used, e.Limit)
	}
	return fmt.Sprintf("%s limit %d reached (%d in use)", e.Kind, e.Limit, e.Used)
}

// QuotaUsage is current usage in one organization.
type QuotaUsage struct {
	Projects        int            `json:"projects"`
	ActiveBuilds    int            `json:"active_builds"`
	OwnedByUser     map[string]int `json:"owned_by_user"`     // user ID -> owned projects here
	BuildsByProject map[string]int `json:"builds_by_project"` // project ID -> active builds
}

// DeploymentLane is the build lane of d: each preview branch has its
// own lane; everything else shares the production lane.
func DeploymentLane(d *Deployment) string {
	if d.Target == TargetPreview {
		return "preview:" + d.Branch
	}
	return "production"
}
