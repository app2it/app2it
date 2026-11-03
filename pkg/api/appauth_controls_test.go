package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/appit-platform/appit/pkg/models"
)

// MA4: every project member sees whether a project is protected, but only
// owners read or change the policy. A project with no protection row (every
// project before MA3) reads as public: the upgrade gate.
func TestProjectsShowAppProtection(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	h := NewHandler(f.st, &fakeResolver{}, "http://git.test", WithAppProtection(&fakeProtection{}))
	owner, other, admin := withToken(h, f.owner), withToken(h, f.other), withToken(h, f.adminToken)

	find := func(list []models.ProjectInfo, slug string) *models.ProjectInfo {
		for i := range list {
			if list[i].Slug == slug {
				return &list[i]
			}
		}
		t.Fatalf("%s missing from %+v", slug, list)
		return nil
	}

	if info := decode[models.ProjectInfo](t, do(owner, http.MethodGet, "/api/projects/demo", ""), http.StatusOK); info.AppProtected {
		t.Fatal("existing project reads as protected before any change")
	}
	if p := find(decode[[]models.ProjectInfo](t, do(owner, http.MethodGet, "/api/projects", ""), http.StatusOK), "demo"); p.AppProtected {
		t.Fatal("list: existing project reads as protected")
	}

	decode[AppAuthInfo](t, do(owner, http.MethodPut, "/api/projects/demo/app-auth", `{"enabled":true}`), http.StatusOK)

	// other becomes a viewer through a team.
	decode[TeamInfo](t, do(admin, http.MethodPost, "/api/orgs/default/teams", `{"slug":"readers"}`), http.StatusCreated)
	decode[TeamInfo](t, do(admin, http.MethodPut, "/api/orgs/default/teams/readers/members/other@example.com", ""), http.StatusOK)
	decode[[]AccessEntry](t, do(owner, http.MethodPut, "/api/projects/demo/access/readers", `{"role":"viewer"}`), http.StatusOK)

	if info := decode[models.ProjectInfo](t, do(other, http.MethodGet, "/api/projects/demo", ""), http.StatusOK); !info.AppProtected {
		t.Fatal("viewer does not see protection")
	}
	if p := find(decode[[]models.ProjectInfo](t, do(other, http.MethodGet, "/api/projects", ""), http.StatusOK), "demo"); !p.AppProtected {
		t.Fatal("viewer list does not show protection")
	}
	if rec := do(other, http.MethodGet, "/api/projects/demo/app-auth", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer read the policy: %d", rec.Code)
	}
}

// Grants carry a readable name: the team slug or the user's email.
func TestAppAuthGrantNames(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	h := NewHandler(f.st, &fakeResolver{}, "http://git.test", WithAppProtection(&fakeProtection{}))
	owner, admin := withToken(h, f.owner), withToken(h, f.adminToken)
	decode[TeamInfo](t, do(admin, http.MethodPost, "/api/orgs/default/teams", `{"slug":"support"}`), http.StatusCreated)
	grants := "/api/projects/demo/app-auth/grants"
	decode[AppAuthInfo](t, do(owner, http.MethodPost, grants, `{"team":"support"}`), http.StatusOK)
	info := decode[AppAuthInfo](t, do(owner, http.MethodPost, grants, `{"user":"other@example.com","role":"admin"}`), http.StatusOK)
	names := map[string]string{}
	for _, g := range info.Grants {
		names[g.SubjectType] = g.Name
	}
	if names[models.AppGrantTeam] != "support" || names[models.AppGrantUser] != "other@example.com" {
		t.Fatalf("names = %v (grants %+v)", names, info.Grants)
	}
	if got := decode[AppAuthInfo](t, do(owner, http.MethodGet, "/api/projects/demo/app-auth", ""), http.StatusOK); len(got.Grants) != 2 || got.Grants[0].Name == "" {
		t.Fatalf("GET grants = %+v", got.Grants)
	} else {
		gotNames := map[string]string{}
		for _, g := range got.Grants {
			gotNames[g.SubjectType] = g.Name
		}
		if gotNames[models.AppGrantTeam] != "support" || gotNames[models.AppGrantUser] != "other@example.com" {
			t.Fatalf("GET names = %v", gotNames)
		}
	}
}

// A grant whose subject no longer resolves shows its subject ID.
func TestAppAuthGrantNameFallsBackToSubjectID(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	h := &handler{store: f.st, opts: buildOptions(nil)}
	// The store refuses grants to unknown subjects, so a vanished subject is
	// simulated with a constructed policy.
	policy := &models.AppAuthPolicy{Grants: []*models.AppGrant{{ProjectID: "prj_1", SubjectType: models.AppGrantUser, SubjectID: "usr_gone", Role: "user"}}}
	got, err := h.appAuthInfo(context.Background(), policy)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Grants) != 1 || got.Grants[0].Name != "usr_gone" {
		t.Fatalf("grants = %+v", got.Grants)
	}
}
