package models

import (
	"strings"
	"testing"
)

func TestPreviewLabel(t *testing.T) {
	long := strings.Repeat("x", 70)
	for _, tt := range []struct {
		slug, branch string
		unique       bool
		want         string
	}{
		{"shop", "feature/Login_Page", false, "shop--feature-login-page"},
		{"shop", "fix--double", false, "shop--fix-double"},
		{"shop", "UPPER", false, "shop--upper"},
	} {
		if got := PreviewLabel(tt.slug, tt.branch, tt.unique); got != tt.want {
			t.Errorf("PreviewLabel(%q, %q) = %q, want %q", tt.slug, tt.branch, got, tt.want)
		}
	}
	for _, c := range []struct{ slug, branch string }{
		{"shop", "next"}, {"shop", "///"}, {"shop", long}, {strings.Repeat("s", 63), "a"}, {"shop", "feature/x"},
	} {
		for _, unique := range []bool{false, true} {
			got := PreviewLabel(c.slug, c.branch, unique)
			if !ValidSlug(got) || len(got) > 63 || !strings.Contains(got, "--") && len(c.slug) < 60 {
				t.Errorf("PreviewLabel(%q, %q, %v) = %q is not a valid label", c.slug, c.branch, unique, got)
			}
			if got == NextLabel(c.slug) {
				t.Errorf("PreviewLabel(%q, %q) collides with the next host", c.slug, c.branch)
			}
		}
	}
	if PreviewLabel("shop", "feature/x", true) == PreviewLabel("shop", "feature-x", true) {
		t.Error("unique labels of different branches must differ")
	}
	if PreviewLabel("shop", "a", false) == PreviewLabel("shop", "a", true) {
		t.Error("unique must add a suffix")
	}
	if e := PreviewEndpoint("feature/x"); !strings.HasPrefix(e, "pv-") || len(e) != 13 || e == PreviewEndpoint("feature-x") {
		t.Errorf("PreviewEndpoint = %q", e)
	}
}
