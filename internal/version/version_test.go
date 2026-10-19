package version

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultIsDev(t *testing.T) {
	if Version != "dev" {
		t.Fatalf("Version = %q without ldflags", Version)
	}
	if !strings.HasPrefix(String(), "dev") {
		t.Errorf("String() = %q", String())
	}
}

// A release build sets the version through the linker, which is what
// scripts/release.sh does.
func TestLinkerSetsVersion(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary")
	}
	bin := filepath.Join(t.TempDir(), "printversion")
	build := exec.Command("go", "build", "-ldflags", "-X "+LinkerFlag+"=v1.2.3", "-o", bin, "./testdata/printversion")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	out, err := exec.Command(bin).Output()
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "v1.2.3" {
		t.Errorf("release build reports %q", out)
	}
}
