package storetest

import (
	"reflect"
	"testing"

	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

func testSCIMProfiles(t *testing.T, s store.Store) {
	mustCreateUser(t, s, "usr_admin", "admin@example.com")
	mustCreateUser(t, s, "usr_1", "ada@example.com")
	mustCreateUser(t, s, "usr_2", "bob@example.com")
	p := &models.SCIMProfile{UserID: "usr_1", UserName: "Ada.L", ExternalID: "00u1", GivenName: "Ada", FamilyName: "Lovelace"}
	if err := s.SetSCIMProfile(ctx, p); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetSCIMProfile(ctx, "usr_1"); err != nil || *got != *p {
		t.Fatalf("get: %+v, %v", got, err)
	}
	if got, err := s.GetSCIMProfileByUserName(ctx, "ada.l"); err != nil || got.UserID != "usr_1" {
		t.Fatalf("by userName, case-insensitively: %+v, %v", got, err)
	}
	wantErr(t, s.SetSCIMProfile(ctx, &models.SCIMProfile{UserID: "usr_2", UserName: "ADA.L"}), store.ErrAlreadyExists, "userName of another user")
	if got, err := s.ListSCIMProfilesByExternalID(ctx, "00u1"); err != nil || len(got) != 1 || got[0].UserID != "usr_1" {
		t.Fatalf("by externalId: %+v, %v", got, err)
	}
	for _, id := range []string{"00U1", ""} {
		if got, err := s.ListSCIMProfilesByExternalID(ctx, id); err != nil || len(got) != 0 {
			t.Fatalf("by externalId %q (exact, never empty): %+v, %v", id, got, err)
		}
	}
	wantErr(t, s.SetSCIMProfile(ctx, &models.SCIMProfile{UserID: "ghost", UserName: "g"}), store.ErrNotFound, "unknown user")
	p.GivenName = "Augusta"
	if err := s.SetSCIMProfile(ctx, p); err != nil {
		t.Fatalf("replace: %v", err)
	}
	if got, _ := s.GetSCIMProfile(ctx, "usr_1"); got.GivenName != "Augusta" {
		t.Fatalf("replaced profile = %+v", got)
	}
	_, err := s.GetSCIMProfile(ctx, "usr_2")
	wantErr(t, err, store.ErrNotFound, "no profile")

	ev := event(models.AuditUserUpdate, "user", "usr_1")
	if err := s.UpdateUserIdentity(ctx, "usr_1", "ada@lovelace.example", "Ada Lovelace", ev); err != nil {
		t.Fatalf("update identity: %v", err)
	}
	if u, _ := s.GetUserByEmail(ctx, "ada@lovelace.example"); u == nil || u.ID != "usr_1" || u.Name != "Ada Lovelace" {
		t.Fatalf("after update: %+v", u)
	}
	if _, err := s.GetUserByEmail(ctx, "ada@example.com"); err != store.ErrNotFound {
		t.Errorf("old email still resolves: %v", err)
	}
	wantErr(t, s.UpdateUserIdentity(ctx, "usr_1", "bob@example.com", "x", event(models.AuditUserUpdate, "user", "usr_1")), store.ErrAlreadyExists, "email of another user")
	if err := s.SoftDeleteUser(ctx, "usr_2", "left", event(models.AuditUserDelete, "user", "usr_2")); err != nil {
		t.Fatal(err)
	}
	wantErr(t, s.UpdateUserIdentity(ctx, "usr_2", "new@example.com", "x", event(models.AuditUserUpdate, "user", "usr_2")), store.ErrNotFound, "deleted user")
	// Provisioning deletes too, as the actor "scim".
	mustCreateUser(t, s, "usr_3", "cy@example.com")
	if err := s.SetSCIMProfile(ctx, &models.SCIMProfile{UserID: "usr_3", UserName: "cy", ExternalID: "00u3"}); err != nil {
		t.Fatal(err)
	}
	byIdP := event(models.AuditUserDelete, "user", "usr_3")
	byIdP.ActorID, byIdP.ActorEmail = "scim", "scim"
	if err := s.SoftDeleteUser(ctx, "usr_3", "deprovisioned by SCIM", byIdP); err != nil {
		t.Fatalf("delete by scim: %v", err)
	}
	if u, _ := s.GetUserByID(ctx, "usr_3"); u.DeletedBy != "scim" {
		t.Errorf("DeletedBy = %q", u.DeletedBy)
	}
	wantErr(t, s.SetSCIMProfile(ctx, &models.SCIMProfile{UserID: "usr_2", UserName: "bob"}), store.ErrNotFound, "profile for deleted user")
	if err := s.LinkUserSSOSubject(ctx, "usr_1", "00u1", event(models.AuditUserSSOLink, "user", "usr_1")); err != nil {
		t.Fatalf("link: %v", err)
	}
	if u, err := s.GetUserBySSOSubject(ctx, "00u1"); err != nil || u.ID != "usr_1" {
		t.Fatalf("linked user = %+v, %v", u, err)
	}
	wantErr(t, s.LinkUserSSOSubject(ctx, "usr_admin", "00u1", event(models.AuditUserSSOLink, "user", "usr_admin")), store.ErrAlreadyExists, "subject of another user")
	wantErr(t, s.LinkUserSSOSubject(ctx, "usr_2", "00u2", event(models.AuditUserSSOLink, "user", "usr_2")), store.ErrNotFound, "link a deleted user")
	if got, err := s.ListSCIMProfilesByExternalID(ctx, "00u3"); err != nil || len(got) != 0 {
		t.Fatalf("by externalId skips deleted users: %+v, %v", got, err)
	}
	wantAudit(t, s, models.AuditUserUpdate, models.AuditUserDelete, models.AuditUserDelete, models.AuditUserSSOLink)
}

func testSCIMGroups(t *testing.T, s store.Store) {
	mustCreateUser(t, s, "usr_admin", "admin@example.com")
	mustCreateUser(t, s, "usr_1", "ada@example.com")
	mustCreateUser(t, s, "usr_2", "bob@example.com")
	g := &models.SCIMGroup{ID: "grp_1", DisplayName: "Platform", ExternalID: "00g1", CreatedAt: base, UpdatedAt: base, MemberIDs: []string{"usr_2", "usr_1"}}
	if err := s.CreateSCIMGroup(ctx, g); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetSCIMGroup(ctx, "grp_1")
	if err != nil || got.DisplayName != "Platform" || !reflect.DeepEqual(got.MemberIDs, []string{"usr_1", "usr_2"}) {
		t.Fatalf("get: %+v, %v", got, err)
	}
	wantErr(t, s.CreateSCIMGroup(ctx, &models.SCIMGroup{ID: "grp_2", DisplayName: "Platform"}), store.ErrAlreadyExists, "duplicate name")
	wantErr(t, s.CreateSCIMGroup(ctx, &models.SCIMGroup{ID: "grp_3", DisplayName: "Ghosts", MemberIDs: []string{"ghost"}}), store.ErrNotFound, "unknown member")
	if _, err := s.GetSCIMGroup(ctx, "grp_3"); err != store.ErrNotFound {
		t.Errorf("failed create left a group: %v", err)
	}

	got.DisplayName, got.MemberIDs = "Platform Team", []string{"usr_1"}
	if err := s.UpdateSCIMGroup(ctx, got); err != nil {
		t.Fatalf("update: %v", err)
	}
	if err := s.CreateSCIMGroup(ctx, &models.SCIMGroup{ID: "grp_4", DisplayName: "Empty", CreatedAt: base.Add(1)}); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListSCIMGroups(ctx)
	if err != nil || len(list) != 2 || list[0].DisplayName != "Platform Team" || !reflect.DeepEqual(list[0].MemberIDs, []string{"usr_1"}) || len(list[1].MemberIDs) != 0 {
		t.Fatalf("list: %+v, %v", list, err)
	}
	if err := s.SoftDeleteUser(ctx, "usr_2", "left", event(models.AuditUserDelete, "user", "usr_2")); err != nil {
		t.Fatal(err)
	}
	got.MemberIDs = []string{"usr_1", "usr_2"}
	wantErr(t, s.UpdateSCIMGroup(ctx, got), store.ErrNotFound, "deleted member")
	wantErr(t, s.UpdateSCIMGroup(ctx, &models.SCIMGroup{ID: "grp_1", DisplayName: "Empty"}), store.ErrAlreadyExists, "rename to a taken name")
	wantErr(t, s.UpdateSCIMGroup(ctx, &models.SCIMGroup{ID: "nope", DisplayName: "x"}), store.ErrNotFound, "unknown group")
	if after, _ := s.GetSCIMGroup(ctx, "grp_1"); after.DisplayName != "Platform Team" || !reflect.DeepEqual(after.MemberIDs, []string{"usr_1"}) {
		t.Fatalf("failed updates changed the group: %+v", after)
	}
	if err := s.DeleteSCIMGroup(ctx, "grp_1"); err != nil {
		t.Fatal(err)
	}
	wantErr(t, s.DeleteSCIMGroup(ctx, "grp_1"), store.ErrNotFound, "delete twice")
}

func testSettings(t *testing.T, s store.Store) {
	mustCreateUser(t, s, "usr_admin", "admin@example.com")
	_, err := s.GetSetting(ctx, models.SettingSCIMTokenHash)
	wantErr(t, err, store.ErrNotFound, "unset")
	if err := s.SetSetting(ctx, models.SettingSCIMTokenHash, "h1", event(models.AuditSCIMTokenRotate, "setting", "scim")); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSetting(ctx, models.SettingSCIMTokenHash, "h2", event(models.AuditSCIMTokenRotate, "setting", "scim")); err != nil {
		t.Fatal(err)
	}
	if v, err := s.GetSetting(ctx, models.SettingSCIMTokenHash); err != nil || v != "h2" {
		t.Fatalf("get: %q, %v", v, err)
	}
	if err := s.SetSetting(ctx, models.SettingSCIMTokenHash, "", event(models.AuditSCIMTokenRevoke, "setting", "scim")); err != nil {
		t.Fatal(err)
	}
	_, err = s.GetSetting(ctx, models.SettingSCIMTokenHash)
	wantErr(t, err, store.ErrNotFound, "unset again")
	// Internal bookkeeping is not an action.
	if err := s.SetSetting(ctx, models.SettingAuditExportSeq, "3", nil); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.GetSetting(ctx, models.SettingAuditExportSeq); v != "3" {
		t.Fatalf("unaudited setting = %q", v)
	}
	wantAudit(t, s, models.AuditSCIMTokenRotate, models.AuditSCIMTokenRotate, models.AuditSCIMTokenRevoke)
}
