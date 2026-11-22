// Package appauth implements appit-managed authentication for hosted apps
// (DECISIONS.md D84, D86; docs/design/app2it-managed-authentication.md).
package appauth

import (
	"net/url"
	"strings"
)

// maxNext bounds the return path kept in a sign-in transaction.
const maxNext = 2048

// ValidNext reports whether p is a safe place to return to on the app host:
// a path that starts with exactly one "/", with no scheme, host, backslash
// or control character.
func ValidNext(p string) bool {
	if p == "" || p[0] != '/' || strings.HasPrefix(p, "//") || len(p) > maxNext {
		return false
	}
	for _, c := range p {
		if c < 0x20 || c == 0x7f || c == '\\' {
			return false
		}
	}
	u, err := url.Parse(p)
	return err == nil && u.Scheme == "" && u.Host == "" && u.User == nil
}
