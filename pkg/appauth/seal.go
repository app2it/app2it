package appauth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"strconv"
	"strings"
	"time"
)

// Cookie and header names shared with the edge function.
const (
	CookieName      = "__Host-app2it-auth"
	StateCookieName = "__Host-app2it-state"
	EdgeHeader      = "X-App2it-Edge"
	// EarlierEdgeHeader is the same signed assertion under its earlier name.
	EarlierEdgeHeader = "X-Appit-Edge"
	IdentityHeader    = "App2it-Identity"
	// EdgeAssertionMaxAge bounds the clock difference and replay window of
	// an X-App2it-Edge value.
	EdgeAssertionMaxAge = 60 * time.Second
)

// SealKeys are the edge's HMAC keys, as hex text used as bytes (as the
// preview-link key is). Previous is accepted during a rotation; it may be "".
type SealKeys struct{ Current, Previous string }

// SealKeySource reads the seal keys from the route store (*router.Router).
type SealKeySource interface {
	AppAuthSealKeys(ctx context.Context) (SealKeys, error)
}

func mac(key, message string) string {
	h := hmac.New(sha256.New, []byte(key))
	h.Write([]byte(message))
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

// Seal returns the cookie value "<jwt>.<seal>" for host, sealed with the
// current key.
func Seal(keys SealKeys, host, jwt string) string {
	return jwt + "." + mac(keys.Current, "v1|"+host+"|"+jwt)
}

// Unseal returns the JWT inside a cookie value sealed for host with the
// current or previous key.
func Unseal(keys SealKeys, host, value string) (string, bool) {
	i := strings.LastIndexByte(value, '.')
	if i <= 0 || i == len(value)-1 {
		return "", false
	}
	jwt, seal := value[:i], value[i+1:]
	for _, k := range []string{keys.Current, keys.Previous} {
		if k != "" && hmac.Equal([]byte(seal), []byte(mac(k, "v1|"+host+"|"+jwt))) {
			return jwt, true
		}
	}
	return "", false
}

// EdgeAssertion is the X-App2it-Edge value the edge adds to a /_app2it/
// request for host at t.
func EdgeAssertion(keys SealKeys, host string, t time.Time) string {
	ts := strconv.FormatInt(t.Unix(), 10)
	return ts + "." + mac(keys.Current, host+"|"+ts)
}

// VerifyEdgeAssertion reports whether value was made for host by the edge
// within EdgeAssertionMaxAge of now, with the current or previous key.
func VerifyEdgeAssertion(keys SealKeys, host, value string, now time.Time) bool {
	ts, sig, ok := strings.Cut(value, ".")
	if !ok {
		return false
	}
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return false
	}
	age := now.Sub(time.Unix(sec, 0))
	if age > EdgeAssertionMaxAge || age < -EdgeAssertionMaxAge {
		return false
	}
	for _, k := range []string{keys.Current, keys.Previous} {
		if k != "" && hmac.Equal([]byte(sig), []byte(mac(k, host+"|"+ts))) {
			return true
		}
	}
	return false
}
