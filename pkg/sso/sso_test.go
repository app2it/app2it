package sso

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"os"
	"testing"

	"golang.org/x/oauth2"

	"github.com/appit-platform/appit/internal/testutil"
)

func TestMain(m *testing.M) {
	code := m.Run()
	testutil.StopKeycloak()
	os.Exit(code)
}

func random(t *testing.T) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// keycloak returns a provider for a fresh realm with users ada (verified
// email) and bob (unverified).
func keycloak(t *testing.T) *Provider {
	t.Helper()
	base, skip, err := testutil.KeycloakURL()
	if skip {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	const redirect = "https://api.example.test/auth/callback"
	issuer, err := testutil.KeycloakRealm(ctx, base, "appit-"+random(t), "appit", "client-secret", redirect, []testutil.KeycloakUser{
		{Username: "ada", Email: "ada@example.com", Password: "pw-ada", EmailVerified: true},
		{Username: "bob", Email: "bob@example.com", Password: "pw-bob"},
	})
	if err != nil {
		t.Fatal(err)
	}
	p, err := New(ctx, Config{IssuerURL: issuer, ClientID: "appit", ClientSecret: "client-secret", RedirectURL: redirect})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// signIn runs the browser part and returns the callback's code.
func signIn(t *testing.T, p *Provider, user, password, state, nonce, verifier string) string {
	t.Helper()
	callback, err := testutil.KeycloakSignIn(context.Background(), p.AuthURL(state, nonce, verifier), user, password)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(callback)
	if err != nil || u.Query().Get("state") != state || u.Query().Get("code") == "" {
		t.Fatalf("callback %q", callback)
	}
	return u.Query().Get("code")
}

func TestSignInWithKeycloak(t *testing.T) {
	p := keycloak(t)
	ctx := context.Background()

	verifier, nonce := oauth2.GenerateVerifier(), random(t)
	code := signIn(t, p, "ada", "pw-ada", random(t), nonce, verifier)
	id, err := p.Exchange(ctx, code, verifier, nonce)
	if err != nil {
		t.Fatal(err)
	}
	if id.Subject == "" || id.Email != "ada@example.com" || !id.EmailVerified {
		t.Fatalf("identity = %+v", id)
	}
	// A code is redeemable once.
	if _, err := p.Exchange(ctx, code, verifier, nonce); err == nil {
		t.Error("code redeemed twice")
	}

	// Unverified email addresses are reported as such.
	verifier, nonce = oauth2.GenerateVerifier(), random(t)
	id, err = p.Exchange(ctx, signIn(t, p, "bob", "pw-bob", random(t), nonce, verifier), verifier, nonce)
	if err != nil || id.EmailVerified {
		t.Fatalf("bob = %+v, %v", id, err)
	}
}

func TestExchangeRejectsWrongNonceOrVerifier(t *testing.T) {
	p := keycloak(t)
	ctx := context.Background()

	verifier, nonce := oauth2.GenerateVerifier(), random(t)
	code := signIn(t, p, "ada", "pw-ada", random(t), nonce, verifier)
	if _, err := p.Exchange(ctx, code, verifier, "another-nonce"); err == nil {
		t.Error("accepted an ID token for another sign-in's nonce")
	}

	verifier, nonce = oauth2.GenerateVerifier(), random(t)
	code = signIn(t, p, "ada", "pw-ada", random(t), nonce, verifier)
	if _, err := p.Exchange(ctx, code, oauth2.GenerateVerifier(), nonce); err == nil {
		t.Error("accepted a code with the wrong PKCE verifier")
	}
}

// Lazy retries discovery after the provider was unreachable.
func TestLazyRetriesDiscovery(t *testing.T) {
	l := NewLazy(Config{IssuerURL: "http://127.0.0.1:1/realms/none", ClientID: "c", ClientSecret: "s", RedirectURL: "https://x/cb"})
	ctx := context.Background()
	if _, err := l.AuthURL(ctx, "s", "n", "v"); err == nil {
		t.Fatal("unreachable provider: no error")
	}
	l.lastTry = l.lastTry.Add(-retryAfter) // pretend time passed
	base, skip, err := testutil.KeycloakURL()
	if skip || err != nil {
		t.Skip("no Keycloak for the recovery half")
	}
	issuer, err := testutil.KeycloakRealm(ctx, base, "appit-"+random(t), "c", "s", "https://x/cb", nil)
	if err != nil {
		t.Fatal(err)
	}
	l.cfg.IssuerURL = issuer
	if u, err := l.AuthURL(ctx, "s", "n", "v"); err != nil || u == "" {
		t.Fatalf("after recovery: %q, %v", u, err)
	}
}
