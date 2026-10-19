package storetest

import (
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

func testSSOSubject(t *testing.T, s store.Store) {
	mustCreateUser(t, s, "usr_1", "ada@example.com")
	mustCreateUser(t, s, "usr_2", "bob@example.com")
	if err := s.SetUserSSOSubject(ctx, "usr_1", "sub-ada"); err != nil {
		t.Fatalf("link: %v", err)
	}
	u, err := s.GetUserBySSOSubject(ctx, "sub-ada")
	if err != nil || u.ID != "usr_1" || u.SSOSubject != "sub-ada" {
		t.Fatalf("by subject: %+v, %v", u, err)
	}
	if u, _ := s.GetUserByID(ctx, "usr_1"); u.SSOSubject != "sub-ada" {
		t.Fatalf("GetUserByID lacks subject: %+v", u)
	}
	wantErr(t, s.SetUserSSOSubject(ctx, "usr_2", "sub-ada"), store.ErrAlreadyExists, "subject of another user")
	wantErr(t, s.SetUserSSOSubject(ctx, "ghost", "sub-x"), store.ErrNotFound, "unknown user")
	_, err = s.GetUserBySSOSubject(ctx, "sub-none")
	wantErr(t, err, store.ErrNotFound, "unknown subject")
}

func testLoginRequests(t *testing.T, s store.Store) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	req := &models.LoginRequest{StateHash: "state1", Nonce: "n", CodeVerifier: "v", ReturnTo: "/auth/device", CreatedAt: now, ExpiresAt: now.Add(10 * time.Minute)}
	if err := s.CreateLoginRequest(ctx, req); err != nil {
		t.Fatal(err)
	}
	got, err := s.TakeLoginRequest(ctx, "state1")
	if err != nil || got.Nonce != "n" || got.CodeVerifier != "v" || got.ReturnTo != "/auth/device" {
		t.Fatalf("take: %+v, %v", got, err)
	}
	_, err = s.TakeLoginRequest(ctx, "state1")
	wantErr(t, err, store.ErrNotFound, "second take (single use)")

	old := &models.LoginRequest{StateHash: "state2", CreatedAt: now.Add(-time.Hour), ExpiresAt: now.Add(-time.Minute)}
	if err := s.CreateLoginRequest(ctx, old); err != nil {
		t.Fatal(err)
	}
	_, err = s.TakeLoginRequest(ctx, "state2")
	wantErr(t, err, store.ErrNotFound, "expired request")
}

func testSessions(t *testing.T, s store.Store) {
	mustCreateUser(t, s, "usr_1", "ada@example.com")
	now := time.Now().UTC().Truncate(time.Microsecond)
	sess := &models.Session{ID: "ses_1", UserID: "usr_1", TokenHash: "h1", CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
	if err := s.CreateSession(ctx, sess); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetSessionByHash(ctx, "h1")
	if err != nil || got.UserID != "usr_1" || !got.ExpiresAt.Equal(sess.ExpiresAt) {
		t.Fatalf("get: %+v, %v", got, err)
	}
	wantErr(t, s.CreateSession(ctx, &models.Session{ID: "ses_2", UserID: "ghost", TokenHash: "h2", ExpiresAt: now.Add(time.Hour)}), store.ErrNotFound, "unknown user")
	if err := s.CreateSession(ctx, &models.Session{ID: "ses_3", UserID: "usr_1", TokenHash: "h3", CreatedAt: now.Add(-2 * time.Hour), ExpiresAt: now.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	_, err = s.GetSessionByHash(ctx, "h3")
	wantErr(t, err, store.ErrNotFound, "expired session")
	if err := s.DeleteSession(ctx, "ses_1"); err != nil {
		t.Fatal(err)
	}
	_, err = s.GetSessionByHash(ctx, "h1")
	wantErr(t, err, store.ErrNotFound, "deleted session")
}

func testDeviceAuthorizations(t *testing.T, s store.Store) {
	mustCreateUser(t, s, "usr_1", "ada@example.com")
	now := time.Now().UTC().Truncate(time.Microsecond)
	d := &models.DeviceAuthorization{ID: "dev_1", DeviceCodeHash: "dc1", UserCode: "BCDF-GHJK", ClientName: "appit CLI",
		Status: models.DevicePending, CreatedAt: now, ExpiresAt: now.Add(10 * time.Minute)}
	if err := s.CreateDeviceAuthorization(ctx, d); err != nil {
		t.Fatal(err)
	}
	wantErr(t, s.CreateDeviceAuthorization(ctx, &models.DeviceAuthorization{ID: "dev_2", DeviceCodeHash: "dc2", UserCode: "BCDF-GHJK",
		Status: models.DevicePending, CreatedAt: now, ExpiresAt: now.Add(time.Minute)}), store.ErrAlreadyExists, "duplicate user code")

	got, err := s.GetDeviceAuthorizationByUserCode(ctx, "BCDF-GHJK")
	if err != nil || got.ID != "dev_1" || got.Status != models.DevicePending {
		t.Fatalf("by user code: %+v, %v", got, err)
	}
	// Polling before approval: still pending, nothing issued.
	got, err = s.ClaimDeviceToken(ctx, "dc1")
	if err != nil || got.Status != models.DevicePending || got.TokenIssued {
		t.Fatalf("claim while pending: %+v, %v", got, err)
	}
	if err := s.ResolveDeviceAuthorization(ctx, "dev_1", "usr_1", true); err != nil {
		t.Fatalf("approve: %v", err)
	}
	wantErr(t, s.ResolveDeviceAuthorization(ctx, "dev_1", "usr_1", false), store.ErrNotFound, "resolve twice")

	// The first claim after approval wins; later ones see it issued.
	got, err = s.ClaimDeviceToken(ctx, "dc1")
	if err != nil || got.Status != models.DeviceApproved || !got.TokenIssued || got.UserID != "usr_1" {
		t.Fatalf("first claim: %+v, %v", got, err)
	}
	_, err = s.ClaimDeviceToken(ctx, "dc1")
	wantErr(t, err, store.ErrNotFound, "second claim")

	// Expired authorizations can be neither found, resolved nor claimed.
	if err := s.CreateDeviceAuthorization(ctx, &models.DeviceAuthorization{ID: "dev_3", DeviceCodeHash: "dc3", UserCode: "LMNP-QRST",
		Status: models.DevicePending, CreatedAt: now.Add(-time.Hour), ExpiresAt: now.Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	_, err = s.GetDeviceAuthorizationByUserCode(ctx, "LMNP-QRST")
	wantErr(t, err, store.ErrNotFound, "expired by user code")
	wantErr(t, s.ResolveDeviceAuthorization(ctx, "dev_3", "usr_1", true), store.ErrNotFound, "resolve expired")
	_, err = s.ClaimDeviceToken(ctx, "dc3")
	wantErr(t, err, store.ErrNotFound, "claim expired")

	// A denial is reported to the poller.
	if err := s.CreateDeviceAuthorization(ctx, &models.DeviceAuthorization{ID: "dev_4", DeviceCodeHash: "dc4", UserCode: "VWXZ-BCDF",
		Status: models.DevicePending, CreatedAt: now, ExpiresAt: now.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if err := s.ResolveDeviceAuthorization(ctx, "dev_4", "usr_1", false); err != nil {
		t.Fatal(err)
	}
	if got, err := s.ClaimDeviceToken(ctx, "dc4"); err != nil || got.Status != models.DeviceDenied || got.TokenIssued {
		t.Fatalf("claim denied: %+v, %v", got, err)
	}
}
