package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/appit-platform/appit/pkg/models"
)

func TestOrganizationSCIMGroupDirectory(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	admin := withToken(f.h, f.adminToken)
	path := "/api/orgs/default/scim-groups"
	if groups := decode[[]map[string]any](t, do(admin, http.MethodGet, path, ""), http.StatusOK); groups == nil || len(groups) != 0 {
		t.Fatalf("empty directory = %#v", groups)
	}
	ctx := context.Background()
	user, err := f.st.GetUserByEmail(ctx, "owner@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.CreateSCIMGroup(ctx, &models.SCIMGroup{ID: "grp_directory", DisplayName: "Okta Viewers", ExternalID: "private-external-id", MemberIDs: []string{user.ID}}); err != nil {
		t.Fatal(err)
	}
	groups := decode[[]map[string]any](t, do(admin, http.MethodGet, path, ""), http.StatusOK)
	if len(groups) != 1 || len(groups[0]) != 2 || groups[0]["id"] != "grp_directory" || groups[0]["display_name"] != "Okta Viewers" {
		t.Fatalf("directory must contain IDs and names only: %#v", groups)
	}
	member := withToken(f.h, f.owner)
	if rec := do(member, http.MethodGet, path, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("ordinary member directory: %d %s", rec.Code, rec.Body)
	}
	decode[OrgInfo](t, do(admin, http.MethodPost, "/api/orgs", `{"slug":"private-org"}`), http.StatusCreated)
	if rec := do(member, http.MethodGet, "/api/orgs/private-org/scim-groups", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("outsider directory: %d %s", rec.Code, rec.Body)
	}
	decode[models.OrgMembership](t, do(admin, http.MethodPut, "/api/orgs/default/members/owner@example.com", `{"role":"owner"}`), http.StatusOK)
	decode[[]map[string]any](t, do(member, http.MethodGet, path, ""), http.StatusOK)
	decode[TeamInfo](t, do(admin, http.MethodPost, "/api/orgs/default/teams", `{"slug":"viewers"}`), http.StatusCreated)
	linked := do(member, http.MethodPut, "/api/orgs/default/teams/viewers/scim-group", `{"group":"grp_directory"}`)
	info := decode[map[string]any](t, linked, http.StatusOK)
	if info["scim_group_name"] != "Okta Viewers" {
		t.Fatalf("linked group name: %#v", info)
	}
}

// TestOrganizationRoles walks the role matrix of docs/design/organizations.md:
// "other" owns the payments organization and its project; "owner" (the
// fixture's demo owner) reaches it only through a team grant.
func TestOrganizationRoles(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	ctx := context.Background()
	admin, other, dev := withToken(f.h, f.adminToken), withToken(f.h, f.other), withToken(f.h, f.owner)
	internal := NewInternalHandler(f.st, "")
	gitAuth := func(action string) int {
		body, _ := json.Marshal(models.AuthorizeRequest{Token: f.owner, Slug: "pay-api", Action: action})
		return do(internal, http.MethodPost, "/internal/authorize", string(body)).Code
	}
	status := func(h http.Handler, method, path, body string) int { return do(h, method, path, body).Code }

	// Admins create organizations; others cannot.
	if c := status(other, http.MethodPost, "/api/orgs", `{"slug":"payments"}`); c != http.StatusForbidden {
		t.Fatalf("non-admin create org: %d", c)
	}
	decode[OrgInfo](t, do(admin, http.MethodPost, "/api/orgs", `{"slug":"payments","name":"Payments"}`), http.StatusCreated)
	if c := status(other, http.MethodGet, "/api/orgs/payments", ""); c != http.StatusNotFound {
		t.Fatalf("non-member sees the org: %d", c)
	}
	decode[models.OrgMembership](t, do(admin, http.MethodPut, "/api/orgs/payments/members/other@example.com", `{"role":"owner"}`), http.StatusOK)

	// Org owners manage their org, not others.
	if c := status(other, http.MethodPost, "/api/orgs/default/teams", `{"slug":"x"}`); c != http.StatusForbidden {
		t.Fatalf("member creating a team in default: %d", c)
	}
	decode[TeamInfo](t, do(other, http.MethodPost, "/api/orgs/payments/teams", `{"slug":"checkout","name":"Checkout"}`), http.StatusCreated)
	created := decode[models.ProjectInfo](t, do(other, http.MethodPost, "/api/projects", `{"name":"Pay API","slug":"pay-api","org":"payments"}`), http.StatusCreated)
	if created.Role != "owner" {
		t.Fatalf("creator's role = %q", created.Role)
	}
	if c := status(dev, http.MethodPost, "/api/projects", `{"name":"x","org":"payments"}`); c != http.StatusForbidden {
		t.Fatalf("non-member created a project in payments: %d", c)
	}
	if c := status(dev, http.MethodGet, "/api/projects/pay-api", ""); c != http.StatusNotFound {
		t.Fatalf("no role: %d, want 404", c)
	}
	if c := gitAuth(models.GitRead); c != http.StatusNotFound {
		t.Fatalf("git read without a role: %d", c)
	}

	// A team member must be in the organization.
	if c := status(other, http.MethodPut, "/api/orgs/payments/teams/checkout/members/owner@example.com", ""); c != http.StatusNotFound {
		t.Fatalf("adding a non-member to a team: %d", c)
	}
	decode[models.OrgMembership](t, do(other, http.MethodPut, "/api/orgs/payments/members/owner@example.com", `{}`), http.StatusOK)
	team := decode[TeamInfo](t, do(other, http.MethodPut, "/api/orgs/payments/teams/checkout/members/owner@example.com", ""), http.StatusOK)
	if len(team.Members) != 1 || team.Members[0] != "owner@example.com" {
		t.Fatalf("team = %+v", team)
	}

	grant := func(role string) {
		t.Helper()
		access := decode[[]AccessEntry](t, do(other, http.MethodPut, "/api/projects/pay-api/access/checkout", `{"role":"`+role+`"}`), http.StatusOK)
		if len(access) != 1 || access[0].Role != role {
			t.Fatalf("access = %+v", access)
		}
	}

	// viewer: read only.
	grant("viewer")
	if p := decode[models.ProjectInfo](t, do(dev, http.MethodGet, "/api/projects/pay-api", ""), http.StatusOK); p.Role != "viewer" {
		t.Fatalf("role = %q", p.Role)
	}
	for _, c := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/projects/pay-api/deployments", `{}`},
		{http.MethodPost, "/api/projects/pay-api/env", `[{"key":"A","value":"1"}]`},
		{http.MethodPatch, "/api/projects/pay-api", `{"manual_deploy":true}`},
		{http.MethodGet, "/api/projects/pay-api/database?include=connection_url", ""},
		{http.MethodPut, "/api/projects/pay-api/access/checkout", `{"role":"maintainer"}`},
	} {
		rec := do(dev, c.method, c.path, c.body)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "viewer") {
			t.Errorf("viewer %s %s: %d %s", c.method, c.path, rec.Code, rec.Body)
		}
	}
	if c := gitAuth(models.GitRead); c != http.StatusOK {
		t.Fatalf("viewer git read: %d", c)
	}
	if c := gitAuth(models.GitWrite); c != http.StatusForbidden {
		t.Fatalf("viewer git push: %d, want 403", c)
	}
	listed := decode[[]models.ProjectInfo](t, do(dev, http.MethodGet, "/api/projects", ""), http.StatusOK)
	if len(listed) != 2 || listed[1].Slug != "pay-api" || listed[1].Role != "viewer" || listed[0].Role != "owner" {
		t.Fatalf("listed = %+v", listed)
	}

	// builder: deploys, env and pushes; not settings.
	grant("builder")
	if c := status(dev, http.MethodPost, "/api/projects/pay-api/deployments", `{}`); c != http.StatusAccepted {
		t.Fatalf("builder deploy: %d", c)
	}
	if c := status(dev, http.MethodPost, "/api/projects/pay-api/env", `[{"key":"A","value":"1"}]`); c != http.StatusOK {
		t.Fatalf("builder env: %d", c)
	}
	if c := gitAuth(models.GitWrite); c != http.StatusOK {
		t.Fatalf("builder git push: %d", c)
	}
	if c := status(dev, http.MethodPatch, "/api/projects/pay-api", `{"manual_deploy":true}`); c != http.StatusForbidden {
		t.Fatalf("builder settings: %d", c)
	}

	// maintainer: settings, not access.
	grant("maintainer")
	if c := status(dev, http.MethodPatch, "/api/projects/pay-api", `{"manual_deploy":true}`); c != http.StatusOK {
		t.Fatalf("maintainer settings: %d", c)
	}
	if c := status(dev, http.MethodPut, "/api/projects/pay-api/access/checkout", `{"role":"viewer"}`); c != http.StatusForbidden {
		t.Fatalf("maintainer changing access: %d", c)
	}
	if c := status(other, http.MethodPut, "/api/projects/pay-api/access/checkout", `{"role":"owner"}`); c != http.StatusBadRequest {
		t.Fatalf("granting owner to a team: %d", c)
	}

	// A team linked to a SCIM group follows the group.
	if err := f.st.CreateSCIMGroup(ctx, &models.SCIMGroup{ID: "grp_1", DisplayName: "Okta Checkout"}); err != nil {
		t.Fatal(err)
	}
	linked := decode[TeamInfo](t, do(other, http.MethodPut, "/api/orgs/payments/teams/checkout/scim-group", `{"group":"okta checkout"}`), http.StatusOK)
	if linked.SCIMGroupID != "grp_1" || len(linked.Members) != 0 {
		t.Fatalf("linked team = %+v", linked)
	}
	if c := status(dev, http.MethodGet, "/api/projects/pay-api", ""); c != http.StatusNotFound {
		t.Fatalf("access through the team after linking to an empty group: %d", c)
	}
	if c := status(other, http.MethodPut, "/api/orgs/payments/teams/checkout/members/owner@example.com", ""); c != http.StatusConflict {
		t.Fatalf("editing a linked team's members: %d", c)
	}
	decode[TeamInfo](t, do(other, http.MethodDelete, "/api/orgs/payments/teams/checkout/scim-group", ""), http.StatusOK)

	// Org owners own every project in their org.
	decode[models.OrgMembership](t, do(other, http.MethodPut, "/api/orgs/payments/members/owner@example.com", `{"role":"owner"}`), http.StatusOK)
	if p := decode[models.ProjectInfo](t, do(dev, http.MethodGet, "/api/projects/pay-api", ""), http.StatusOK); p.Role != "owner" {
		t.Fatalf("org owner's role = %q", p.Role)
	}

	// Leaving the org removes every role in it.
	if c := status(other, http.MethodDelete, "/api/orgs/payments/members/owner@example.com", ""); c != http.StatusNoContent {
		t.Fatalf("remove member: %d", c)
	}
	if c := status(dev, http.MethodGet, "/api/projects/pay-api", ""); c != http.StatusNotFound {
		t.Fatalf("after leaving the org: %d", c)
	}
	if c := status(other, http.MethodDelete, "/api/projects/pay-api/access/checkout", ""); c != http.StatusOK {
		t.Fatalf("revoke: %d", c)
	}

	got := strings.Join(auditActions(t, admin), ",")
	for _, want := range []string{"org.create", "org.member.set", "team.create", "team.member.add", "access.grant", "team.link", "org.member.remove", "access.revoke"} {
		if !strings.Contains(got, want) {
			t.Errorf("audit lacks %s: %s", want, got)
		}
	}
}

func TestDefaultOrganizationKeepsV1Behavior(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	// Everyone is a member of default and may create projects in it.
	orgs := decode[[]OrgInfo](t, do(withToken(f.h, f.other), http.MethodGet, "/api/orgs", ""), http.StatusOK)
	if len(orgs) != 1 || orgs[0].Slug != "default" || orgs[0].Role != "member" {
		t.Fatalf("orgs = %+v", orgs)
	}
	p := decode[models.ProjectInfo](t, do(withToken(f.h, f.other), http.MethodPost, "/api/projects", `{"name":"mine"}`), http.StatusCreated)
	if p.OrgID != models.DefaultOrgID {
		t.Fatalf("project org = %q", p.OrgID)
	}
	// Being in the same organization grants nothing by itself.
	if c := do(withToken(f.h, f.other), http.MethodGet, "/api/projects/demo", "").Code; c != http.StatusNotFound {
		t.Fatalf("other member's project: %d", c)
	}
	// Admins see everything with ?all=1 and their own otherwise.
	all := decode[[]models.ProjectInfo](t, do(withToken(f.h, f.adminToken), http.MethodGet, "/api/projects?all=1", ""), http.StatusOK)
	mine := decode[[]models.ProjectInfo](t, do(withToken(f.h, f.adminToken), http.MethodGet, "/api/projects", ""), http.StatusOK)
	if len(all) != 2 || len(mine) != 0 {
		t.Fatalf("admin lists: all %d, own %d", len(all), len(mine))
	}
}

// The role's earlier name keeps working in scripts, and is stored as builder.
func TestDeveloperIsAnAliasForBuilder(t *testing.T) {
	if role, ok := models.ParseGrantRole("developer"); !ok || role != models.RoleBuilder {
		t.Fatalf("ParseGrantRole(developer) = %v, %v", role, ok)
	}
	if got := models.RoleBuilder.String(); got != "builder" {
		t.Errorf("String() = %q", got)
	}
}
