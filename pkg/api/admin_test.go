package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/app2it/app2it/pkg/auth"
	"github.com/app2it/app2it/pkg/models"
)

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder, status int) T {
	t.Helper()
	var v T
	if rec.Code != status {
		t.Fatalf("status %d, want %d: %s", rec.Code, status, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %s: %v", rec.Body, err)
	}
	return v
}

// auditLogOf returns the audit log as the API shows it.
func auditLogOf(t *testing.T, admin http.Handler) []models.AuditEntry {
	t.Helper()
	return decode[[]models.AuditEntry](t, do(admin, http.MethodGet, "/api/admin/audit?limit=1000", ""), http.StatusOK)
}

func storedEvents(entries []models.AuditEntry) []*models.AuditEvent {
	out := make([]*models.AuditEvent, len(entries))
	for i := range entries {
		out[i] = &entries[i].AuditEvent
	}
	return out
}

// auditActions returns the audit log's actions after checking its chain.
func auditActions(t *testing.T, admin http.Handler) []string {
	t.Helper()
	events := auditLogOf(t, admin)
	if _, err := models.VerifyAuditChain(storedEvents(events), 0, ""); err != nil {
		t.Fatalf("audit chain: %v", err)
	}
	var actions []string
	for _, e := range events {
		actions = append(actions, e.Action)
	}
	return actions
}

func TestAdminRoutesRequireAdmin(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	owner := withToken(f.h, f.owner)
	for _, route := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/admin/users", ""},
		{http.MethodGet, "/api/admin/users/other@example.com", ""},
		{http.MethodPost, "/api/admin/users/other@example.com/disable", ""},
		{http.MethodPost, "/api/admin/users/other@example.com/enable", ""},
		{http.MethodPost, "/api/admin/users/other@example.com/delete", `{"reason":"x"}`},
		{http.MethodPost, "/api/admin/users/other@example.com/erase", `{"confirm":"other@example.com"}`},
		{http.MethodPost, "/api/admin/users/other@example.com/tokens/reset", `{}`},
		{http.MethodGet, "/api/admin/projects", ""},
		{http.MethodPost, "/api/admin/projects/demo/transfer", `{"owner":"owner@example.com"}`},
		{http.MethodGet, "/api/admin/audit", ""},
	} {
		if rec := do(owner, route.method, route.path, route.body); rec.Code != http.StatusForbidden {
			t.Errorf("%s %s as non-admin: status %d, want 403", route.method, route.path, rec.Code)
		}
	}
	if actions := auditActions(t, withToken(f.h, f.adminToken)); len(actions) != 0 {
		t.Errorf("denied requests were audited as actions: %v", actions)
	}
}

func TestAdminListAndShowUsers(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	admin := withToken(f.h, f.adminToken)
	list := decode[[]models.UserSummary](t, do(admin, http.MethodGet, "/api/admin/users", ""), http.StatusOK)
	if len(list) != 3 || list[0].Email != "owner@example.com" || list[0].ProjectCount != 1 || list[0].Status != "active" {
		t.Fatalf("list = %+v", list)
	}
	if list[0].LastTokenUse != nil {
		t.Errorf("owner never used a token, LastTokenUse = %v", list[0].LastTokenUse)
	}
	// The admin's own request counts as a token use.
	if list[2].LastTokenUse == nil {
		t.Error("admin's token use not reported")
	}

	byEmail := decode[models.UserSummary](t, do(admin, http.MethodGet, "/api/admin/users/OWNER@example.com", ""), http.StatusOK)
	byID := decode[models.UserSummary](t, do(admin, http.MethodGet, "/api/admin/users/"+byEmail.ID, ""), http.StatusOK)
	if byEmail.ID != byID.ID || len(byID.Projects) != 1 || byID.Projects[0] != "demo" {
		t.Fatalf("show = %+v / %+v", byEmail, byID)
	}
	if rec := do(admin, http.MethodGet, "/api/admin/users/ghost@example.com", ""); rec.Code != http.StatusNotFound {
		t.Errorf("unknown user: status %d", rec.Code)
	}
}

func TestAdminDisableAndEnable(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	admin := withToken(f.h, f.adminToken)
	owner := withToken(f.h, f.owner)

	decode[models.UserSummary](t, do(admin, http.MethodPost, "/api/admin/users/owner@example.com/disable", ""), http.StatusOK)
	rec := do(owner, http.MethodGet, "/api/me", "")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "disabled") {
		t.Fatalf("disabled user: status %d: %s", rec.Code, rec.Body)
	}
	// Git access goes through the same check.
	if _, _, err := auth.Authenticate(context.Background(), f.st, f.owner); err == nil {
		t.Fatal("disabled user's token still authenticates")
	}
	// Disabling twice is harmless; the project keeps its owner.
	decode[models.UserSummary](t, do(admin, http.MethodPost, "/api/admin/users/owner@example.com/disable", ""), http.StatusOK)
	if p, _ := f.st.GetProjectBySlug(context.Background(), "demo"); p.OwnerID == "" {
		t.Error("disabling removed project ownership")
	}

	u := decode[models.UserSummary](t, do(admin, http.MethodPost, "/api/admin/users/owner@example.com/enable", ""), http.StatusOK)
	if u.Status != "active" {
		t.Fatalf("enabled status = %s", u.Status)
	}
	if rec := do(owner, http.MethodGet, "/api/me", ""); rec.Code != http.StatusOK {
		t.Fatalf("re-enabled user: status %d", rec.Code)
	}
	if got := auditActions(t, admin); strings.Join(got, ",") != "user.disable,user.disable,user.enable" {
		t.Errorf("audit = %v", got)
	}
}

func TestAdminCannotLockThemselvesOut(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	admin := withToken(f.h, f.adminToken)
	for _, route := range []struct{ path, body string }{
		{"/api/admin/users/admin@example.com/disable", ""},
		{"/api/admin/users/admin@example.com/delete", `{"reason":"oops"}`},
		{"/api/admin/users/admin@example.com/tokens/reset", `{"issue":true}`},
	} {
		if rec := do(admin, http.MethodPost, route.path, route.body); rec.Code != http.StatusConflict {
			t.Errorf("%s on self: status %d, want 409", route.path, rec.Code)
		}
	}
	if rec := do(admin, http.MethodGet, "/api/me", ""); rec.Code != http.StatusOK {
		t.Fatalf("admin locked out: %d", rec.Code)
	}
}

func TestAdminSoftDeleteAndTransfer(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	admin := withToken(f.h, f.adminToken)

	if rec := do(admin, http.MethodPost, "/api/admin/users/owner@example.com/delete", `{"reason":"  "}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("delete without reason: status %d", rec.Code)
	}
	deleted := decode[models.UserSummary](t, do(admin, http.MethodPost, "/api/admin/users/owner@example.com/delete", `{"reason":"left the company"}`), http.StatusOK)
	if deleted.Status != "deleted" || deleted.DeleteReason != "left the company" || deleted.DeletedBy == "" {
		t.Fatalf("deleted = %+v", deleted)
	}
	if rec := do(withToken(f.h, f.owner), http.MethodGet, "/api/me", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("deleted user's token: status %d, want 401", rec.Code)
	}
	if rec := do(admin, http.MethodPost, "/api/admin/users/owner@example.com/delete", `{"reason":"again"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("delete twice: status %d", rec.Code)
	}
	if rec := do(admin, http.MethodPost, "/api/admin/users/owner@example.com/enable", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("enable deleted user: status %d", rec.Code)
	}

	// Hidden from the default list, shown with ?all=1 and by direct lookup.
	if list := decode[[]models.UserSummary](t, do(admin, http.MethodGet, "/api/admin/users", ""), http.StatusOK); len(list) != 2 {
		t.Fatalf("default list includes deleted user: %+v", list)
	}
	if list := decode[[]models.UserSummary](t, do(admin, http.MethodGet, "/api/admin/users?all=1", ""), http.StatusOK); len(list) != 3 {
		t.Fatalf("full list: %+v", list)
	}
	decode[models.UserSummary](t, do(admin, http.MethodGet, "/api/admin/users/owner@example.com", ""), http.StatusOK)

	// The project keeps running and is flagged for a new owner.
	projects := decode[[]models.AdminProject](t, do(admin, http.MethodGet, "/api/admin/projects", ""), http.StatusOK)
	if len(projects) != 1 || !projects[0].NeedsOwner || projects[0].OwnerStatus != "deleted" || projects[0].OwnerEmail != "owner@example.com" {
		t.Fatalf("projects = %+v", projects)
	}
	if rec := do(admin, http.MethodPost, "/api/admin/projects/demo/transfer", `{"owner":"owner@example.com"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("transfer to deleted user: status %d, want 400", rec.Code)
	}
	if rec := do(admin, http.MethodPost, "/api/admin/projects/nope/transfer", `{"owner":"other@example.com"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("transfer unknown project: status %d", rec.Code)
	}
	moved := decode[models.AdminProject](t, do(admin, http.MethodPost, "/api/admin/projects/demo/transfer", `{"owner":"Other@example.com"}`), http.StatusOK)
	if moved.NeedsOwner || moved.OwnerEmail != "other@example.com" {
		t.Fatalf("after transfer: %+v", moved)
	}
	if rec := do(withToken(f.h, f.other), http.MethodGet, "/api/projects/demo", ""); rec.Code != http.StatusOK {
		t.Fatalf("new owner cannot see the project: %d", rec.Code)
	}
	if got := auditActions(t, admin); strings.Join(got, ",") != "user.delete,project.transfer" {
		t.Errorf("audit = %v", got)
	}
}

func TestAdminLinkSSO(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	admin := withToken(f.h, f.adminToken)
	const path = "/api/admin/users/other@example.com/sso-subject"
	got := decode[models.UserSummary](t, do(admin, http.MethodPost, path, `{"subject":" 00u1 "}`), http.StatusOK)
	if got.SSOSubject != "00u1" {
		t.Fatalf("linked = %+v", got)
	}
	if rec := do(admin, http.MethodPost, path, `{"subject":"00u1"}`); rec.Code != http.StatusOK {
		t.Fatalf("relink to the same subject: status %d", rec.Code)
	}
	if rec := do(admin, http.MethodPost, path, `{"subject":"00u2"}`); rec.Code != http.StatusConflict {
		t.Fatalf("change without replace: status %d", rec.Code)
	}
	if rec := do(admin, http.MethodPost, path, `{"subject":""}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty subject: status %d", rec.Code)
	}
	if rec := do(admin, http.MethodPost, "/api/admin/users/admin@example.com/sso-subject", `{"subject":"00u1"}`); rec.Code != http.StatusConflict {
		t.Fatalf("subject of another user: status %d", rec.Code)
	}
	if rec := do(withToken(f.h, f.other), http.MethodPost, path, `{"subject":"00u9"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin: status %d", rec.Code)
	}
	got = decode[models.UserSummary](t, do(admin, http.MethodPost, path, `{"subject":"00u2","replace":true}`), http.StatusOK)
	if got.SSOSubject != "00u2" {
		t.Fatalf("replaced = %+v", got)
	}
	events := auditLogOf(t, admin)
	if len(events) != 2 || events[0].Action != models.AuditUserSSOLink || events[0].Detail["subject"] != "00u1" || events[0].Detail["previous"] != "" ||
		events[1].Detail["subject"] != "00u2" || events[1].Detail["previous"] != "00u1" {
		t.Fatalf("audit = %+v", events)
	}
}

func TestAdminResetTokens(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	admin := withToken(f.h, f.adminToken)
	reset := decode[models.ResetTokensResponse](t, do(admin, http.MethodPost, "/api/admin/users/other@example.com/tokens/reset", `{"issue":true,"name":"replacement"}`), http.StatusOK)
	if reset.Revoked != 1 || reset.Token == "" || reset.APIToken == nil || reset.APIToken.Name != "replacement" {
		t.Fatalf("reset = %+v", reset)
	}
	if rec := do(withToken(f.h, f.other), http.MethodGet, "/api/me", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("old token: status %d", rec.Code)
	}
	if rec := do(withToken(f.h, reset.Token), http.MethodGet, "/api/me", ""); rec.Code != http.StatusOK {
		t.Fatalf("replacement token: status %d", rec.Code)
	}
	revokeOnly := decode[models.ResetTokensResponse](t, do(admin, http.MethodPost, "/api/admin/users/other@example.com/tokens/reset", `{}`), http.StatusOK)
	if revokeOnly.Revoked != 1 || revokeOnly.Token != "" {
		t.Fatalf("revoke only = %+v", revokeOnly)
	}
	if rec := do(withToken(f.h, reset.Token), http.MethodGet, "/api/me", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked replacement: status %d", rec.Code)
	}
	events := auditLogOf(t, admin)
	if len(events) != 2 || events[0].Detail["revoked"] != "1" || events[0].Detail["issued"] != "replacement" {
		t.Fatalf("audit = %+v", events)
	}
	for _, e := range events {
		if strings.Contains(e.Hash+e.PrevHash+e.Actor+e.Detail["issued"], reset.Token) {
			t.Fatal("audit event contains the issued token")
		}
	}
}

func TestAdminCreateUserIsAudited(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	admin := withToken(f.h, f.adminToken)
	req := httptest.NewRequest(http.MethodPost, "/api/admin/users", strings.NewReader(`{"email":"new@example.com","admin":true}`))
	req.Header.Set("X-Forwarded-For", "198.51.100.9, 203.0.113.50")
	rec := httptest.NewRecorder()
	admin.ServeHTTP(rec, req)
	created := decode[models.CreateUserResponse](t, rec, http.StatusCreated)

	events := auditLogOf(t, admin)
	if len(events) != 1 {
		t.Fatalf("audit = %+v", events)
	}
	e := events[0]
	if e.Action != models.AuditUserCreate || e.TargetID != created.User.ID || e.Actor != "admin@example.com" ||
		e.Names[e.TargetID] != "new@example.com" || e.Detail["admin"] != "true" {
		t.Fatalf("event = %+v", e)
	}
	// The load balancer appends the address it saw; earlier entries are the
	// client's own claims.
	if e.Source != "203.0.113.50" {
		t.Errorf("source = %q, want the address the load balancer saw", e.Source)
	}

	// Paging with ?after continues the chain.
	if page := decode[[]*models.AuditEvent](t, do(admin, http.MethodGet, "/api/admin/audit?after=1", ""), http.StatusOK); len(page) != 0 {
		t.Errorf("page after the last event = %+v", page)
	}
	if rec := do(admin, http.MethodGet, "/api/admin/audit?after=x", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("bad cursor: status %d", rec.Code)
	}
}
