package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/appit-platform/appit/pkg/models"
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
