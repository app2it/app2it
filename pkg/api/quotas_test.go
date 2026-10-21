package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/models"
)

func TestQuotaAPI(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	admin, orgOwner, member := withToken(f.h, f.adminToken), withToken(f.h, f.other), withToken(f.h, f.owner)
	status := func(h http.Handler, method, path, body string) int { return do(h, method, path, body).Code }

	decode[OrgInfo](t, do(admin, http.MethodPost, "/api/orgs", `{"slug":"payments","name":"Payments"}`), http.StatusCreated)
	decode[models.OrgMembership](t, do(admin, http.MethodPut, "/api/orgs/payments/members/other@example.com", `{"role":"owner"}`), http.StatusOK)
	decode[models.OrgMembership](t, do(admin, http.MethodPut, "/api/orgs/payments/members/owner@example.com", `{}`), http.StatusOK)

	// Owners and admins read quotas; plain members do not.
	q := decode[OrgQuotaInfo](t, do(orgOwner, http.MethodGet, "/api/orgs/payments/quota", ""), http.StatusOK)
	if q.Effective != models.DefaultQuotas || q.Ceilings != models.DefaultQuotas || q.CanSetCeilings || q.CeilingOverrides != nil {
		t.Fatalf("owner's quota view = %+v", q)
	}
	if c := status(member, http.MethodGet, "/api/orgs/payments/quota", ""); c != http.StatusForbidden {
		t.Fatalf("member reading quotas: %d", c)
	}

	// Owners set limits within ceilings, never ceilings.
	if c := status(orgOwner, http.MethodPut, "/api/orgs/payments/quota", `{"limits":{},"ceilings":{"org_projects":500}}`); c != http.StatusForbidden {
		t.Fatalf("owner setting a ceiling: %d", c)
	}
	if r := do(orgOwner, http.MethodPut, "/api/orgs/payments/quota", `{"limits":{"org_projects":200}}`); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "above its ceiling") {
		t.Fatalf("limit above the ceiling: %d %s", r.Code, r.Body)
	}
	if c := status(orgOwner, http.MethodPut, "/api/orgs/payments/quota", `{"limits":{"project_builds":-1}}`); c != http.StatusBadRequest {
		t.Fatalf("unlimited per-project builds: %d", c)
	}
	q = decode[OrgQuotaInfo](t, do(orgOwner, http.MethodPut, "/api/orgs/payments/quota", `{"limits":{"org_projects":1}}`), http.StatusOK)
	if q.Effective.OrgProjects != 1 || *q.Limits.OrgProjects != 1 {
		t.Fatalf("after setting a limit: %+v", q)
	}

	// Creation over the limit is a 409 that names the limit.
	decode[models.ProjectInfo](t, do(orgOwner, http.MethodPost, "/api/projects", `{"name":"Pay API","slug":"pay-api","org":"payments"}`), http.StatusCreated)
	denied := decode[quotaDenied](t, do(orgOwner, http.MethodPost, "/api/projects", `{"name":"Pay Web","slug":"pay-web","org":"payments"}`), http.StatusConflict)
	if denied.Quota == nil || denied.Quota.Kind != models.QuotaOrgProjects || denied.Quota.Limit != 1 || !strings.Contains(denied.Error, "payments") {
		t.Fatalf("denial = %+v", denied)
	}

	// Admins set ceilings; an owner's limit above a lowered ceiling is capped.
	q = decode[OrgQuotaInfo](t, do(admin, http.MethodPut, "/api/orgs/payments/quota", `{"limits":{},"ceilings":{"org_projects":-1,"user_projects":20}}`), http.StatusOK)
	if q.Effective.OrgProjects != models.Unlimited || q.Ceilings.UserProjects != 20 || !q.CanSetCeilings || q.CeilingOverrides == nil {
		t.Fatalf("admin's quota view = %+v", q)
	}

	// Member limits replace the per-user limit, within the per-user ceiling.
	if r := do(orgOwner, http.MethodPut, "/api/orgs/payments/quota/members/owner@example.com", `{"projects":21}`); r.Code != http.StatusBadRequest {
		t.Fatalf("member limit above the ceiling: %d %s", r.Code, r.Body)
	}
	if c := status(orgOwner, http.MethodPut, "/api/orgs/payments/quota/members/admin@example.com", `{"projects":1}`); c != http.StatusNotFound {
		t.Fatalf("member limit for a non-member: %d", c)
	}
	q = decode[OrgQuotaInfo](t, do(orgOwner, http.MethodPut, "/api/orgs/payments/quota/members/owner@example.com", `{"projects":0}`), http.StatusOK)
	var found bool
	for _, m := range q.Members {
		if m.Email == "owner@example.com" {
			found = m.Limit == 0 && m.MemberLimit != nil && *m.MemberLimit == 0
		}
	}
	if !found {
		t.Fatalf("members = %+v", q.Members)
	}
	denied = decode[quotaDenied](t, do(member, http.MethodPost, "/api/projects", `{"name":"Mine","slug":"mine","org":"payments"}`), http.StatusConflict)
	if denied.Quota.Kind != models.QuotaUserProjects || denied.Quota.Scope != "owner@example.com" {
		t.Fatalf("member denial = %+v", denied)
	}
	decode[OrgQuotaInfo](t, do(orgOwner, http.MethodDelete, "/api/orgs/payments/quota/members/owner@example.com", ""), http.StatusOK)
	decode[models.ProjectInfo](t, do(member, http.MethodPost, "/api/projects", `{"name":"Mine","slug":"mine","org":"payments"}`), http.StatusCreated)

	// Platform defaults are admin-only.
	if c := status(orgOwner, http.MethodGet, "/api/admin/quotas", ""); c != http.StatusForbidden {
		t.Fatalf("non-admin reading platform quotas: %d", c)
	}
	if c := status(admin, http.MethodPut, "/api/admin/quotas/defaults", `{"org_projects":100,"user_projects":-1,"org_builds":5,"project_builds":2}`); c != http.StatusBadRequest {
		t.Fatalf("unlimited per-user default: %d", c)
	}
	all := decode[AdminQuotas](t, do(admin, http.MethodPut, "/api/admin/quotas/defaults", `{"org_projects":50,"user_projects":5,"org_builds":3,"project_builds":1}`), http.StatusOK)
	if all.Defaults.OrgProjects != 50 || len(all.Orgs) < 2 {
		t.Fatalf("admin quotas = %+v", all)
	}

	events, _ := f.st.ListAuditEvents(context.Background(), 0, 1000)
	actions := map[string]int{}
	for _, ev := range events {
		actions[ev.Action]++
	}
	if actions[models.AuditQuotaOrg] != 2 || actions[models.AuditQuotaMember] != 2 || actions[models.AuditQuotaDefaults] != 1 {
		t.Fatalf("quota audit events = %v", actions)
	}
}

func TestQueuedDeploymentsExplainCapacityWaits(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	ctx := context.Background()
	owner := withToken(f.h, f.owner)
	p := decode[models.ProjectInfo](t, do(owner, http.MethodPost, "/api/projects", `{"name":"Web","slug":"web"}`), http.StatusCreated)
	q, _ := f.st.GetOrgQuota(ctx, models.DefaultOrgID)
	one := 1
	q.Limits.ProjectBuilds = &one
	if err := f.st.SetOrgQuota(ctx, q, &models.AuditEvent{ID: "evt_q", Action: models.AuditQuotaOrg}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for i, d := range []*models.Deployment{
		{ID: "live", ProjectID: p.ID, Branch: "main", Trigger: models.TriggerManual, Status: models.StatusQueued, CreatedAt: now},
		{ID: "pv", ProjectID: p.ID, Branch: "feature", Target: models.TargetPreview, Trigger: models.TriggerPush, Status: models.StatusQueued, CreatedAt: now.Add(time.Second)},
	} {
		if err := f.st.CreateDeployment(ctx, d); err != nil {
			t.Fatal(i, err)
		}
	}
	if _, err := f.st.ClaimNextDeployment(ctx); err != nil {
		t.Fatal(err)
	}
	deps := decode[[]models.Deployment](t, do(owner, http.MethodGet, "/api/projects/web/deployments", ""), http.StatusOK)
	for _, d := range deps {
		switch d.ID {
		case "pv":
			if !strings.Contains(d.WaitReason, "the project is running 1 of 1 builds") {
				t.Fatalf("queued preview wait reason = %q", d.WaitReason)
			}
		case "live":
			if d.WaitReason != "" {
				t.Fatalf("running build has a wait reason: %q", d.WaitReason)
			}
		}
	}
}

func TestAllowanceAndProjectActivity(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	ctx := context.Background()
	owner := withToken(f.h, f.owner)
	p := decode[models.ProjectInfo](t, do(owner, http.MethodPost, "/api/projects", `{"name":"Web","slug":"web"}`), http.StatusCreated)
	a := decode[Allowance](t, do(owner, http.MethodGet, "/api/orgs/default/allowance", ""), http.StatusOK)
	if a.OwnedLimit != 10 || a.Owned < 1 || a.ProjectsLimit != 100 || a.BuildsLimit != 5 {
		t.Fatalf("allowance = %+v", a)
	}
	if c := do(owner, http.MethodGet, "/api/orgs/nowhere/allowance", "").Code; c != http.StatusNotFound {
		t.Fatalf("allowance for an unknown org: %d", c)
	}

	now := time.Now()
	live := &models.Deployment{ID: "d1", ProjectID: p.ID, Branch: "main", Status: models.StatusReady, DeployedURL: "https://web.example.test", CreatedAt: now}
	pv := &models.Deployment{ID: "d2", ProjectID: p.ID, Branch: "feature", Target: models.TargetPreview, Status: models.StatusReady, DeployedURL: "https://web--feature.example.test", CreatedAt: now.Add(time.Second)}
	for _, d := range []*models.Deployment{live, pv} {
		if err := f.st.CreateDeployment(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	got := decode[models.ProjectInfo](t, do(owner, http.MethodGet, "/api/projects/web", ""), http.StatusOK)
	if got.Latest == nil || got.Latest.ID != "d2" || got.LiveURL != "https://web.example.test" {
		t.Fatalf("activity = %+v, %q; want the newest deployment and the live (not preview) URL", got.Latest, got.LiveURL)
	}
}
