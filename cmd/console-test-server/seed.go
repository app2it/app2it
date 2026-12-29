package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/app2it/app2it/internal/ids"
	"github.com/app2it/app2it/internal/testutil"
	"github.com/app2it/app2it/pkg/auth"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

type fixtureUser struct {
	Username string `json:"username"`
	Email    string `json:"email"`
}

type fixtureProject struct {
	Name string `json:"name"`
	Slug string `json:"slug"`
}

type fixtureOrg struct {
	Name string `json:"name"`
}

// fixtureCatalog is the loopback description of the seeded realm.
type fixtureCatalog struct {
	Password string                    `json:"password"`
	CLIToken string                    `json:"cli_token"`
	Users    map[string]fixtureUser    `json:"users"`
	Projects map[string]fixtureProject `json:"projects"`
	Orgs     map[string]fixtureOrg     `json:"orgs"`
}

type account struct {
	key, username, email, name string
	admin, signIn              bool
}

func seed(ctx context.Context, st *store.MemStore) (fixtureCatalog, []testutil.KeycloakUser, error) {
	catalog := fixtureCatalog{
		Password: fixturePass,
		Users:    map[string]fixtureUser{},
		Projects: map[string]fixtureProject{
			"lantern": {Name: "Lantern", Slug: "lantern"},
			"vault":   {Name: "Vault", Slug: "vault"},
			"dock":    {Name: "Dock", Slug: "dock"},
			"skiff":   {Name: "Skiff", Slug: "skiff"},
			"buoy":    {Name: "Buoy", Slug: "buoy"},
		},
		Orgs: map[string]fixtureOrg{"harbor": {Name: "Harbor"}, "pier": {Name: "Pier"}},
	}
	people := []account{
		{"owner", "owner", "owner@app2it.test", "Owner", false, true},
		{"viewer", "viewer", "viewer@app2it.test", "Viewer", false, true},
		{"builder", "builder", "builder@app2it.test", "Builder", false, true},
		{"maintainer", "maintainer", "maintainer@app2it.test", "Maintainer", false, true},
		{"orgowner", "orgowner", "orgowner@app2it.test", "Org Owner", false, true},
		{"admin", "admin", "admin@app2it.test", "Platform Admin", true, true},
		{"member", "member", "member@app2it.test", "Member", false, true},
		{"retire", "retire", "retire@app2it.test", "Retire", false, true},
		{"expire", "expire", "expire@app2it.test", "Expire", false, true},
		{"keeper", "keeper", "keeper@app2it.test", "Keeper", false, false},
		{"pierowner", "pierowner", "pierowner@app2it.test", "Pier Owner", false, false},
	}
	users := map[string]*models.User{}
	var keycloakUsers []testutil.KeycloakUser
	for _, person := range people {
		u, token, err := auth.CreateUser(ctx, st, person.email, person.name, person.admin)
		if err != nil {
			return fixtureCatalog{}, nil, fmt.Errorf("create %s: %w", person.email, err)
		}
		if err := st.RemoveOrgMember(ctx, models.DefaultOrgID, u.ID, audit("org.member.remove")); err != nil {
			return fixtureCatalog{}, nil, fmt.Errorf("leave default org %s: %w", person.email, err)
		}
		users[person.key] = u
		if person.signIn {
			catalog.Users[person.key] = fixtureUser{Username: person.username, Email: person.email}
			keycloakUsers = append(keycloakUsers, testutil.KeycloakUser{
				Username: person.username, Email: person.email, Password: fixturePass, EmailVerified: true,
			})
		}
		if person.key == "owner" {
			catalog.CLIToken = token
		}
	}
	harbor := &models.Organization{ID: "org_harbor", Slug: "harbor", Name: "Harbor", CreatedAt: time.Now()}
	pier := &models.Organization{ID: "org_pier", Slug: "pier", Name: "Pier", CreatedAt: time.Now()}
	for _, org := range []*models.Organization{harbor, pier} {
		if err := st.CreateOrg(ctx, org, audit("org.create")); err != nil {
			return fixtureCatalog{}, nil, fmt.Errorf("create org %s: %w", org.Slug, err)
		}
	}
	memberships := []struct{ org, user, role string }{
		{"org_harbor", "owner", models.OrgRoleMember},
		{"org_harbor", "viewer", models.OrgRoleMember},
		{"org_harbor", "builder", models.OrgRoleMember},
		{"org_harbor", "maintainer", models.OrgRoleMember},
		{"org_harbor", "orgowner", models.OrgRoleOwner},
		{"org_harbor", "admin", models.OrgRoleMember},
		{"org_harbor", "member", models.OrgRoleMember},
		{"org_harbor", "retire", models.OrgRoleMember},
		{"org_harbor", "expire", models.OrgRoleMember},
		{"org_harbor", "keeper", models.OrgRoleMember},
		{"org_pier", "admin", models.OrgRoleMember},
		{"org_pier", "member", models.OrgRoleMember},
		{"org_pier", "pierowner", models.OrgRoleMember},
	}
	for _, m := range memberships {
		if err := st.SetOrgMember(ctx, m.org, users[m.user].ID, m.role, audit("org.member.set")); err != nil {
			return fixtureCatalog{}, nil, fmt.Errorf("add %s to %s: %w", m.user, m.org, err)
		}
	}
	teams := []struct{ id, org, slug, name string }{
		{"team_viewers", "org_harbor", "viewers", "Viewers"},
		{"team_builders", "org_harbor", "builders", "Builders"},
		{"team_maintainers", "org_harbor", "maintainers", "Maintainers"},
	}
	for _, team := range teams {
		if err := st.CreateTeam(ctx, &models.Team{ID: team.id, OrgID: team.org, Slug: team.slug, Name: team.name}, audit("team.create")); err != nil {
			return fixtureCatalog{}, nil, fmt.Errorf("create team %s: %w", team.slug, err)
		}
	}
	members := []struct{ team, user string }{
		{"team_viewers", "viewer"},
		{"team_viewers", "member"},
		{"team_builders", "builder"},
		{"team_maintainers", "maintainer"},
	}
	for _, member := range members {
		if err := st.SetTeamMember(ctx, member.team, users[member.user].ID, true, audit("team.member.add")); err != nil {
			return fixtureCatalog{}, nil, fmt.Errorf("add %s to %s: %w", member.user, member.team, err)
		}
	}
	// directory is a separate SCIM-linked team. Linking viewers would replace
	// Lantern's viewer grant with the identity-provider membership.
	group := &models.SCIMGroup{
		ID: "scim_harbor_directory", DisplayName: "Harbor Directory", ExternalID: "harbor-directory",
		MemberIDs: []string{users["viewer"].ID},
	}
	if err := st.CreateSCIMGroup(ctx, group); err != nil {
		return fixtureCatalog{}, nil, fmt.Errorf("create scim group: %w", err)
	}
	if err := st.CreateSCIMGroup(ctx, &models.SCIMGroup{ID: "scim_console_viewers", DisplayName: "Console Viewers", MemberIDs: []string{users["viewer"].ID}}); err != nil {
		return fixtureCatalog{}, nil, fmt.Errorf("create console viewers group: %w", err)
	}
	if err := st.CreateTeam(ctx, &models.Team{ID: "team_directory", OrgID: "org_harbor", Slug: "directory", Name: "Directory"}, audit("team.create")); err != nil {
		return fixtureCatalog{}, nil, fmt.Errorf("create directory team: %w", err)
	}
	if err := st.LinkTeam(ctx, "team_directory", group.ID, audit("team.link")); err != nil {
		return fixtureCatalog{}, nil, fmt.Errorf("link directory team: %w", err)
	}
	projects := []struct{ id, slug, name, owner, org string }{
		{"prj_lantern", "lantern", "Lantern", "owner", "org_harbor"},
		{"prj_vault", "vault", "Vault", "keeper", "org_harbor"},
		{"prj_dock", "dock", "Dock", "pierowner", "org_pier"},
		{"prj_skiff", "skiff", "Skiff", "retire", "org_harbor"},
		{"prj_buoy", "buoy", "Buoy", "expire", "org_harbor"},
	}
	for _, project := range projects {
		if err := st.CreateProject(ctx, &models.Project{
			ID: project.id, OwnerID: users[project.owner].ID, OrgID: project.org,
			Slug: project.slug, Name: project.name, DefaultBranch: "main", GitRepoPath: project.slug + ".git",
		}); err != nil {
			return fixtureCatalog{}, nil, fmt.Errorf("create project %s: %w", project.slug, err)
		}
	}
	grants := []struct{ project, team, role string }{
		{"prj_lantern", "team_viewers", "viewer"},
		{"prj_lantern", "team_builders", "builder"},
		{"prj_lantern", "team_maintainers", "maintainer"},
	}
	for _, grant := range grants {
		if err := st.SetProjectGrant(ctx, grant.project, grant.team, grant.role, audit("access.grant")); err != nil {
			return fixtureCatalog{}, nil, fmt.Errorf("grant %s on %s: %w", grant.team, grant.project, err)
		}
	}
	// Someone who left: deleted, not yet erased.
	former := &models.User{ID: "usr_former", Email: "former@app2it.test", Name: "Former"}
	if err := st.CreateUser(ctx, former); err != nil {
		return fixtureCatalog{}, nil, fmt.Errorf("create former user: %w", err)
	}
	if err := st.SoftDeleteUser(ctx, former.ID, "left", audit("user.delete")); err != nil {
		return fixtureCatalog{}, nil, fmt.Errorf("delete former user: %w", err)
	}
	// Dock is live, with a package that turned out to be vulnerable after its deploy.
	sha := strings.Repeat("d", 40)
	if err := st.CreateDeployment(ctx, &models.Deployment{ID: "dep_dock", ProjectID: "prj_dock", CommitSHA: sha, Branch: "main", Status: models.StatusBuilding}); err != nil {
		return fixtureCatalog{}, nil, fmt.Errorf("deploy dock: %w", err)
	}
	if err := st.UpdateDeploymentSuccess(ctx, "dep_dock", "arn:fixture", "https://dock.example.test"); err != nil {
		return fixtureCatalog{}, nil, fmt.Errorf("deploy dock: %w", err)
	}
	checked := time.Now().Add(-time.Hour)
	if err := st.SaveLiveCheck(ctx, &models.LiveCheck{ProjectID: "prj_dock", TriedDeploymentID: "dep_dock", DeploymentID: "dep_dock", CommitSHA: sha,
		CheckedAt: &checked, Result: models.CheckFailed, Findings: []models.LiveFinding{{FoundAt: checked, CheckFinding: models.CheckFinding{
			File: "package-lock.json", Package: "minimist", Version: "1.2.0", Rule: "GHSA-xvch-5gv4-984h", Severity: "critical", Fixed: "1.2.6"}}}}, nil); err != nil {
		return fixtureCatalog{}, nil, fmt.Errorf("check dock: %w", err)
	}
	if catalog.CLIToken == "" {
		return fixtureCatalog{}, nil, fmt.Errorf("owner CLI token was not issued")
	}
	return catalog, keycloakUsers, nil
}

func audit(action string) *models.AuditEvent {
	return &models.AuditEvent{ID: ids.New("aud"), Action: action, ActorID: "fixture", Source: "console-test-server"}
}
