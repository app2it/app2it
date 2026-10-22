package appauth

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/auth"
	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

func TestRoles(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemStore()
	ada, _, _ := auth.CreateUser(ctx, st, "ada@example.test", "Ada", false)
	bob, _, _ := auth.CreateUser(ctx, st, "bob@example.test", "Bob", false)
	cy, _, _ := auth.CreateUser(ctx, st, "cy@example.test", "Cy", false)
	p := &models.Project{ID: "prj_1", Slug: "lantern", DefaultBranch: "main", OwnerID: ""}
	if err := st.CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	ev := func(id string) *models.AuditEvent { return &models.AuditEvent{ID: id, Action: "test"} }
	if err := st.CreateTeam(ctx, &models.Team{ID: "team_1", OrgID: models.DefaultOrgID, Slug: "ops", Name: "Ops"}, ev("a1")); err != nil {
		t.Fatal(err)
	}
	if err := st.SetTeamMember(ctx, "team_1", ada.ID, true, ev("a2")); err != nil {
		t.Fatal(err)
	}
	for i, g := range []*models.AppGrant{
		{ProjectID: "prj_1", SubjectType: models.AppGrantTeam, SubjectID: "team_1", Role: "editor"},
		{ProjectID: "prj_1", SubjectType: models.AppGrantUser, SubjectID: ada.ID, Role: "admin"},
		{ProjectID: "prj_1", SubjectType: models.AppGrantUser, SubjectID: ada.ID, Role: "editor"},
	} {
		if err := st.SetAppGrant(ctx, g, true, ev("g"+string(rune('0'+i)))); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		name       string
		user       *models.User
		management models.ProjectRole
		want       []string
	}{
		{"team and user grants, deduplicated and sorted", ada, models.RoleNone, []string{"admin", "editor"}},
		{"management role only", bob, models.RoleViewer, []string{models.DefaultAppRole}},
		{"grants win over a management role", ada, models.RoleOwner, []string{"admin", "editor"}},
		{"no access", cy, models.RoleNone, nil},
		{"anonymous", nil, models.RoleOwner, nil},
	}
	for _, c := range cases {
		got, err := Roles(ctx, st, c.user, p, c.management)
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, %v; want %v", c.name, got, err, c.want)
		}
	}
	disabled := *ada
	at := time.Now()
	disabled.DisabledAt = &at
	if got, _ := Roles(ctx, st, &disabled, p, models.RoleOwner); got != nil {
		t.Errorf("disabled user got %v", got)
	}
	service := *bob
	service.IsService = true
	if got, _ := Roles(ctx, st, &service, p, models.RoleOwner); got != nil {
		t.Errorf("service account got %v", got)
	}
}
