package appauth

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

func testRing(t *testing.T) (*KeyRing, *store.MemStore, *time.Time) {
	t.Helper()
	st := store.NewMemStore()
	now := time.Now().UTC().Truncate(time.Second)
	ring := NewKeyRing(st)
	ring.now = func() time.Time { return now }
	if err := ring.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	return ring, st, &now
}

func claimsAt(now time.Time) Claims {
	return Claims{Issuer: "https://api.example.test", Audience: Audience("prj_1"), Host: "lantern.example.test",
		Subject: "usr_1", Email: "ada@example.test", Name: "Ada", Roles: []string{"user"},
		IssuedAt: now.Unix(), Expiry: now.Add(TokenLifetime).Unix(), ID: "tok_1", SessionID: "ses_1", Version: TokenVersion}
}

func TestMintAndVerify(t *testing.T) {
	ctx := context.Background()
	ring, _, now := testRing(t)
	signer, err := ring.Signer(ctx)
	if err != nil {
		t.Fatal(err)
	}
	token, err := signer.Mint(claimsAt(*now))
	if err != nil {
		t.Fatal(err)
	}
	set, err := ring.JWKS(ctx)
	if err != nil || len(set.Keys) != 1 || set.Keys[0].KeyID != signer.KeyID() || !set.Keys[0].IsPublic() {
		t.Fatalf("jwks: %+v, %v", set, err)
	}
	want := Expect{Issuer: "https://api.example.test", Audience: Audience("prj_1"), Host: "lantern.example.test"}
	got, err := Verify(token, set, want, *now)
	if err != nil || got.Subject != "usr_1" || got.Roles[0] != "user" || got.Version != 1 {
		t.Fatalf("verify: %+v, %v", got, err)
	}
	for name, exp := range map[string]Expect{
		"audience": {Issuer: want.Issuer, Audience: Audience("prj_2"), Host: want.Host},
		"host":     {Issuer: want.Issuer, Audience: want.Audience, Host: "kite.example.test"},
		"issuer":   {Issuer: "https://api.other.test", Audience: want.Audience, Host: want.Host},
	} {
		if _, err := Verify(token, set, exp, *now); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("wrong %s: %v", name, err)
		}
	}
	if _, err := Verify(token, set, want, now.Add(TokenLifetime+ClockSkew+time.Second)); !errors.Is(err, ErrExpiredToken) {
		t.Errorf("expired: %v", err)
	}
	if _, err := Verify(token, set, want, now.Add(TokenLifetime+ClockSkew-time.Second)); err != nil {
		t.Errorf("within skew: %v", err)
	}
	// Flip a bit in every signature byte in turn. Overwriting characters instead
	// can leave the signature as it was.
	dot := strings.LastIndex(token, ".") + 1
	sig, err := base64.RawURLEncoding.DecodeString(token[dot:])
	if err != nil || len(sig) != 64 {
		t.Fatalf("signature: %d bytes, %v", len(sig), err)
	}
	for i := range sig {
		bad := bytes.Clone(sig)
		bad[i] ^= 1
		if _, err := Verify(token[:dot]+base64.RawURLEncoding.EncodeToString(bad), set, want, *now); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("signature with byte %d changed: %v", i, err)
		}
	}
	other, _, _ := testRing(t)
	otherSet, _ := other.JWKS(ctx)
	if _, err := Verify(token, otherSet, want, *now); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("another installation's keys: %v", err)
	}
}

func TestKeyRotation(t *testing.T) {
	ctx := context.Background()
	ring, st, now := testRing(t)
	first, _ := ring.Signer(ctx)
	if err := ring.Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	if keys, _ := st.ListAppAuthKeys(ctx); len(keys) != 1 {
		t.Fatalf("Ensure created a second key: %d", len(keys))
	}

	next, err := ring.Rotate(ctx, false)
	if err != nil || !next.ActiveFrom.Equal(now.Add(KeyPublishLead)) {
		t.Fatalf("rotate: %+v, %v", next, err)
	}
	set, _ := ring.JWKS(ctx)
	if len(set.Keys) != 2 {
		t.Fatalf("the new key is not published ahead of use: %d keys", len(set.Keys))
	}
	if s, _ := ring.Signer(ctx); s.KeyID() != first.KeyID() {
		t.Fatal("the new key signed before its publish lead passed")
	}
	*now = now.Add(KeyPublishLead)
	if s, _ := ring.Signer(ctx); s.KeyID() != next.ID {
		t.Fatal("the new key did not take over")
	}
	if err := ring.Prune(ctx); err != nil {
		t.Fatal(err)
	}
	if set, _ := ring.JWKS(ctx); len(set.Keys) != 2 {
		t.Fatal("the old key was removed before its tokens could expire")
	}
	*now = now.Add(KeyRetention + time.Second)
	if err := ring.Prune(ctx); err != nil {
		t.Fatal(err)
	}
	if set, _ := ring.JWKS(ctx); len(set.Keys) != 1 || set.Keys[0].KeyID != next.ID {
		t.Fatalf("after retention: %+v", set.Keys)
	}

	// Emergency rotation replaces every key at once.
	emergency, err := ring.Rotate(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if set, _ := ring.JWKS(ctx); len(set.Keys) != 1 || set.Keys[0].KeyID != emergency.ID {
		t.Fatalf("emergency rotation kept old keys: %+v", set.Keys)
	}
	if s, _ := ring.Signer(ctx); s.KeyID() != emergency.ID {
		t.Fatal("emergency key is not signing")
	}
	events, _ := st.ListAuditEvents(ctx, 0, 10)
	if len(events) != 2 || events[0].Action != models.AuditAppKeyRotate || events[1].Detail["emergency"] != "true" {
		t.Fatalf("rotation audit: %+v", events)
	}
}
