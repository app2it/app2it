package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/sso"
)

func TestScopedTokens(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	owner := withToken(f.h, f.owner)
	decode[models.ProjectInfo](t, do(owner, http.MethodPost, "/api/projects", `{"name":"second"}`), http.StatusCreated)

	for body, want := range map[string]int{
		`{"name":"x","role":"owner"}`:                    http.StatusBadRequest,
		`{"name":"x","expires_in":"forever"}`:            http.StatusBadRequest,
		`{"name":"x","expires_in":"9000h"}`:              http.StatusBadRequest,
		`{"name":"x","projects":["not-mine"]}`:           http.StatusNotFound,
		`{"name":"x","projects":["demo"],"role":"boss"}`: http.StatusBadRequest,
	} {
		if c := do(owner, http.MethodPost, "/api/tokens", body).Code; c != want {
			t.Errorf("%s: %d, want %d", body, c, want)
		}
	}
	res := decode[models.CreateTokenResponse](t, do(owner, http.MethodPost, "/api/tokens",
		`{"name":"ci","projects":["demo"],"role":"viewer","expires_in":"720h"}`), http.StatusCreated)
	if !res.APIToken.Scoped() || res.APIToken.ExpiresAt == nil || res.APIToken.ScopeRole != "viewer" {
		t.Fatalf("token = %+v", res.APIToken)
	}
	ci := withToken(f.h, res.Token)

	// Within its project, capped at viewer.
	if p := decode[models.ProjectInfo](t, do(ci, http.MethodGet, "/api/projects/demo", ""), http.StatusOK); p.Role != "viewer" {
		t.Fatalf("scoped role = %q", p.Role)
	}
	if c := do(ci, http.MethodPost, "/api/projects/demo/deployments", `{}`).Code; c != http.StatusForbidden {
		t.Fatalf("viewer-capped deploy: %d", c)
	}
	// Outside it, nothing.
	if c := do(ci, http.MethodGet, "/api/projects/second", "").Code; c != http.StatusNotFound {
		t.Fatalf("project outside the scope: %d", c)
	}
	if list := decode[[]models.ProjectInfo](t, do(ci, http.MethodGet, "/api/projects", ""), http.StatusOK); len(list) != 1 || list[0].Slug != "demo" {
		t.Fatalf("scoped list = %+v", list)
	}
	// Only project endpoints.
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/tokens"}, {http.MethodPost, "/api/tokens"}, {http.MethodPost, "/api/projects"},
		{http.MethodGet, "/api/orgs"}, {http.MethodGet, "/api/projects/demo/access"},
	} {
		if code := do(ci, c.method, c.path, `{"name":"y"}`).Code; code != http.StatusForbidden {
			t.Errorf("scoped token %s %s: %d", c.method, c.path, code)
		}
	}
	if c := do(ci, http.MethodGet, "/api/me", "").Code; c != http.StatusOK {
		t.Errorf("scoped /api/me: %d", c)
	}
	// Git follows the same cap.
	body, _ := json.Marshal(models.AuthorizeRequest{Token: res.Token, Slug: "demo", Action: models.GitWrite})
	if c := do(NewInternalHandler(f.st, ""), http.MethodPost, "/internal/authorize", string(body)).Code; c != http.StatusForbidden {
		t.Fatalf("viewer-capped git push: %d", c)
	}
}

func TestServiceAccounts(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	admin, other := withToken(f.h, f.adminToken), withToken(f.h, f.other)
	decode[OrgInfo](t, do(admin, http.MethodPost, "/api/orgs", `{"slug":"payments"}`), http.StatusCreated)
	decode[models.OrgMembership](t, do(admin, http.MethodPut, "/api/orgs/payments/members/other@example.com", `{"role":"owner"}`), http.StatusOK)
	decode[models.ProjectInfo](t, do(other, http.MethodPost, "/api/projects", `{"name":"pay-api","org":"payments"}`), http.StatusCreated)
	decode[models.ProjectInfo](t, do(other, http.MethodPost, "/api/projects", `{"name":"pay-web","org":"payments"}`), http.StatusCreated)

	if c := do(withToken(f.h, f.owner), http.MethodPost, "/api/orgs/payments/service-accounts", `{"name":"ci"}`).Code; c != http.StatusNotFound {
		t.Fatalf("non-member creating a service account: %d", c)
	}
	sa := decode[ServiceAccount](t, do(other, http.MethodPost, "/api/orgs/payments/service-accounts", `{"name":"ci"}`), http.StatusCreated)
	if sa.Email != "ci.payments@service.invalid" {
		t.Fatalf("service account = %+v", sa)
	}
	if c := do(other, http.MethodPost, "/api/orgs/payments/service-accounts", `{"name":"ci"}`).Code; c != http.StatusConflict {
		t.Fatalf("duplicate: %d", c)
	}
	if list := decode[[]ServiceAccount](t, do(other, http.MethodGet, "/api/orgs/payments/service-accounts", ""), http.StatusOK); len(list) != 1 {
		t.Fatalf("list = %+v", list)
	}
	tok := decode[models.CreateTokenResponse](t, do(other, http.MethodPost, "/api/orgs/payments/service-accounts/ci/tokens",
		`{"projects":["pay-api"],"role":"builder"}`), http.StatusCreated)
	if tok.APIToken.Name != "ci" || !tok.APIToken.Scoped() {
		t.Fatalf("token = %+v", tok.APIToken)
	}
	ci := withToken(f.h, tok.Token)

	// The token grants nothing beyond the account's own roles: none yet.
	if c := do(ci, http.MethodPost, "/api/projects/pay-api/deployments", `{}`).Code; c != http.StatusNotFound {
		t.Fatalf("service account without a team: %d", c)
	}
	decode[TeamInfo](t, do(other, http.MethodPost, "/api/orgs/payments/teams", `{"slug":"deployers"}`), http.StatusCreated)
	decode[TeamInfo](t, do(other, http.MethodPut, "/api/orgs/payments/teams/deployers/members/"+sa.Email, ""), http.StatusOK)
	for _, p := range []string{"pay-api", "pay-web"} {
		decode[[]AccessEntry](t, do(other, http.MethodPut, "/api/projects/"+p+"/access/deployers", `{"role":"maintainer"}`), http.StatusOK)
	}
	if c := do(ci, http.MethodPost, "/api/projects/pay-api/deployments", `{}`).Code; c != http.StatusAccepted {
		t.Fatalf("service account deploy: %d", c)
	}
	if c := do(ci, http.MethodPatch, "/api/projects/pay-api", `{"manual_deploy":true}`).Code; c != http.StatusForbidden {
		t.Fatalf("builder-capped settings change: %d", c)
	}
	if c := do(ci, http.MethodGet, "/api/projects/pay-web", "").Code; c != http.StatusNotFound {
		t.Fatalf("project outside the token's scope: %d", c)
	}
	// Tokens for projects outside the organization are refused.
	if c := do(other, http.MethodPost, "/api/orgs/payments/service-accounts/ci/tokens", `{"projects":["demo"]}`).Code; c != http.StatusNotFound {
		t.Fatalf("token for another org's project: %d", c)
	}

	// Single sign-on and provisioning never see service accounts.
	u, _ := f.st.GetUserByEmail(context.Background(), sa.Email)
	sh := &ssoHandler{store: f.st}
	if got, msg := sh.resolveUser(context.Background(), &sso.Identity{Subject: "x", Email: sa.Email, EmailVerified: true}); got != nil || !strings.Contains(msg, "Service accounts") {
		t.Fatalf("SSO as a service account: %+v %q", got, msg)
	}
	if _, _, err := (&scimHandler{store: f.st}).current(context.Background(), u.ID); err == nil {
		t.Fatal("SCIM sees the service account")
	}

	if c := do(other, http.MethodDelete, "/api/orgs/payments/service-accounts/ci", "").Code; c != http.StatusNoContent {
		t.Fatalf("delete: %d", c)
	}
	if c := do(ci, http.MethodGet, "/api/me", "").Code; c != http.StatusUnauthorized {
		t.Fatalf("deleted service account's token: %d", c)
	}
}

// A scoped token of a platform admin works inside its projects, and doesn't
// carry the admin's own powers.
func TestAnAdminsScopedTokenIsNoAdmin(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	stoppedDeployment(t, f)
	admin := withToken(f.h, f.adminToken)
	res := decode[models.CreateTokenResponse](t, do(admin, http.MethodPost, "/api/tokens", `{"name":"ci","projects":["demo"]}`), http.StatusCreated)
	ci := withToken(f.h, res.Token)
	if rec := do(ci, http.MethodPost, "/api/projects/demo/deployments/dep_stopped/override-checks", `{"reason":"x"}`); rec.Code != http.StatusForbidden {
		t.Errorf("override: %d %s", rec.Code, rec.Body)
	}
	if rec := do(admin, http.MethodPost, "/api/projects/demo/disable", `{"reason":"leak"}`); rec.Code != http.StatusOK {
		t.Fatalf("admin disable: %d %s", rec.Code, rec.Body)
	}
	if rec := do(ci, http.MethodPost, "/api/projects/demo/enable", ""); rec.Code != http.StatusForbidden {
		t.Errorf("enable: %d %s", rec.Code, rec.Body)
	}
	if rec := do(admin, http.MethodPost, "/api/projects/demo/enable", ""); rec.Code != http.StatusOK {
		t.Fatalf("admin enable: %d %s", rec.Code, rec.Body)
	}
	// What it disables, the project's maintainers can enable.
	if rec := do(ci, http.MethodPost, "/api/projects/demo/disable", `{"reason":"ci"}`); rec.Code != http.StatusOK {
		t.Fatalf("disable: %d %s", rec.Code, rec.Body)
	}
	if rec := do(withToken(f.h, f.owner), http.MethodPost, "/api/projects/demo/enable", ""); rec.Code != http.StatusOK {
		t.Errorf("owner enable: %d %s", rec.Code, rec.Body)
	}
}
