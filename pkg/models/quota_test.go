package models

import "testing"

func intp(v int) *int { return &v }

func TestQuotaEffectiveLimits(t *testing.T) {
	d := DefaultQuotas
	var none *OrgQuota
	if got := none.EffectiveValues(d); got != d {
		t.Fatalf("no settings: %+v, want the defaults", got)
	}
	q := &OrgQuota{}
	q.Ceilings.Set(QuotaOrgProjects, intp(50))
	q.Limits.Set(QuotaOrgProjects, intp(80)) // above the ceiling: the ceiling wins
	q.Limits.Set(QuotaOrgBuilds, intp(3))
	q.Ceilings.Set(QuotaProjectBuilds, intp(Unlimited))
	q.Limits.Set(QuotaProjectBuilds, intp(1))
	got := q.EffectiveValues(d)
	want := QuotaValues{OrgProjects: 50, UserProjects: 10, UserPages: DefaultUserPages, OrgBuilds: 3, ProjectBuilds: 1}
	if got != want {
		t.Fatalf("effective = %+v, want %+v", got, want)
	}
	q.Ceilings.Set(QuotaOrgBuilds, intp(Unlimited))
	q.Limits.Set(QuotaOrgBuilds, nil)
	if got := q.Effective(d, QuotaOrgBuilds); got != Unlimited {
		t.Fatalf("an unlimited ceiling with no limit = %d, want unlimited", got)
	}
	q.Limits.Set(QuotaOrgBuilds, intp(Unlimited))
	q.Ceilings.Set(QuotaOrgBuilds, intp(7))
	if got := q.Effective(d, QuotaOrgBuilds); got != 7 {
		t.Fatalf("an unlimited limit under a ceiling of 7 = %d", got)
	}
}

func TestMemberLimitStaysUnderThePerUserCeiling(t *testing.T) {
	d := DefaultQuotas
	q := &OrgQuota{}
	q.Limits.Set(QuotaUserProjects, intp(4))
	if got := q.UserEffective(d, nil); got != 4 {
		t.Fatalf("no member override = %d, want the organization's 4", got)
	}
	if got := q.UserEffective(d, &MemberQuota{Projects: 8}); got != 8 {
		t.Fatalf("member override = %d, want 8 (replaces the org limit)", got)
	}
	if got := q.UserEffective(d, &MemberQuota{Projects: 25}); got != 10 {
		t.Fatalf("member override above the ceiling = %d, want the ceiling 10", got)
	}
	q.Ceilings.Set(QuotaUserProjects, intp(30))
	if got := q.UserEffective(d, &MemberQuota{Projects: 25}); got != 25 {
		t.Fatalf("after raising the ceiling = %d, want 25", got)
	}
}

func TestQuotaValueValidation(t *testing.T) {
	for _, c := range []struct {
		kind QuotaKind
		v    int
		ok   bool
	}{
		{QuotaOrgProjects, Unlimited, true},
		{QuotaOrgBuilds, Unlimited, true},
		{QuotaUserProjects, Unlimited, false},
		{QuotaProjectBuilds, Unlimited, false},
		{QuotaOrgProjects, 0, true},
		{QuotaOrgProjects, -2, false},
		{QuotaKind("disk"), 1, false},
	} {
		if err := c.kind.CheckValue(c.v); (err == nil) != c.ok {
			t.Errorf("%s=%d: err = %v, want ok=%v", c.kind, c.v, err, c.ok)
		}
	}
	if !AtMost(4, 5) || AtMost(5, 5) || !AtMost(1000, Unlimited) {
		t.Fatal("AtMost admits only usage under the limit")
	}
}

func TestDeploymentLanes(t *testing.T) {
	live := &Deployment{Branch: "main"}
	next := &Deployment{Branch: "main", Target: TargetNext}
	a := &Deployment{Branch: "feature-a", Target: TargetPreview}
	b := &Deployment{Branch: "feature-b", Target: TargetPreview}
	if DeploymentLane(live) != DeploymentLane(next) {
		t.Fatal("live and next share the production lane")
	}
	if DeploymentLane(a) == DeploymentLane(b) || DeploymentLane(a) == DeploymentLane(live) {
		t.Fatal("each preview branch has its own lane")
	}
}
