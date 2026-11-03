package storetest

import (
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

func testAppAuthPolicy(t *testing.T, s store.Store) {
	mustCreateUser(t, s, "usr_admin", "admin@example.com")
	mustCreateUser(t, s, "usr_1", "ada@example.com")
	mustCreateProject(t, s, "prj_1", "lantern")
	if err := s.CreateTeam(ctx, &models.Team{ID: "team_1", OrgID: models.DefaultOrgID, Slug: "readers", Name: "Readers"}, event(models.AuditTeamCreate, "team", "team_1")); err != nil {
		t.Fatal(err)
	}

	p, err := s.GetAppAuthPolicy(ctx, "prj_1")
	if err != nil || p.Protected || len(p.Grants) != 0 || p.ProjectID != "prj_1" {
		t.Fatalf("default policy: %+v, %v", p, err)
	}
	_, err = s.GetAppAuthPolicy(ctx, "ghost")
	wantErr(t, err, store.ErrNotFound, "policy of unknown project")

	if err := s.SetAppProtection(ctx, "prj_1", true, event(models.AuditAppProtect, "project", "prj_1")); err != nil {
		t.Fatal(err)
	}
	wantErr(t, s.SetAppProtection(ctx, "ghost", true, nil), store.ErrNotFound, "protect unknown project")

	grants := []*models.AppGrant{
		{ProjectID: "prj_1", SubjectType: models.AppGrantUser, SubjectID: "usr_1", Role: "admin"},
		{ProjectID: "prj_1", SubjectType: models.AppGrantTeam, SubjectID: "team_1", Role: "user"},
		{ProjectID: "prj_1", SubjectType: models.AppGrantTeam, SubjectID: "team_1", Role: "editor"},
	}
	for _, g := range grants {
		if err := s.SetAppGrant(ctx, g, true, event(models.AuditAppGrantSet, "project", "prj_1")); err != nil {
			t.Fatalf("add %+v: %v", g, err)
		}
	}
	wantErr(t, s.SetAppGrant(ctx, grants[0], true, nil), store.ErrAlreadyExists, "duplicate grant")
	wantErr(t, s.SetAppGrant(ctx, &models.AppGrant{ProjectID: "prj_1", SubjectType: models.AppGrantTeam, SubjectID: "ghost", Role: "user"}, true, nil), store.ErrNotFound, "unknown team")
	wantErr(t, s.SetAppGrant(ctx, &models.AppGrant{ProjectID: "prj_1", SubjectType: models.AppGrantUser, SubjectID: "ghost", Role: "user"}, true, nil), store.ErrNotFound, "unknown user")

	p, err = s.GetAppAuthPolicy(ctx, "prj_1")
	if err != nil || !p.Protected || len(p.Grants) != 3 {
		t.Fatalf("policy: %+v, %v", p, err)
	}
	// Ordered by subject type, subject ID, role.
	if p.Grants[0].Role != "editor" || p.Grants[1].Role != "user" || p.Grants[2].SubjectType != models.AppGrantUser || p.Grants[0].CreatedAt.IsZero() {
		t.Fatalf("grant order: %+v %+v %+v", p.Grants[0], p.Grants[1], p.Grants[2])
	}

	if err := s.SetAppGrant(ctx, grants[1], false, event(models.AuditAppGrantRemove, "project", "prj_1")); err != nil {
		t.Fatal(err)
	}
	wantErr(t, s.SetAppGrant(ctx, grants[1], false, nil), store.ErrNotFound, "remove absent grant")
	if err := s.SetAppProtection(ctx, "prj_1", false, event(models.AuditAppUnprotect, "project", "prj_1")); err != nil {
		t.Fatal(err)
	}
	p, _ = s.GetAppAuthPolicy(ctx, "prj_1")
	if p.Protected || len(p.Grants) != 2 {
		t.Fatalf("after changes: %+v", p)
	}

	// Deleting a team removes its app grants; it could never be revoked later.
	if err := s.DeleteTeam(ctx, "team_1", event(models.AuditTeamDelete, "team", "team_1")); err != nil {
		t.Fatal(err)
	}
	p, _ = s.GetAppAuthPolicy(ctx, "prj_1")
	if len(p.Grants) != 1 || p.Grants[0].SubjectType != models.AppGrantUser {
		t.Fatalf("after team delete: %+v", p.Grants)
	}
	wantAudit(t, s, models.AuditTeamCreate, models.AuditAppProtect, models.AuditAppGrantSet, models.AuditAppGrantSet,
		models.AuditAppGrantSet, models.AuditAppGrantRemove, models.AuditAppUnprotect, models.AuditTeamDelete)
}

func testAppAuthRequests(t *testing.T, s store.Store) {
	mustCreateUser(t, s, "usr_1", "ada@example.com")
	mustCreateProject(t, s, "prj_1", "lantern")
	now := time.Now().UTC().Truncate(time.Microsecond)
	sess := &models.Session{ID: "ses_1", UserID: "usr_1", TokenHash: "th1", CreatedAt: now, ExpiresAt: now.Add(24 * time.Hour), LastActivityAt: &now}
	if err := s.CreateSession(ctx, sess); err != nil {
		t.Fatal(err)
	}

	r := &models.AppAuthRequest{ID: "aar_1", ProjectID: "prj_1", Host: "lantern.example.test", Next: "/cart",
		StateHash: "state1", CreatedAt: now, ExpiresAt: now.Add(10 * time.Minute)}
	if err := s.CreateAppAuthRequest(ctx, r); err != nil {
		t.Fatal(err)
	}
	wantErr(t, s.CreateAppAuthRequest(ctx, r), store.ErrAlreadyExists, "duplicate request")
	wantErr(t, s.CreateAppAuthRequest(ctx, &models.AppAuthRequest{ID: "aar_x", ProjectID: "ghost", Host: "h", Next: "/", StateHash: "s", CreatedAt: now, ExpiresAt: now.Add(time.Minute)}), store.ErrNotFound, "unknown project")
	expired := &models.AppAuthRequest{ID: "aar_old", ProjectID: "prj_1", Host: "h", Next: "/", StateHash: "s", CreatedAt: now.Add(-time.Hour), ExpiresAt: now.Add(-time.Minute)}
	if err := s.CreateAppAuthRequest(ctx, expired); err != nil {
		t.Fatal(err)
	}
	_, err := s.GetAppAuthRequest(ctx, "aar_old")
	wantErr(t, err, store.ErrNotFound, "expired request")

	got, err := s.GetAppAuthRequest(ctx, "aar_1")
	if err != nil || got.Host != r.Host || got.Next != "/cart" || got.StateHash != "state1" || got.UserID != "" {
		t.Fatalf("get: %+v, %v", got, err)
	}
	auth := &models.AppAuthRequest{ID: "aar_1", UserID: "usr_1", SessionID: "ses_1", SessionExpiresAt: sess.ExpiresAt,
		CodeHash: "code1", CodeExpiresAt: now.Add(time.Minute)}
	if err := s.AuthorizeAppAuthRequest(ctx, auth); err != nil {
		t.Fatal(err)
	}
	wantErr(t, s.AuthorizeAppAuthRequest(ctx, auth), store.ErrNotFound, "authorize twice")
	_, err = s.GetAppAuthRequest(ctx, "aar_1")
	wantErr(t, err, store.ErrNotFound, "get after authorize")

	taken, err := s.TakeAppAuthCode(ctx, "code1")
	if err != nil || taken.ID != "aar_1" || taken.UserID != "usr_1" || taken.SessionID != "ses_1" ||
		!taken.SessionExpiresAt.Equal(sess.ExpiresAt) || taken.Next != "/cart" || taken.StateHash != "state1" {
		t.Fatalf("take: %+v, %v", taken, err)
	}
	_, err = s.TakeAppAuthCode(ctx, "code1")
	wantErr(t, err, store.ErrNotFound, "code reuse")

	// An expired code cannot be taken.
	r2 := &models.AppAuthRequest{ID: "aar_2", ProjectID: "prj_1", Host: "h", Next: "/", StateHash: "s2", CreatedAt: now, ExpiresAt: now.Add(10 * time.Minute)}
	if err := s.CreateAppAuthRequest(ctx, r2); err != nil {
		t.Fatal(err)
	}
	if err := s.AuthorizeAppAuthRequest(ctx, &models.AppAuthRequest{ID: "aar_2", UserID: "usr_1", SessionID: "ses_1", SessionExpiresAt: sess.ExpiresAt, CodeHash: "code2", CodeExpiresAt: now.Add(-time.Second)}); err != nil {
		t.Fatal(err)
	}
	_, err = s.TakeAppAuthCode(ctx, "code2")
	wantErr(t, err, store.ErrNotFound, "expired code")

	first, err := s.MarkAppSignIn(ctx, "ses_1", "lantern.example.test")
	if err != nil || !first {
		t.Fatalf("first sign-in: %v, %v", first, err)
	}
	if first, err = s.MarkAppSignIn(ctx, "ses_1", "lantern.example.test"); err != nil || first {
		t.Fatalf("second sign-in: %v, %v", first, err)
	}
	if first, err = s.MarkAppSignIn(ctx, "ses_1", "lantern--next.example.test"); err != nil || !first {
		t.Fatalf("other host: %v, %v", first, err)
	}
	_, err = s.MarkAppSignIn(ctx, "ses_ghost", "lantern.example.test")
	wantErr(t, err, store.ErrNotFound, "unknown session")
}

func testAppAuthKeys(t *testing.T, s store.Store) {
	if keys, err := s.ListAppAuthKeys(ctx); err != nil || len(keys) != 0 {
		t.Fatalf("no keys: %+v, %v", keys, err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	for i, id := range []string{"ak_1", "ak_2"} {
		k := &models.AppAuthKey{ID: id, PrivateKey: "pem-" + id, CreatedAt: now.Add(time.Duration(i) * time.Second), ActiveFrom: now.Add(time.Duration(i) * time.Hour)}
		if err := s.CreateAppAuthKey(ctx, k); err != nil {
			t.Fatal(err)
		}
	}
	wantErr(t, s.CreateAppAuthKey(ctx, &models.AppAuthKey{ID: "ak_1", PrivateKey: "x", CreatedAt: now, ActiveFrom: now}), store.ErrAlreadyExists, "duplicate key")
	keys, err := s.ListAppAuthKeys(ctx)
	if err != nil || len(keys) != 2 || keys[0].ID != "ak_1" || keys[0].PrivateKey != "pem-ak_1" || !keys[1].ActiveFrom.Equal(now.Add(time.Hour)) {
		t.Fatalf("keys: %+v, %v", keys, err)
	}
	if err := s.DeleteAppAuthKey(ctx, "ak_1"); err != nil {
		t.Fatal(err)
	}
	wantErr(t, s.DeleteAppAuthKey(ctx, "ak_1"), store.ErrNotFound, "delete twice")
	if keys, _ := s.ListAppAuthKeys(ctx); len(keys) != 1 || keys[0].ID != "ak_2" {
		t.Fatalf("after delete: %+v", keys)
	}
}

func testAppProtectedProjects(t *testing.T, s store.Store) {
	mustCreateUser(t, s, "usr_admin", "admin@example.com")
	mustCreateProject(t, s, "prj_1", "lantern")
	mustCreateProject(t, s, "prj_2", "kite")
	mustCreateProject(t, s, "prj_3", "dock")
	ids, err := s.ListAppProtectedProjects(ctx)
	if err != nil || len(ids) != 0 {
		t.Fatalf("none protected: %v, %v", ids, err)
	}
	for _, id := range []string{"prj_3", "prj_1", "prj_2"} {
		if err := s.SetAppProtection(ctx, id, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetAppProtection(ctx, "prj_2", false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SoftDeleteProject(ctx, "prj_3", "usr_admin", "test", event(models.AuditProjectDelete, "project", "prj_3")); err != nil {
		t.Fatal(err)
	}
	ids, err = s.ListAppProtectedProjects(ctx)
	if err != nil || len(ids) != 1 || ids[0] != "prj_1" {
		t.Fatalf("protected = %v, %v; want [prj_1] (deleted and unprotected projects excluded)", ids, err)
	}
}
