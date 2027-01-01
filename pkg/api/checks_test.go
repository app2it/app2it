package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/models"
)

func stoppedDeployment(t *testing.T, f *apiFixture) {
	t.Helper()
	d := &models.Deployment{ID: "dep_stopped", ProjectID: "prj_1", CommitSHA: strings.Repeat("a", 40), Branch: "main",
		Trigger: models.TriggerPush, Status: models.StatusBuilding, Target: models.TargetLive}
	ctx := context.Background()
	if err := f.st.CreateDeployment(ctx, d); err != nil {
		t.Fatal(err)
	}
	if err := f.st.FinishBuild(ctx, d.ID, models.BuildResult{Status: models.StatusChecksFailed, Error: "deploy checks failed: secrets"}); err != nil {
		t.Fatal(err)
	}
}

func TestOverrideChecks(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	stoppedDeployment(t, f)
	const path = "/api/projects/demo/deployments/dep_stopped/override-checks"
	admin, owner := withToken(f.h, f.adminToken), withToken(f.h, f.owner)

	if rec := do(owner, http.MethodPost, path, `{"reason":"mine"}`); rec.Code != http.StatusForbidden {
		t.Errorf("project owner override: status %d, want 403", rec.Code)
	}
	if rec := do(admin, http.MethodPost, path, `{"reason":"  "}`); rec.Code != http.StatusBadRequest {
		t.Errorf("no reason: status %d, want 400", rec.Code)
	}
	if rec := do(admin, http.MethodPost, "/api/projects/demo/deployments/nope/override-checks", `{"reason":"x"}`); rec.Code != http.StatusNotFound {
		t.Errorf("unknown deployment: status %d, want 404", rec.Code)
	}
	dep := decode[models.Deployment](t, do(admin, http.MethodPost, path, `{"reason":"test key, not real"}`), http.StatusAccepted)
	if dep.ChecksOverride != "test key, not real" || dep.Status != models.StatusQueued || dep.CommitSHA != strings.Repeat("a", 40) || dep.Target != models.TargetLive {
		t.Errorf("deployment = %+v", dep)
	}
	if actions := auditActions(t, admin); !contains(actions, models.AuditDeployChecksOverridden) {
		t.Errorf("audit = %v", actions)
	}
	// It covers one stopped deployment: the new one isn't stopped.
	if rec := do(admin, http.MethodPost, "/api/projects/demo/deployments/"+dep.ID+"/override-checks", `{"reason":"x"}`); rec.Code != http.StatusConflict {
		t.Errorf("override of a deployment not stopped: status %d, want 409", rec.Code)
	}
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func TestSignInRequiredRefusesTurningItOff(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	h := NewHandler(f.st, &fakeResolver{}, "http://git.test", WithAppProtection(&fakeProtection{}), WithSignInRequired(true))
	owner, admin := withToken(h, f.owner), withToken(h, f.adminToken)
	const path = "/api/projects/demo/app-auth"

	decode[AppAuthInfo](t, do(owner, http.MethodPut, path, `{"enabled":true}`), http.StatusOK)
	if rec := do(owner, http.MethodPut, path, `{"enabled":false}`); rec.Code != http.StatusConflict {
		t.Fatalf("turning sign-in off: status %d, want 409", rec.Code)
	}

	// A project owner can't grant the exemption; a platform admin can, with a reason.
	if rec := do(owner, http.MethodPost, "/api/admin/projects/demo/public", `{"allowed":true,"reason":"mine"}`); rec.Code != http.StatusForbidden {
		t.Errorf("owner exemption: status %d, want 403", rec.Code)
	}
	if rec := do(admin, http.MethodPost, "/api/admin/projects/demo/public", `{"allowed":true}`); rec.Code != http.StatusBadRequest {
		t.Errorf("no reason: status %d, want 400", rec.Code)
	}
	if rec := do(admin, http.MethodPost, "/api/admin/projects/demo/public", `{"allowed":true,"reason":"public status page"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("exemption: status %d", rec.Code)
	}
	decode[AppAuthInfo](t, do(owner, http.MethodPut, path, `{"enabled":false}`), http.StatusOK)

	// Revoking it restores the rule.
	if rec := do(admin, http.MethodPost, "/api/admin/projects/demo/public", `{"allowed":false}`); rec.Code != http.StatusNoContent {
		t.Fatalf("revoke: status %d", rec.Code)
	}
	p, err := f.st.GetProjectBySlug(context.Background(), "demo")
	if err != nil || p.PublicAllowed || p.PublicReason != "" {
		t.Errorf("project = %+v, %v", p, err)
	}
	decode[AppAuthInfo](t, do(owner, http.MethodPut, path, `{"enabled":true}`), http.StatusOK)
	if rec := do(owner, http.MethodPut, path, `{"enabled":false}`); rec.Code != http.StatusConflict {
		t.Errorf("after revoke: status %d, want 409", rec.Code)
	}
	actions := auditActions(t, admin)
	if !contains(actions, models.AuditProjectPublicAllow) || !contains(actions, models.AuditProjectPublicRevoke) {
		t.Errorf("audit = %v", actions)
	}
}

func TestNewProjectsStartPrivate(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	sso := WithTokenPolicy(TokenPolicy{SSO: true})
	for name, c := range map[string]struct {
		opts []Option
		want bool
	}{
		"private":     {[]Option{WithAppProtection(&fakeProtection{}), sso}, true},
		"no-sso":      {[]Option{WithAppProtection(&fakeProtection{})}, false},
		"no-routing":  {[]Option{sso, WithSignInRequired(true)}, false},
		"also-strict": {[]Option{WithAppProtection(&fakeProtection{}), sso, WithSignInRequired(true)}, true},
	} {
		owner := withToken(NewHandler(f.st, &fakeResolver{}, "http://git.test", c.opts...), f.owner)
		created := decode[models.ProjectInfo](t, do(owner, http.MethodPost, "/api/projects", `{"name":"`+name+`"}`), http.StatusCreated)
		got := decode[AppAuthInfo](t, do(owner, http.MethodGet, "/api/projects/"+name+"/app-auth", ""), http.StatusOK)
		if created.AppProtected != c.want || got.Protected != c.want || len(got.Grants) != 0 {
			t.Errorf("%s: response %t, setting %+v; want protected %t with no grants", name, created.AppProtected, got, c.want)
		}
	}
	if !contains(auditActions(t, withToken(f.h, f.adminToken)), models.AuditAppProtect) {
		t.Error("turning sign-in on for a new project isn't audited")
	}
}

func TestAskToMakePublic(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	routes := &fakeProtection{}
	h := NewHandler(f.st, &fakeResolver{}, "http://git.test", WithAppProtection(routes), WithSignInRequired(true))
	owner, admin := withToken(h, f.owner), withToken(h, f.adminToken)
	const path, answer = "/api/projects/demo/app-auth", "/api/admin/projects/demo/public"
	const ask = `{"enabled":false,"reason":"a game"}`
	put := func(who http.Handler, body string) AppAuthInfo {
		t.Helper()
		return decode[AppAuthInfo](t, do(who, http.MethodPut, path, body), http.StatusOK)
	}
	respond := func(body string) {
		t.Helper()
		if rec := do(admin, http.MethodPost, answer, body); rec.Code != http.StatusNoContent {
			t.Fatalf("answer %s: status %d %s", body, rec.Code, rec.Body)
		}
	}
	put(owner, `{"enabled":true}`)

	// Asking changes nothing yet, and admins see it.
	if a := put(owner, ask); !a.Protected || a.PublicRequest != "a game" || !a.PublicNeedsApproval {
		t.Fatalf("after asking: %+v", a)
	}
	apps := decode[models.AppInventory](t, do(admin, http.MethodGet, "/api/admin/apps", ""), http.StatusOK)
	if len(apps.Apps) == 0 || !contains(apps.Apps[0].Attention, "asks to be public: a game") {
		t.Errorf("inventory = %+v", apps.Apps)
	}
	// Declined: still private, and the request is gone.
	respond(`{"allowed":false}`)
	if a := put(owner, `{"enabled":true}`); !a.Protected || a.PublicRequest != "" {
		t.Errorf("after declining: %+v", a)
	}
	// Approved with no new reason: public, with the routes updated.
	put(owner, ask)
	routes.applied = nil
	respond(`{"allowed":true}`)
	p, err := f.st.GetProjectBySlug(context.Background(), "demo")
	if err != nil || !p.PublicAllowed || p.PublicReason != "a game" || p.PublicRequest != "" {
		t.Errorf("project = %+v, %v", p, err)
	}
	if a := decode[AppAuthInfo](t, do(owner, http.MethodGet, path, ""), http.StatusOK); a.Protected || len(routes.applied) != 1 {
		t.Errorf("after approval: %+v, routes %v", a, routes.applied)
	}
	// An admin's own reason is the permission.
	respond(`{"allowed":false}`)
	put(owner, `{"enabled":true}`)
	if a := put(admin, ask); a.Protected {
		t.Errorf("admin: %+v", a)
	}
	if rec := do(owner, http.MethodPut, path, `{"enabled":true}`); rec.Code != http.StatusOK {
		t.Fatal(rec.Code)
	}
	respond(`{"allowed":false}`)
	if rec := do(owner, http.MethodPut, path, `{"enabled":false,"reason":"`+strings.Repeat("x", maxPublicReason+1)+`"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("long reason: status %d", rec.Code)
	}
	actions := auditActions(t, admin)
	for _, want := range []string{models.AuditProjectPublicRequest, models.AuditProjectPublicDecline, models.AuditProjectPublicAllow} {
		if !contains(actions, want) {
			t.Errorf("audit %v lacks %s", actions, want)
		}
	}
}

func TestOverrideNeedsThePreview(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, &fakeResolver{})
	if err := f.st.CreateDeployment(ctx, &models.Deployment{ID: "dep_pv", ProjectID: "prj_1", CommitSHA: strings.Repeat("a", 40), Branch: "b",
		Trigger: models.TriggerPush, Status: models.StatusBuilding, Target: models.TargetPreview}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.FinishBuild(ctx, "dep_pv", models.BuildResult{Status: models.StatusChecksFailed}); err != nil {
		t.Fatal(err)
	}
	const path = "/api/projects/demo/deployments/dep_pv/override-checks"
	admin := withToken(f.h, f.adminToken)
	if rec := do(admin, http.MethodPost, path, `{"reason":"x"}`); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "preview of b") {
		t.Errorf("without a preview: %d %s", rec.Code, rec.Body)
	}
	if _, err := f.st.TouchPreview(ctx, "prj_1", "demo", "b", time.Now()); err != nil {
		t.Fatal(err)
	}
	if rec := do(admin, http.MethodPost, path, `{"reason":"x"}`); rec.Code != http.StatusAccepted {
		t.Errorf("with a preview: %d %s", rec.Code, rec.Body)
	}
}
