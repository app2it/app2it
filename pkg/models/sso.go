package models

import "time"

// Single sign-on records (DECISIONS.md D33). Secrets in them (the session
// token, the device code) are stored only as SHA-256 hashes.

// LoginRequest is one browser sign-in in progress: the OIDC state, nonce and
// PKCE verifier between the redirect to the identity provider and the
// callback. It is used once.
type LoginRequest struct {
	StateHash    string
	Nonce        string
	CodeVerifier string
	ReturnTo     string // a path under /auth/
	CreatedAt    time.Time
	ExpiresAt    time.Time
}

// Session is a signed-in browser.
type Session struct {
	LastActivityAt *time.Time
	ID             string
	UserID         string
	TokenHash      string
	CreatedAt      time.Time
	ExpiresAt      time.Time
}

// Device authorization states.
const (
	DevicePending  = "pending"
	DeviceApproved = "approved"
	DeviceDenied   = "denied"
)

// DeviceAuthorization is one CLI sign-in (app2it's own device flow): the CLI
// polls with the device code while the user approves the user code in a
// signed-in browser.
type DeviceAuthorization struct {
	ID             string
	DeviceCodeHash string
	UserCode       string // e.g. "BCDF-GHJK"
	ClientName     string // from the CLI, e.g. "app2it CLI on ada-laptop"
	Status         string
	UserID         string // who approved or denied
	TokenIssued    bool
	CreatedAt      time.Time
	ExpiresAt      time.Time
}

// DeviceStartRequest is the body of POST /auth/device.
type DeviceStartRequest struct {
	ClientName string `json:"client_name"`
}

// DeviceStartResponse follows RFC 8628's device authorization response.
type DeviceStartResponse struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

// DeviceTokenRequest is the body of POST /auth/device/token.
type DeviceTokenRequest struct {
	DeviceCode string `json:"device_code"`
}

// DeviceTokenResponse carries the expiring token once the user approved.
// While waiting, the endpoint answers 400 with Error set as in RFC 8628:
// "authorization_pending", "access_denied" or "expired_token".
type DeviceTokenResponse struct {
	Token     string    `json:"token,omitempty"`
	ExpiresAt time.Time `json:"expires_at,omitempty"`
	Email     string    `json:"email,omitempty"`
	Error     string    `json:"error,omitempty"`
}

// Audit actions of single sign-on.
const (
	AuditSignIn = "user.signin"
	// AuditSignInRefused records a sign-in the provider confirmed but app2it
	// refused (no matching account, unverified email, disabled user...).
	AuditSignInRefused = "user.signin.refused"
	AuditDeviceApprove = "device.approve"
	AuditDeviceDeny    = "device.deny"
)
