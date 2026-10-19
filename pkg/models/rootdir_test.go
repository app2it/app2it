package models

import "testing"

func TestCleanRootDir(t *testing.T) {
	for in, want := range map[string]string{"": "", ".": "", "/": "", "apps/web": "apps/web", "/apps/web/": "apps/web", " web ": "web"} {
		if got, err := CleanRootDir(in); err != nil || got != want {
			t.Errorf("CleanRootDir(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"../x", "apps/../..", "a//b", "a/./b", "a\\b", "a\x00b"} {
		if got, err := CleanRootDir(bad); err == nil {
			t.Errorf("CleanRootDir(%q) = %q, want an error", bad, got)
		}
	}
}
