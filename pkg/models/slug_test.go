package models

import (
	"strings"
	"testing"
)

func TestValidSlug(t *testing.T) {
	valid := []string{"a", "demo", "my-app-2", strings.Repeat("a", 63)}
	invalid := []string{"", "-demo", "demo-", "Demo", "my_app", "a.b", "../x", strings.Repeat("a", 64)}
	for _, s := range valid {
		if !ValidSlug(s) {
			t.Errorf("ValidSlug(%q) = false, want true", s)
		}
	}
	for _, s := range invalid {
		if ValidSlug(s) {
			t.Errorf("ValidSlug(%q) = true, want false", s)
		}
	}
}

func TestDeriveSlug(t *testing.T) {
	tests := map[string]string{
		"My Web App":                    "my-web-app",
		"  --Hello__World!! ":           "hello-world",
		"café":                          "caf",
		"!!!":                           "",
		strings.Repeat("ab-", 30) + "z": strings.TrimRight(strings.Repeat("ab-", 21), "-"),
	}
	for in, want := range tests {
		if got := DeriveSlug(in); got != want {
			t.Errorf("DeriveSlug(%q) = %q, want %q", in, got, want)
		}
		if got := DeriveSlug(in); got != "" && !ValidSlug(got) {
			t.Errorf("DeriveSlug(%q) = %q is not a valid slug", in, got)
		}
	}
}

func TestIsReservedSlug(t *testing.T) {
	if !IsReservedSlug("api") || IsReservedSlug("my-api") {
		t.Fatal("reserved slug check is wrong")
	}
}
