package storetest

import (
	"reflect"
	"testing"

	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

func testOrganizations(t *testing.T, s store.Store) {
	// The default organization exists, and new users join it.
	if o, err := s.GetOrgBySlug(ctx, "default"); err != nil || o.ID != models.DefaultOrgID {
		t.Fatalf("default org: %+v, %v", o, err)
	}
	mustCreateUser(t, s, "usr_admin", "admin@example.com")
	mustCreateUser(t, s, "usr_1", "ada@example.com")
	mustCreateUser(t, s, "usr_2", "bob@example.com")
	if ms, _ := s.ListUserOrgs(ctx, "usr_1"); len(ms) != 1 || ms[0].OrgID != models.DefaultOrgID || ms[0].Role != models.OrgRoleMember {
		t.Fatalf("new user's orgs: %+v", ms)
	}
	// Service accounts do not.
	if err := s.CreateUser(ctx, &models.User{ID: "usr_svc", Email: "ci.default@service.invalid", Name: "ci", IsService: true}); err != nil {
		t.Fatal(err)
	}
	if u, _ := s.GetUserByID(ctx, "usr_svc"); !u.IsService {
		t.Fatalf("service account = %+v", u)
	}
	if ms, _ := s.ListUserOrgs(ctx, "usr_svc"); len(ms) != 0 {
		t.Fatalf("service account joined default: %+v", ms)
	}
	// Projects default to it.
	if err := s.CreateProject(ctx, &models.Project{ID: "prj_d", Slug: "d", OwnerID: "usr_1"}); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.GetProjectByID(ctx, "prj_d"); p.OrgID != models.DefaultOrgID {
		t.Fatalf("project org = %q", p.OrgID)
	}

	pay := &models.Organization{ID: "org_pay", Slug: "payments", Name: "Payments", CreatedAt: base}
	if err := s.CreateOrg(ctx, pay, event(models.AuditOrgCreate, "org", "org_pay")); err != nil {
		t.Fatal(err)
	}
	wantErr(t, s.CreateOrg(ctx, &models.Organization{ID: "org_x", Slug: "payments"}, event(models.AuditOrgCreate, "org", "org_x")), store.ErrAlreadyExists, "duplicate slug")
	if list, _ := s.ListOrgs(ctx); len(list) != 2 {
		t.Fatalf("orgs: %+v", list)
	}
	wantErr(t, s.CreateProject(ctx, &models.Project{ID: "prj_x", Slug: "x", OrgID: "org_none"}), store.ErrNotFound, "project in unknown org")

	if err := s.SetOrgMember(ctx, "org_pay", "usr_1", models.OrgRoleOwner, event(models.AuditOrgMemberSet, "org", "org_pay")); err != nil {
		t.Fatal(err)
	}
	if err := s.SetOrgMember(ctx, "org_pay", "usr_2", models.OrgRoleMember, event(models.AuditOrgMemberSet, "org", "org_pay")); err != nil {
		t.Fatal(err)
	}
	if err := s.SetOrgMember(ctx, "org_pay", "usr_2", models.OrgRoleOwner, event(models.AuditOrgMemberSet, "org", "org_pay")); err != nil {
		t.Fatal(err) // a role change
	}
	wantErr(t, s.SetOrgMember(ctx, "org_pay", "ghost", models.OrgRoleMember, event(models.AuditOrgMemberSet, "org", "org_pay")), store.ErrNotFound, "unknown user")
	wantErr(t, s.SetOrgMember(ctx, "org_none", "usr_1", models.OrgRoleMember, event(models.AuditOrgMemberSet, "org", "org_none")), store.ErrNotFound, "unknown org")
	members, _ := s.ListOrgMembers(ctx, "org_pay")
	if len(members) != 2 || members[0].UserID != "usr_1" || members[1].Role != models.OrgRoleOwner {
		t.Fatalf("members: %+v", members)
	}
	if err := s.RemoveOrgMember(ctx, "org_pay", "usr_2", event(models.AuditOrgMemberRemove, "org", "org_pay")); err != nil {
		t.Fatal(err)
	}
	wantErr(t, s.RemoveOrgMember(ctx, "org_pay", "usr_2", event(models.AuditOrgMemberRemove, "org", "org_pay")), store.ErrNotFound, "remove twice")
	wantAudit(t, s, models.AuditOrgCreate, models.AuditOrgMemberSet, models.AuditOrgMemberSet, models.AuditOrgMemberSet, models.AuditOrgMemberRemove)
}

func testTeamsAndGrants(t *testing.T, s store.Store) {
	mustCreateUser(t, s, "usr_admin", "admin@example.com")
	mustCreateUser(t, s, "usr_1", "ada@example.com")
	mustCreateUser(t, s, "usr_2", "bob@example.com")
	mustCreateUser(t, s, "usr_3", "cy@example.com")
	if err := s.CreateOrg(ctx, &models.Organization{ID: "org_pay", Slug: "payments", Name: "Payments"}, event(models.AuditOrgCreate, "org", "org_pay")); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateProject(ctx, &models.Project{ID: "prj_d", Slug: "d"}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateProject(ctx, &models.Project{ID: "prj_p", Slug: "p", OrgID: "org_pay"}); err != nil {
		t.Fatal(err)
	}
	team := &models.Team{ID: "team_1", OrgID: models.DefaultOrgID, Slug: "checkout", Name: "Checkout", CreatedAt: base}
	if err := s.CreateTeam(ctx, team, event(models.AuditTeamCreate, "team", "team_1")); err != nil {
		t.Fatal(err)
	}
	wantErr(t, s.CreateTeam(ctx, &models.Team{ID: "team_x", OrgID: models.DefaultOrgID, Slug: "checkout"}, event(models.AuditTeamCreate, "team", "team_x")), store.ErrAlreadyExists, "duplicate slug in org")
	if err := s.CreateTeam(ctx, &models.Team{ID: "team_2", OrgID: "org_pay", Slug: "checkout", Name: "Checkout"}, event(models.AuditTeamCreate, "team", "team_2")); err != nil {
		t.Fatalf("same slug in another org: %v", err)
	}

	if err := s.SetTeamMember(ctx, "team_1", "usr_1", true, event(models.AuditTeamMemberAdd, "team", "team_1")); err != nil {
		t.Fatal(err)
	}
	// usr_1 is not in org_pay.
	wantErr(t, s.SetTeamMember(ctx, "team_2", "usr_1", true, event(models.AuditTeamMemberAdd, "team", "team_2")), store.ErrNotFound, "member outside the org")
	wantErr(t, s.SetTeamMember(ctx, "team_1", "usr_2", false, event(models.AuditTeamMemberRm, "team", "team_1")), store.ErrNotFound, "remove a non-member")
	got, err := s.GetTeam(ctx, models.DefaultOrgID, "checkout")
	if err != nil || !reflect.DeepEqual(got.MemberIDs, []string{"usr_1"}) {
		t.Fatalf("team: %+v, %v", got, err)
	}

	// Grants: only within the team's org.
	if err := s.SetProjectGrant(ctx, "prj_d", "team_1", "developer", event(models.AuditAccessGrant, "project", "prj_d")); err != nil {
		t.Fatal(err)
	}
	if err := s.SetProjectGrant(ctx, "prj_d", "team_1", "maintainer", event(models.AuditAccessGrant, "project", "prj_d")); err != nil {
		t.Fatal(err) // a role change
	}
	wantErr(t, s.SetProjectGrant(ctx, "prj_p", "team_1", "viewer", event(models.AuditAccessGrant, "project", "prj_p")), store.ErrNotFound, "team of another org")
	grants, _ := s.ListProjectGrants(ctx, "prj_d")
	if len(grants) != 1 || grants[0].Role != "maintainer" || grants[0].TeamID != "team_1" {
		t.Fatalf("grants: %+v", grants)
	}

	// A team linked to a SCIM group takes the group's members.
	if err := s.CreateSCIMGroup(ctx, &models.SCIMGroup{ID: "grp_1", DisplayName: "Checkout", MemberIDs: []string{"usr_2", "usr_3"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.LinkTeam(ctx, "team_1", "grp_1", event(models.AuditTeamLink, "team", "team_1")); err != nil {
		t.Fatal(err)
	}
	wantErr(t, s.LinkTeam(ctx, "team_2", "grp_1", event(models.AuditTeamLink, "team", "team_2")), store.ErrAlreadyExists, "group linked twice")
	got, _ = s.GetTeamByID(ctx, "team_1")
	if got.SCIMGroupID != "grp_1" || !reflect.DeepEqual(got.MemberIDs, []string{"usr_2", "usr_3"}) {
		t.Fatalf("linked team: %+v", got)
	}
	if teams, _ := s.ListUserTeams(ctx, "usr_3"); len(teams) != 1 || teams[0].ID != "team_1" {
		t.Fatalf("usr_3 teams: %+v", teams)
	}
	if teams, _ := s.ListUserTeams(ctx, "usr_1"); len(teams) != 0 {
		t.Fatalf("explicit members are ignored while linked: %+v", teams)
	}
	if err := s.LinkTeam(ctx, "team_1", "", event(models.AuditTeamLink, "team", "team_1")); err != nil {
		t.Fatal(err)
	}
	if teams, _ := s.ListUserTeams(ctx, "usr_1"); len(teams) != 1 {
		t.Fatalf("after unlinking, explicit members are back: %+v", teams)
	}

	// Removing someone from the org removes them from its teams.
	if err := s.RemoveOrgMember(ctx, models.DefaultOrgID, "usr_1", event(models.AuditOrgMemberRemove, "org", models.DefaultOrgID)); err != nil {
		t.Fatal(err)
	}
	if teams, _ := s.ListUserTeams(ctx, "usr_1"); len(teams) != 0 {
		t.Fatalf("removed org member still in teams: %+v", teams)
	}
	if err := s.SetProjectGrant(ctx, "prj_d", "team_1", "", event(models.AuditAccessRevoke, "project", "prj_d")); err != nil {
		t.Fatal(err)
	}
	wantErr(t, s.SetProjectGrant(ctx, "prj_d", "team_1", "", event(models.AuditAccessRevoke, "project", "prj_d")), store.ErrNotFound, "revoke twice")
	if err := s.DeleteTeam(ctx, "team_2", event(models.AuditTeamDelete, "team", "team_2")); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.ListTeams(ctx, "org_pay"); len(list) != 0 {
		t.Fatalf("teams after delete: %+v", list)
	}
}
