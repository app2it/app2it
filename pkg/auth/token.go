// Package auth issues and verifies personal API tokens.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"fmt"
	"strings"
)

// TokenPrefix starts every app2it token, making leaked tokens easy to recognize.
const TokenPrefix = "app2it_"

// EarlierTokenPrefix starts tokens issued before the rename. They stay valid.
const EarlierTokenPrefix = "appit_"

// displayPrefixLen is how much of a token is kept for listings ("app2it_ABCDE").
const displayPrefixLen = 12

// minTokenLen rejects weak operator-supplied tokens, such as a bootstrap token.
const minTokenLen = len(TokenPrefix) + 32

var tokenEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewToken returns a new random token: "app2it_" followed by 52 base32
// characters (32 random bytes).
func NewToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	return TokenPrefix + tokenEncoding.EncodeToString(b)
}

// HashToken returns the hex SHA-256 of token. Tokens carry 256 bits of
// entropy, so a fast hash is sufficient and allows lookup by hash.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// DisplayPrefix returns the part of token that is safe to show in listings.
func DisplayPrefix(token string) string {
	if len(token) <= displayPrefixLen {
		return token
	}
	return token[:displayPrefixLen]
}

// ValidateToken checks that token has the app2it format and enough length.
func ValidateToken(token string) error {
	if !HasTokenPrefix(token) {
		return fmt.Errorf("token must start with %q", TokenPrefix)
	}
	if len(token) < minTokenLen {
		return fmt.Errorf("token must be at least %d characters", minTokenLen)
	}
	return nil
}

// HasTokenPrefix reports whether token carries the current or earlier prefix.
func HasTokenPrefix(token string) bool {
	return strings.HasPrefix(token, TokenPrefix) || strings.HasPrefix(token, EarlierTokenPrefix)
}
