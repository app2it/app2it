package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/sso"
	"github.com/app2it/app2it/pkg/store"
)

// noEmailsLogged checks, when the test ends, that none of the audit events it
// caused contains an email address: events can't be edited afterwards.
func noEmailsLogged(t *testing.T, st store.Store) {
	t.Helper()
	t.Cleanup(func() {
		events, err := st.ListAuditEvents(context.Background(), 0, 10000)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range events {
			if raw, _ := json.Marshal(e); strings.Contains(string(raw), "@") {
				t.Errorf("audit event contains an email address: %s", raw)
			}
		}
	})
}

func (f *apiFixture) userID(email string) string {
	u, err := f.st.GetUserByEmail(context.Background(), email)
	if err != nil {
		return ""
	}
	return u.ID
}

func TestAdminEraseUser(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	admin := withToken(f.h, f.adminToken)
	const path = "/api/admin/users/owner@example.com/erase"
	const confirm = `{"confirm":"Owner@example.com"}`
	id := f.userID("owner@example.com")

	decode[models.CreateTokenResponse](t, do(withToken(f.h, f.owner), http.MethodPost, "/api/tokens", `{"name":"ci"}`), http.StatusCreated)
	if rec := do(admin, http.MethodPost, path, confirm); rec.Code != http.StatusConflict {
		t.Fatalf("erase an active user: %d %s", rec.Code, rec.Body)
	}
	decode[models.UserSummary](t, do(admin, http.MethodPost, "/api/admin/users/owner@example.com/delete", `{"reason":"left"}`), http.StatusOK)
	if log := auditLogOf(t, admin); log[0].Actor != "owner@example.com" || log[1].Names[id] != "owner@example.com" {
		t.Fatalf("log before erasing = %+v", log)
	}
	if rec := do(admin, http.MethodPost, path, `{"confirm":"other@example.com"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("erase without the right address: %d", rec.Code)
	}
	erased := decode[models.UserSummary](t, do(admin, http.MethodPost, path, confirm), http.StatusOK)
	if erased.ID != id || erased.Email != models.ErasedEmail(id) || erased.Name != "" || erased.Status != "erased" {
		t.Fatalf("erased = %+v", erased)
	}
	if rec := do(admin, http.MethodPost, "/api/admin/users/"+id+"/erase", confirm); rec.Code != http.StatusConflict {
		t.Fatalf("erase twice: %d", rec.Code)
	}

	// Every event is still there and verifies; only the names shown changed.
	log := auditLogOf(t, admin)
	if _, err := models.VerifyAuditChain(storedEvents(log), 0, ""); err != nil {
		t.Fatal(err)
	}
	if len(log) != 3 || log[0].ActorID != id || log[0].Actor != models.ErasedEmail(id) || log[2].Action != models.AuditUserErase || log[2].TargetID != id {
		t.Fatalf("log after erasing = %+v", log)
	}
	for _, page := range []string{"/api/admin/audit", "/api/admin/users?all=1", "/api/admin/projects", "/api/admin/apps", "/api/projects/demo/activity"} {
		if rec := do(admin, http.MethodGet, page, ""); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "owner@example.com") {
			t.Errorf("%s still shows the address: %d %s", page, rec.Code, rec.Body)
		}
	}

	// The address is free, and the new account inherits nothing.
	created := decode[models.CreateUserResponse](t, do(admin, http.MethodPost, "/api/admin/users", `{"email":"owner@example.com"}`), http.StatusCreated)
	if created.User.ID == id {
		t.Fatal("the new account reused the erased one's ID")
	}
	if u := decode[models.UserSummary](t, do(admin, http.MethodGet, "/api/admin/users/owner@example.com", ""), http.StatusOK); u.ID != created.User.ID || u.ProjectCount != 0 {
		t.Fatalf("new account = %+v", u)
	}
}

// Some providers use the email address as the sign-in's subject.
func TestRefusedSignInKeepsAnEmailSubjectOutOfTheLog(t *testing.T) {
	f := newSSOFixture(t)
	f.idp.next = &sso.Identity{Subject: "eve@example.com", Email: "eve@example.com", EmailVerified: true}
	rec := f.browser.do(http.MethodGet, "/auth/login", nil)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "no app2it account for eve@example.com") {
		t.Fatalf("refusal: %d %s", rec.Code, rec.Body)
	}
	events, _ := f.st.ListAuditEvents(context.Background(), 0, 10)
	if len(events) != 1 || events[0].Detail["reason"] != "There is no app2it account for this email address. Ask your platform admin for access." {
		t.Fatalf("events = %+v", events)
	}
}
