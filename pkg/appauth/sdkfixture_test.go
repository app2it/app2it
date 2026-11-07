package appauth

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

// sdkFixturePath holds tokens and keys for the Node SDK tests
// (sdk/node/test). Regenerate with:
//
//	APP2IT_UPDATE_SDK_FIXTURE=1 go test ./pkg/appauth -run TestSDKFixture
const sdkFixturePath = "../../sdk/node/test/fixtures.json"

type sdkFixture struct {
	Issuer      string            `json:"issuer"`
	ProjectID   string            `json:"project_id"`
	Host        string            `json:"host"`
	Now         int64             `json:"now"`          // unix seconds the tokens are checked at
	JWKS        json.RawMessage   `json:"jwks"`         // k1
	JWKSRotated json.RawMessage   `json:"jwks_rotated"` // k1 and k2
	Tokens      map[string]string `json:"tokens"`
}

// sdkValid are fixture tokens Verify accepts at fixture time, with the key
// set each needs; sdkExpired and sdkInvalid are refused with ErrExpiredToken
// and ErrInvalidToken.
var (
	sdkValid   = []string{"valid", "skewed", "rotated", "edge_valid"}
	sdkExpired = []string{"expired", "edge_expired"}
	sdkInvalid = []string{"wrong_audience", "wrong_host", "wrong_issuer", "wrong_version", "wrong_type", "alg_mismatch", "tampered", "unknown_key", "no_subject"}
)

func TestSDKFixture(t *testing.T) {
	if os.Getenv("APP2IT_UPDATE_SDK_FIXTURE") == "1" {
		writeSDKFixture(t)
	}
	raw, err := os.ReadFile(sdkFixturePath)
	if err != nil {
		t.Fatalf("%v (regenerate: APP2IT_UPDATE_SDK_FIXTURE=1 go test ./pkg/appauth -run TestSDKFixture)", err)
	}
	var fx sdkFixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	var one, both jose.JSONWebKeySet
	if json.Unmarshal(fx.JWKS, &one) != nil || json.Unmarshal(fx.JWKSRotated, &both) != nil {
		t.Fatal("fixture key sets don't parse")
	}
	want := Expect{Issuer: fx.Issuer, Audience: Audience(fx.ProjectID), Host: fx.Host}
	at := time.Unix(fx.Now, 0)
	for _, name := range sdkValid {
		set := one
		if name == "rotated" {
			set = both
		}
		if _, err := Verify(fx.Tokens[name], set, want, at); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	refused := map[error][]string{ErrExpiredToken: sdkExpired, ErrInvalidToken: sdkInvalid}
	for wantErr, names := range refused {
		for _, name := range names {
			if fx.Tokens[name] == "" {
				t.Errorf("%s: missing from the fixture", name)
				continue
			}
			if _, err := Verify(fx.Tokens[name], both, want, at); !errors.Is(err, wantErr) {
				t.Errorf("%s: got %v, want %v", name, err, wantErr)
			}
		}
	}
}

func writeSDKFixture(t *testing.T) {
	t.Helper()
	key := func() *ecdsa.PrivateKey {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	k1, k2, k3 := key(), key(), key()
	const now = 1_800_000_000
	base := Claims{Issuer: "https://api.example.test", Audience: Audience("prj_fixture"), Host: "shop.example.test",
		Subject: "usr_ada", Email: "ada@example.test", Name: "Ada Lovelace", Roles: []string{"admin", "user"},
		IssuedAt: now, Expiry: now + 900, ID: "tok_1", SessionID: "ses_1", Version: TokenVersion}
	// mint uses the real signer; custom signs with any algorithm and type,
	// for tokens the signer would never make.
	mint := func(k *ecdsa.PrivateKey, kid string, c Claims) string {
		s, err := (&Signer{key: k, kid: kid}).Mint(c)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	custom := func(alg jose.SignatureAlgorithm, key any, typ string, c Claims) string {
		sig, err := jose.NewSigner(jose.SigningKey{Algorithm: alg, Key: jose.JSONWebKey{Key: key, KeyID: "k1"}}, (&jose.SignerOptions{}).WithType(jose.ContentType(typ)))
		if err != nil {
			t.Fatal(err)
		}
		s, err := jwt.Signed(sig).Claims(c).Serialize()
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	with := func(change func(*Claims)) Claims {
		c := base
		c.Roles = append([]string(nil), base.Roles...)
		change(&c)
		return c
	}
	valid := mint(k1, "k1", base)
	owner := mint(k1, "k1", with(func(c *Claims) { c.Roles = []string{"owner"} }))
	parts, other := strings.Split(valid, "."), strings.Split(owner, ".")
	tokens := map[string]string{
		"valid":          valid,
		"rotated":        mint(k2, "k2", base),
		"skewed":         mint(k1, "k1", with(func(c *Claims) { c.IssuedAt, c.Expiry = now-930, now-30 })),
		"edge_valid":     mint(k1, "k1", with(func(c *Claims) { c.IssuedAt, c.Expiry = now-960, now-60 })), // the last second of skew
		"edge_expired":   mint(k1, "k1", with(func(c *Claims) { c.IssuedAt, c.Expiry = now-961, now-61 })),
		"expired":        mint(k1, "k1", with(func(c *Claims) { c.IssuedAt, c.Expiry = now-1020, now-120 })),
		"wrong_audience": mint(k1, "k1", with(func(c *Claims) { c.Audience = Audience("prj_other") })),
		"wrong_host":     mint(k1, "k1", with(func(c *Claims) { c.Host = "kite.example.test" })),
		"wrong_issuer":   mint(k1, "k1", with(func(c *Claims) { c.Issuer = "https://api.elsewhere.test" })),
		"wrong_version":  mint(k1, "k1", with(func(c *Claims) { c.Version = 2 })),
		"wrong_type":     custom(jose.ES256, k1, "JWT", base),
		"alg_mismatch":   custom(jose.HS256, []byte("0123456789abcdef0123456789abcdef"), TokenType, base), // HS256 under kid k1
		"tampered":       parts[0] + "." + other[1] + "." + parts[2],                                      // owner's claims, valid's signature
		"unknown_key":    mint(k3, "k3", base),
		"no_subject":     mint(k1, "k1", with(func(c *Claims) { c.Subject = "" })),
	}
	set := func(keys ...*ecdsa.PrivateKey) json.RawMessage {
		var s jose.JSONWebKeySet
		for i, k := range keys {
			s.Keys = append(s.Keys, jose.JSONWebKey{Key: &k.PublicKey, KeyID: "k" + string(rune('1'+i)), Algorithm: "ES256", Use: "sig"})
		}
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	fx := sdkFixture{Issuer: base.Issuer, ProjectID: "prj_fixture", Host: base.Host, Now: now,
		JWKS: set(k1), JWKSRotated: set(k1, k2), Tokens: tokens}
	out, err := json.MarshalIndent(fx, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sdkFixturePath, append(out, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}
