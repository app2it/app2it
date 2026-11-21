// Package sso signs users in through an OpenID Connect provider (Okta,
// Keycloak or any other) with the authorization-code flow, PKCE and a nonce
// (DECISIONS.md D33).
package sso

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// Config identifies the app2it client at the identity provider.
type Config struct {
	IssuerURL    string
	ClientID     string
	ClientSecret string
	// RedirectURL is app2it's callback, https://api.<domain>/auth/callback.
	RedirectURL string
	// HTTPClient is used for discovery, token and key requests (tests).
	HTTPClient *http.Client
}

// Identity is what app2it learns about a signed-in user.
type Identity struct {
	Subject       string
	Email         string
	EmailVerified bool
	Name          string
	// VerifiedFrom says where email_verified came from, for the refusal log:
	// for example "id_token=absent userinfo=false". It holds no secrets.
	VerifiedFrom string
}

// Provider is a discovered OIDC provider.
type Provider struct {
	oauth    oauth2.Config
	provider *oidc.Provider
	verifier *oidc.IDTokenVerifier
	client   *http.Client
}

// New discovers the provider's endpoints and keys from its issuer URL.
func New(ctx context.Context, cfg Config) (*Provider, error) {
	if cfg.IssuerURL == "" || cfg.ClientID == "" || cfg.ClientSecret == "" || cfg.RedirectURL == "" {
		return nil, errors.New("sso: issuer URL, client ID, client secret and redirect URL are required")
	}
	if cfg.HTTPClient != nil {
		ctx = oidc.ClientContext(ctx, cfg.HTTPClient)
	}
	p, err := oidc.NewProvider(ctx, cfg.IssuerURL)
	if err != nil {
		return nil, fmt.Errorf("sso: discover %s: %w", cfg.IssuerURL, err)
	}
	return &Provider{
		oauth: oauth2.Config{
			ClientID:     cfg.ClientID,
			ClientSecret: cfg.ClientSecret,
			RedirectURL:  cfg.RedirectURL,
			Endpoint:     p.Endpoint(),
			Scopes:       []string{oidc.ScopeOpenID, "email", "profile"},
		},
		provider: p,
		verifier: p.Verifier(&oidc.Config{ClientID: cfg.ClientID}),
		client:   cfg.HTTPClient,
	}, nil
}

// AuthURL is where the browser goes to sign in. state and nonce are random
// and single use; verifier is the PKCE code verifier (oauth2.GenerateVerifier).
func (p *Provider) AuthURL(state, nonce, verifier string) string {
	return p.oauth.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier))
}

// Exchange redeems the callback's code and verifies the ID token: its
// signature, issuer, audience, expiry and nonce. A provider may return the
// email claims only from UserInfo (OIDC Core 5.3.2; Okta's org authorization
// server does when it also issues an access token), so a missing email or
// email_verified claim is read from UserInfo for the same subject.
func (p *Provider) Exchange(ctx context.Context, code, verifier, nonce string) (*Identity, error) {
	if p.client != nil {
		ctx = oidc.ClientContext(ctx, p.client)
	}
	tok, err := p.oauth.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return nil, fmt.Errorf("sso: exchange code: %w", err)
	}
	raw, ok := tok.Extra("id_token").(string)
	if !ok || raw == "" {
		return nil, errors.New("sso: the provider returned no ID token")
	}
	idt, err := p.verifier.Verify(ctx, raw)
	if err != nil {
		return nil, fmt.Errorf("sso: verify ID token: %w", err)
	}
	if idt.Nonce != nonce {
		return nil, errors.New("sso: ID token nonce does not match the sign-in")
	}
	var claims identityClaims
	if err := idt.Claims(&claims); err != nil {
		return nil, fmt.Errorf("sso: read ID token claims: %w", err)
	}
	from := "id_token=" + describeVerified(claims.EmailVerified)
	if claims.Email == "" || claims.EmailVerified == nil {
		info, err := p.provider.UserInfo(ctx, oauth2.StaticTokenSource(tok))
		if err != nil {
			return nil, fmt.Errorf("sso: read user info: %w", err)
		}
		if info.Subject != idt.Subject {
			return nil, errors.New("sso: user info is for a different subject than the ID token")
		}
		var more identityClaims
		if err := info.Claims(&more); err != nil {
			return nil, fmt.Errorf("sso: read user info claims: %w", err)
		}
		if claims.Email == "" {
			claims.Email = more.Email
		}
		from += " userinfo=" + describeVerified(more.EmailVerified)
		if claims.EmailVerified == nil {
			claims.EmailVerified = more.EmailVerified
		}
		if claims.Name == "" {
			claims.Name = more.Name
		}
	}
	verified := claims.EmailVerified != nil && bool(*claims.EmailVerified)
	return &Identity{Subject: idt.Subject, Email: claims.Email, EmailVerified: verified, Name: claims.Name, VerifiedFrom: from}, nil
}

// describeVerified renders an email_verified claim for logs.
func describeVerified(b *flexBool) string {
	switch {
	case b == nil:
		return "absent"
	case bool(*b):
		return "true"
	default:
		return "false"
	}
}

type identityClaims struct {
	Email         string    `json:"email"`
	EmailVerified *flexBool `json:"email_verified"`
	Name          string    `json:"name"`
}

// flexBool accepts true or "true": some providers send email_verified as a
// string in UserInfo.
type flexBool bool

func (b *flexBool) UnmarshalJSON(data []byte) error {
	switch string(data) {
	case "true", `"true"`:
		*b = true
	case "false", `"false"`:
		*b = false
	default:
		return fmt.Errorf("email_verified: unexpected value %s", data)
	}
	return nil
}
