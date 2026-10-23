package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/appit-platform/appit/pkg/models"
)

type fakeProtection struct {
	applied []string
	ctxErr  error // the context's error when ApplyProtection ran
	err     error
}

func (f *fakeProtection) ApplyProtection(ctx context.Context, p *models.Project) error {
	f.applied = append(f.applied, p.Slug)
	f.ctxErr = ctx.Err()
	return f.err
}

func TestAppAuthAdmin(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, &fakeResolver{})
	prot := &fakeProtection{}
	h := NewHandler(f.st, &fakeResolver{}, "http://git.test", WithAppProtection(prot))
	owner, other := withToken(h, f.owner), withToken(h, f.other)
	const path = "/api/projects/demo/app-auth"

	info := decode[AppAuthInfo](t, do(owner, http.MethodGet, path, ""), http.StatusOK)
	if info.Protected || !info.Available || len(info.Grants) != 0 {
		t.Fatalf("initial = %+v", info)
	}
	// Non-members can't see the project at all.
	if rec := do(other, http.MethodPut, path, `{"enabled":true}`); rec.Code != http.StatusNotFound {
		t.Fatalf("non-member: %d", rec.Code)
	}
	if rec := do(owner, http.MethodPut, path, `{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing enabled: %d", rec.Code)
	}
	info = decode[AppAuthInfo](t, do(owner, http.MethodPut, path, `{"enabled":true}`), http.StatusOK)
	if !info.Protected || len(prot.applied) != 1 || prot.applied[0] != "demo" {
		t.Fatalf("after enabling: %+v, applied %v", info, prot.applied)
	}

	grants := path + "/grants"
	info = decode[AppAuthInfo](t, do(owner, http.MethodPost, grants, `{"user":"other@example.com","role":"admin"}`), http.StatusOK)
	if len(info.Grants) != 1 || info.Grants[0].SubjectType != models.AppGrantUser || info.Grants[0].Role != "admin" {
		t.Fatalf("grants = %+v", info.Grants)
	}
	info = decode[AppAuthInfo](t, do(owner, http.MethodPost, grants, `{"user":"admin@example.com"}`), http.StatusOK)
	if len(info.Grants) != 2 {
		t.Fatalf("default-role grant missing: %+v", info.Grants)
	}
	for body, want := range map[string]int{
		`{"user":"other@example.com","role":"admin"}`:  http.StatusConflict,
		`{"user":"nobody@example.com"}`:                http.StatusNotFound,
		`{"team":"nope"}`:                              http.StatusNotFound,
		`{}`:                                           http.StatusBadRequest,
		`{"user":"other@example.com","team":"x"}`:      http.StatusBadRequest,
		`{"user":"other@example.com","role":"Admin!"}`: http.StatusBadRequest,
	} {
		if rec := do(owner, http.MethodPost, grants, body); rec.Code != want {
			t.Errorf("POST %s: %d, want %d (%s)", body, rec.Code, want, rec.Body)
		}
	}
	info = decode[AppAuthInfo](t, do(owner, http.MethodDelete, grants, `{"user":"other@example.com","role":"admin"}`), http.StatusOK)
	if len(info.Grants) != 1 || info.Grants[0].Role != models.DefaultAppRole {
		t.Fatalf("after removal: %+v", info.Grants)
	}
	if rec := do(owner, http.MethodDelete, grants, `{"user":"other@example.com","role":"admin"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("removing twice: %d", rec.Code)
	}

	// A failed route update is reported; the setting stays saved.
	prot.err = errors.New("route store down")
	if rec := do(owner, http.MethodPut, path, `{"enabled":false}`); rec.Code != http.StatusBadGateway {
		t.Fatalf("route failure: %d", rec.Code)
	}
	if p, _ := f.st.GetAppAuthPolicy(ctx, "prj_1"); p.Protected {
		t.Fatal("setting not saved")
	}

	// Every change is audited.
	events, err := f.st.ListAuditEvents(ctx, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for _, e := range events {
		seen[e.Action]++
	}
	if seen[models.AuditAppProtect] != 1 || seen[models.AuditAppUnprotect] != 1 || seen[models.AuditAppGrantSet] != 2 || seen[models.AuditAppGrantRemove] != 1 {
		t.Fatalf("audit = %v", seen)
	}
}

func TestAppAuthAdminUnavailable(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	owner := withToken(f.h, f.owner) // no WithAppProtection: no routing or no API host
	info := decode[AppAuthInfo](t, do(owner, http.MethodGet, "/api/projects/demo/app-auth", ""), http.StatusOK)
	if info.Available {
		t.Fatal("reported available without routing")
	}
	if rec := do(owner, http.MethodPut, "/api/projects/demo/app-auth", `{"enabled":true}`); rec.Code != http.StatusConflict {
		t.Fatalf("enable without routing: %d", rec.Code)
	}
	decode[AppAuthInfo](t, do(owner, http.MethodPut, "/api/projects/demo/app-auth", `{"enabled":false}`), http.StatusOK)
}

// Only owners manage appit sign-in: a maintainer through a team grant is
// refused; a platform admin may enable it; a team can be granted access.
func TestAppAuthAdminRoles(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	prot := &fakeProtection{}
	h := NewHandler(f.st, &fakeResolver{}, "http://git.test", WithAppProtection(prot))
	owner, other, admin := withToken(h, f.owner), withToken(h, f.other), withToken(h, f.adminToken)
	const path = "/api/projects/demo/app-auth"

	decode[TeamInfo](t, do(admin, http.MethodPost, "/api/orgs/default/teams", `{"slug":"ops"}`), http.StatusCreated)
	decode[TeamInfo](t, do(admin, http.MethodPut, "/api/orgs/default/teams/ops/members/other@example.com", ""), http.StatusOK)
	decode[[]AccessEntry](t, do(owner, http.MethodPut, "/api/projects/demo/access/ops", `{"role":"maintainer"}`), http.StatusOK)
	for _, c := range []struct{ method, path, body string }{
		{http.MethodGet, path, ""},
		{http.MethodPut, path, `{"enabled":true}`},
		{http.MethodPost, path + "/grants", `{"team":"ops"}`},
	} {
		if rec := do(other, c.method, c.path, c.body); rec.Code != http.StatusForbidden {
			t.Errorf("maintainer %s %s: %d %s", c.method, c.path, rec.Code, rec.Body)
		}
	}
	if len(prot.applied) != 0 {
		t.Fatalf("refused request applied protection: %v", prot.applied)
	}

	info := decode[AppAuthInfo](t, do(admin, http.MethodPut, path, `{"enabled":true}`), http.StatusOK)
	if !info.Protected || len(prot.applied) != 1 {
		t.Fatalf("admin enabling: %+v, applied %v", info, prot.applied)
	}
	info = decode[AppAuthInfo](t, do(owner, http.MethodPost, path+"/grants", `{"team":"ops","role":"viewer"}`), http.StatusOK)
	if len(info.Grants) != 1 || info.Grants[0].SubjectType != models.AppGrantTeam || info.Grants[0].Role != "viewer" {
		t.Fatalf("team grant = %+v", info.Grants)
	}
}

// A client that disconnects does not cancel the route update.
func TestAppAuthRouteUpdateOutlivesRequest(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	prot := &fakeProtection{}
	owner := withToken(NewHandler(f.st, &fakeResolver{}, "http://git.test", WithAppProtection(prot)), f.owner)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest(http.MethodPut, "/api/projects/demo/app-auth", strings.NewReader(`{"enabled":true}`)).WithContext(ctx)
	owner.ServeHTTP(httptest.NewRecorder(), req)
	if len(prot.applied) != 1 || prot.ctxErr != nil {
		t.Fatalf("applied %v with context error %v", prot.applied, prot.ctxErr)
	}
}
