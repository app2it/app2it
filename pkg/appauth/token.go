package appauth

import (
	"crypto/ecdsa"
	"errors"
	"fmt"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

// Token contract version 1 (docs/design/app2it-managed-authentication.md).
const (
	TokenType     = "app2it-id+jwt"
	TokenVersion  = 1
	TokenLifetime = 15 * time.Minute
	ClockSkew     = 60 * time.Second
)

var (
	ErrInvalidToken = errors.New("invalid app2it identity token")
	ErrExpiredToken = errors.New("expired app2it identity token")
)

// Audience is the token audience of a project.
func Audience(projectID string) string { return "app2it:project:" + projectID }

// Claims are the identity token's claims.
type Claims struct {
	Issuer    string   `json:"iss"`
	Audience  string   `json:"aud"`
	Host      string   `json:"host"`
	Subject   string   `json:"sub"`
	Email     string   `json:"email"`
	Name      string   `json:"name"`
	Roles     []string `json:"roles"`
	IssuedAt  int64    `json:"iat"`
	Expiry    int64    `json:"exp"`
	ID        string   `json:"jti"`
	SessionID string   `json:"sid"`
	Version   int      `json:"v"`
}

// Signer mints tokens with one ES256 key.
type Signer struct {
	key *ecdsa.PrivateKey
	kid string
}

// KeyID is the "kid" of the signer's key.
func (s *Signer) KeyID() string { return s.kid }

// Mint signs c.
func (s *Signer) Mint(c Claims) (string, error) {
	sig, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: jose.JSONWebKey{Key: s.key, KeyID: s.kid}},
		(&jose.SignerOptions{}).WithType(TokenType))
	if err != nil {
		return "", fmt.Errorf("token signer: %w", err)
	}
	return jwt.Signed(sig).Claims(c).Serialize()
}

// Expect is what a verifier requires of a token.
type Expect struct{ Issuer, Audience, Host string }

// Verify checks token against the published keys: signature, type,
// version, issuer, audience, host and expiry (with ClockSkew).
func Verify(token string, keys jose.JSONWebKeySet, want Expect, now time.Time) (*Claims, error) {
	parsed, err := jwt.ParseSigned(token, []jose.SignatureAlgorithm{jose.ES256})
	if err != nil || len(parsed.Headers) != 1 {
		return nil, ErrInvalidToken
	}
	h := parsed.Headers[0]
	if typ, _ := h.ExtraHeaders[jose.HeaderType].(string); typ != TokenType {
		return nil, ErrInvalidToken
	}
	found := keys.Key(h.KeyID)
	if len(found) != 1 {
		return nil, ErrInvalidToken
	}
	var c Claims
	if err := parsed.Claims(found[0].Key, &c); err != nil {
		return nil, ErrInvalidToken
	}
	if c.Version != TokenVersion || c.Issuer != want.Issuer || c.Audience != want.Audience || c.Host != want.Host || c.Subject == "" {
		return nil, ErrInvalidToken
	}
	if now.After(time.Unix(c.Expiry, 0).Add(ClockSkew)) {
		return nil, ErrExpiredToken
	}
	return &c, nil
}
