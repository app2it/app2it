package storetest

import (
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

func testEraseUser(t *testing.T, s store.Store) {
	for id, email := range map[string]string{"usr_admin": "admin@example.com", "usr_1": "ada@example.com", "usr_2": "bob@example.com"} {
		mustCreateUser(t, s, id, email)
	}
	if err := s.CreateProject(ctx, &models.Project{ID: "prj_1", OwnerID: "usr_1", Slug: "shop"}); err != nil {
		t.Fatal(err)
	}
	limit := 3
	for _, id := range []string{"usr_1", "usr_2"} {
		if err := s.SetUserSSOSubject(ctx, id, "sub-"+id); err != nil {
			t.Fatal(err)
		}
		if err := s.SetSCIMProfile(ctx, &models.SCIMProfile{UserID: id, UserName: "name-" + id, ExternalID: "ext-" + id, GivenName: "Given", FamilyName: "Family"}); err != nil {
			t.Fatal(err)
		}
		if err := s.SetMemberQuota(ctx, models.DefaultOrgID, id, &limit, event(models.AuditQuotaMember, "user", id)); err != nil {
			t.Fatal(err)
		}
		if err := s.SetAppGrant(ctx, &models.AppGrant{ProjectID: "prj_1", SubjectType: models.AppGrantUser, SubjectID: id, Role: "user"}, true, nil); err != nil {
			t.Fatal(err)
		}
		if err := s.RecordAppVisit(ctx, "prj_1", id, time.Now()); err != nil {
			t.Fatal(err)
		}
	}

	wantErr(t, s.EraseUser(ctx, "ghost", event(models.AuditUserErase, "user", "ghost")), store.ErrNotFound, "erase unknown")
	wantErr(t, s.EraseUser(ctx, "usr_1", event(models.AuditUserErase, "user", "usr_1")), store.ErrNotFound, "erase an active user")
	if err := s.SoftDeleteUser(ctx, "usr_1", "left", event(models.AuditUserDelete, "user", "usr_1")); err != nil {
		t.Fatal(err)
	}
	before := auditLog(t, s)
	if err := s.EraseUser(ctx, "usr_1", event(models.AuditUserErase, "user", "usr_1")); err != nil {
		t.Fatalf("erase: %v", err)
	}
	wantErr(t, s.EraseUser(ctx, "usr_1", event(models.AuditUserErase, "user", "usr_1")), store.ErrNotFound, "erase twice")

	u, err := s.GetUserByID(ctx, "usr_1")
	if err != nil || u.Email != "erased user (usr_1)" || u.Name != "" || u.SSOSubject != "" || u.DeleteReason != "" ||
		u.DeletedAt == nil || u.DeletedBy != "usr_admin" || u.ErasedAt == nil || u.Active() || u.Status() != "erased" {
		t.Fatalf("erased user = %+v, %v", u, err)
	}
	_, err = s.GetUserByEmail(ctx, "ada@example.com")
	wantErr(t, err, store.ErrNotFound, "look up the erased address")
	_, err = s.GetUserBySSOSubject(ctx, "sub-usr_1")
	wantErr(t, err, store.ErrNotFound, "look up the erased sign-in")
	_, err = s.GetSCIMProfile(ctx, "usr_1")
	wantErr(t, err, store.ErrNotFound, "read the erased profile")

	// The log only grew, by one event, and usage history is untouched.
	after := auditLog(t, s)
	if len(after) != len(before)+1 || after[len(after)-1].Action != models.AuditUserErase {
		t.Fatalf("log went from %d to %d events", len(before), len(after))
	}
	for i := range before {
		if before[i].Hash != after[i].Hash {
			t.Fatalf("event %d changed", i+1)
		}
	}
	day := time.Now().Add(-time.Hour)
	if _, people, err := s.AppVisitCounts(ctx, "prj_1", day, time.Now().Add(time.Hour)); err != nil || people != 2 {
		t.Errorf("visits after erasing = %d people, %v", people, err)
	}

	// The project keeps its owner's ID, and nobody else is affected.
	if p, err := s.GetProjectByID(ctx, "prj_1"); err != nil || p.OwnerID != "usr_1" {
		t.Errorf("project = %+v, %v", p, err)
	}
	if u, _ := s.GetUserByID(ctx, "usr_2"); u.Email != "bob@example.com" || u.SSOSubject != "sub-usr_2" {
		t.Errorf("other user = %+v", u)
	}
	if _, err := s.GetSCIMProfile(ctx, "usr_2"); err != nil {
		t.Errorf("other user's profile: %v", err)
	}
	quotas, err := s.ListMemberQuotas(ctx, models.DefaultOrgID)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range quotas {
		if q.UserID == "usr_1" {
			t.Errorf("quota left: %+v", q)
		}
	}
	policy, err := s.GetAppAuthPolicy(ctx, "prj_1")
	if err != nil || len(policy.Grants) != 1 || policy.Grants[0].SubjectID != "usr_2" {
		t.Errorf("app grants = %+v, %v", policy, err)
	}

	// The address and the provider's IDs can be used again.
	mustCreateUser(t, s, "usr_3", "ada@example.com")
	if err := s.SetUserSSOSubject(ctx, "usr_3", "sub-usr_1"); err != nil {
		t.Errorf("reuse the sign-in: %v", err)
	}
}
