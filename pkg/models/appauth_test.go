package models

import (
	"strings"
	"testing"
)

func TestValidAppRole(t *testing.T) {
	for _, ok := range []string{"user", "admin", "editor_2", "a", "read-only"} {
		if !ValidAppRole(ok) {
			t.Errorf("ValidAppRole(%q) = false", ok)
		}
	}
	for _, bad := range []string{"", "Admin", "2fast", "-x", "has space", "x.y", "a" + strings.Repeat("b", 40)} {
		if ValidAppRole(bad) {
			t.Errorf("ValidAppRole(%q) = true", bad)
		}
	}
}
