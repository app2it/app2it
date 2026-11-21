package sso

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
)

// fakeIdP is a minimal OIDC provider: discovery, keys, a token endpoint
// that returns a signed ID token with the given claims, and UserInfo.
type fakeIdP struct {
	*httptest.Server
	key           *rsa.PrivateKey
	idClaims      map[string]any
	userInfo      map[string]any
	userInfoCalls atomic.Int32
}

func newFakeIdP(t *testing.T, idClaims, userInfo map[string]any) *fakeIdP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeIdP{key: key, idClaims: idClaims, userInfo: userInfo}
	mux := http.NewServeMux()
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": f.URL, "authorization_endpoint": f.URL + "/authorize", "token_endpoint": f.URL + "/token",
			"jwks_uri": f.URL + "/keys", "userinfo_endpoint": f.URL + "/userinfo",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "k1", Algorithm: "RS256", Use: "sig"}}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("code") != "the-code" {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "the-access-token", "token_type": "Bearer", "expires_in": 3600, "id_token": f.sign(t),
		})
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		f.userInfoCalls.Add(1)
		if r.Header.Get("Authorization") != "Bearer the-access-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(f.userInfo)
	})
	return f
}

func (f *fakeIdP) sign(t *testing.T) string {
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: f.key}, (&jose.SignerOptions{}).WithHeader("kid", "k1"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	claims := map[string]any{"iss": f.URL, "aud": "app2it", "sub": "user-1", "nonce": "the-nonce", "iat": now.Unix(), "exp": now.Add(time.Hour).Unix()}
	for k, v := range f.idClaims {
		claims[k] = v
	}
	payload, _ := json.Marshal(claims)
	jws, err := signer.Sign(payload)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := jws.CompactSerialize()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func (f *fakeIdP) exchange(t *testing.T) (*Identity, error) {
	t.Helper()
	p, err := New(context.Background(), Config{IssuerURL: f.URL, ClientID: "app2it", ClientSecret: "secret", RedirectURL: "https://api.example.test/auth/callback"})
	if err != nil {
		t.Fatal(err)
	}
	return p.Exchange(context.Background(), "the-code", "verifier", "the-nonce")
}

func TestExchangeReadsEmailFromUserInfoWhenTheIDTokenOmitsIt(t *testing.T) {
	// Okta's org authorization server leaves the email claims out of the ID
	// token when it also issues an access token.
	f := newFakeIdP(t, map[string]any{"name": "Ada"}, map[string]any{"sub": "user-1", "email": "ada@example.com", "email_verified": true})
	id, err := f.exchange(t)
	if err != nil {
		t.Fatal(err)
	}
	if id.Subject != "user-1" || id.Email != "ada@example.com" || !id.EmailVerified || id.Name != "Ada" ||
		id.VerifiedFrom != "id_token=absent userinfo=true" {
		t.Fatalf("identity = %+v", id)
	}
}

func TestExchangeAcceptsAStringEmailVerifiedFromUserInfo(t *testing.T) {
	f := newFakeIdP(t, nil, map[string]any{"sub": "user-1", "email": "ada@example.com", "email_verified": "true"})
	id, err := f.exchange(t)
	if err != nil || !id.EmailVerified {
		t.Fatalf("identity = %+v, err = %v", id, err)
	}
}

func TestExchangeRejectsUserInfoForAnotherSubject(t *testing.T) {
	f := newFakeIdP(t, nil, map[string]any{"sub": "someone-else", "email": "ada@example.com", "email_verified": true})
	if _, err := f.exchange(t); err == nil || !strings.Contains(err.Error(), "different subject") {
		t.Fatalf("err = %v, want a subject mismatch", err)
	}
}

func TestExchangeKeepsAnUnverifiedEmailUnverified(t *testing.T) {
	f := newFakeIdP(t, map[string]any{"email": "bob@example.com", "email_verified": false}, map[string]any{"sub": "user-1", "email_verified": true})
	id, err := f.exchange(t)
	if err != nil {
		t.Fatal(err)
	}
	if id.EmailVerified || f.userInfoCalls.Load() != 0 || id.VerifiedFrom != "id_token=false" {
		t.Fatalf("identity = %+v, userinfo calls = %d: an explicit false in the ID token must win", id, f.userInfoCalls.Load())
	}
}

func TestExchangeSkipsUserInfoWhenTheIDTokenHasTheEmailClaims(t *testing.T) {
	f := newFakeIdP(t, map[string]any{"email": "ada@example.com", "email_verified": true}, nil)
	id, err := f.exchange(t)
	if err != nil || !id.EmailVerified || f.userInfoCalls.Load() != 0 {
		t.Fatalf("identity = %+v, err = %v, userinfo calls = %d", id, err, f.userInfoCalls.Load())
	}
}

func TestExchangeRecordsAClaimMissingFromBothPlaces(t *testing.T) {
	f := newFakeIdP(t, map[string]any{"email": "ada@example.com"}, map[string]any{"sub": "user-1", "email": "ada@example.com"})
	id, err := f.exchange(t)
	if err != nil || id.EmailVerified || id.VerifiedFrom != "id_token=absent userinfo=absent" {
		t.Fatalf("identity = %+v, err = %v", id, err)
	}
}
