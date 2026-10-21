package storetest

import (
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

func testSCIMTokens(t *testing.T, s store.Store) {
	at := time.Now().UTC().Truncate(time.Microsecond)
	day := 24 * time.Hour
	expires := func(d time.Duration) *time.Time { e := at.Add(d); return &e }
	create := func(id string, exp *time.Time, overlap time.Time) {
		t.Helper()
		k := &models.SCIMToken{ID: id, Hash: "hash-" + id, Prefix: "appit_scim_" + id, CreatedAt: at, CreatedBy: "admin@example.com", ExpiresAt: exp}
		if err := s.CreateSCIMToken(ctx, k, overlap, event(models.AuditSCIMTokenRotate, "setting", "scim")); err != nil {
			t.Fatal(err)
		}
	}
	auth := func(id string, when time.Time) error {
		_, err := s.AuthenticateSCIM(ctx, "hash-"+id, when)
		return err
	}

	create("a", expires(90*day), at.Add(models.SCIMTokenOverlap))
	k, err := s.AuthenticateSCIM(ctx, "hash-a", at.Add(time.Hour))
	if err != nil || k.ID != "a" || k.LastUsedAt == nil {
		t.Fatalf("authenticate a = %+v, %v", k, err)
	}
	wantErr(t, auth("a", at.Add(91*day)), store.ErrNotFound, "after expiry")
	wantErr(t, auth("nope", at), store.ErrNotFound, "unknown hash")

	// Rotation: the earlier token keeps working through the overlap only.
	create("b", nil, at.Add(models.SCIMTokenOverlap))
	if err := auth("a", at.Add(23*time.Hour)); err != nil {
		t.Fatalf("a during the overlap: %v", err)
	}
	wantErr(t, auth("a", at.Add(25*time.Hour)), store.ErrNotFound, "a after the overlap")
	if err := auth("b", at.Add(400*day)); err != nil {
		t.Fatalf("a never-expiring token: %v", err)
	}
	// An earlier token that expires before the overlap keeps its own expiry.
	create("c", expires(10*time.Hour), at.Add(models.SCIMTokenOverlap))
	create("d", expires(30*day), at.Add(models.SCIMTokenOverlap))
	wantErr(t, auth("c", at.Add(11*time.Hour)), store.ErrNotFound, "c past its own earlier expiry")

	tokens, err := s.ListSCIMTokens(ctx)
	if err != nil || len(tokens) != 4 || tokens[0].ID != "d" {
		t.Fatalf("tokens = %v, %v; want 4, newest first", tokens, err)
	}
	for _, k := range tokens {
		if k.ID == "b" && (k.ExpiresAt == nil || !k.ExpiresAt.Equal(at.Add(models.SCIMTokenOverlap))) {
			t.Fatalf("b after rotation expires %v, want the overlap end", k.ExpiresAt)
		}
	}

	// Revoking stops every token at once.
	if err := s.RevokeSCIMTokens(ctx, event(models.AuditSCIMTokenRevoke, "setting", "scim")); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"b", "d"} {
		wantErr(t, auth(id, at.Add(time.Minute)), store.ErrNotFound, id+" after revoke")
	}
}
