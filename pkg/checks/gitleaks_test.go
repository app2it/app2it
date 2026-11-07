package checks

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/models"
)

// fakeGitleaks writes an executable that prints report and exits with code,
// recording its arguments.
func fakeGitleaks(t *testing.T, report string, code int) (path, argsFile string) {
	t.Helper()
	dir := t.TempDir()
	path = filepath.Join(dir, "gitleaks")
	argsFile = filepath.Join(dir, "args")
	reportFile := filepath.Join(dir, "report")
	if err := os.WriteFile(reportFile, []byte(report), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argsFile + "\ncat " + reportFile + "\nexit " + string(rune('0'+code)) + "\n"
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path, argsFile
}

func TestGitleaksRefusesRepositorySuppression(t *testing.T) {
	path, argsFile := fakeGitleaks(t, "[]", 0)
	src := t.TempDir()
	if _, err := (&Gitleaks{Path: path}).Scan(context.Background(), src); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Split(strings.TrimSpace(string(b)), "\n")
	for _, want := range []string{"--ignore-gitleaks-allow", "--redact", "--config", "--gitleaks-ignore-path"} {
		if !slices.Contains(args, want) {
			t.Errorf("%s missing from %v", want, args)
		}
	}
	for _, flag := range []string{"--config", "--gitleaks-ignore-path"} {
		value := args[slices.Index(args, flag)+1]
		if strings.HasPrefix(value, src) {
			t.Errorf("%s points into the scanned source: %s", flag, value)
		}
	}
}

func TestGitleaksKeepsOnlyLocationAndRule(t *testing.T) {
	src := t.TempDir()
	report := `[{"File":"` + filepath.Join(src, "a.js") + `","StartLine":3,"RuleID":"aws","Secret":"LEAKED","Match":"LEAKED","Fingerprint":"x"}]`
	path, _ := fakeGitleaks(t, report, 0)
	findings, err := (&Gitleaks{Path: path}).Scan(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || findings[0].File != "a.js" || findings[0].Line != 3 || findings[0].Rule != "aws" {
		t.Errorf("findings = %+v", findings)
	}
}

func TestGitleaksFailuresAreErrorsWithoutOutput(t *testing.T) {
	tests := []struct {
		name   string
		report string
		code   int
	}{
		{"nonzero exit", "LEAKED", 2},
		{"empty report", "", 0},
		{"unreadable report", "LEAKED not json", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path, _ := fakeGitleaks(t, tt.report, tt.code)
			_, err := (&Gitleaks{Path: path}).Scan(context.Background(), t.TempDir())
			if err == nil {
				t.Fatal("expected an error")
			}
			if strings.Contains(err.Error(), "LEAKED") {
				t.Errorf("error repeats output: %v", err)
			}
		})
	}
}

func TestGitleaksMissingExecutable(t *testing.T) {
	if _, err := (&Gitleaks{Path: filepath.Join(t.TempDir(), "none")}).Scan(context.Background(), t.TempDir()); err == nil {
		t.Fatal("expected an error")
	}
}

func TestGitleaksTimeout(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "gitleaks")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexec sleep 30\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := (&Gitleaks{Path: path, Timeout: 50 * time.Millisecond}).Scan(context.Background(), t.TempDir()); err == nil {
		t.Fatal("expected a timeout")
	}
}

// TestRealGitleaks runs the real scanner when it is installed. It proves what
// the fakes can't: the flags exist and the repository can't suppress a finding.
// Each suppression has a control showing it does work against bare gitleaks, so
// a passing test means our flags are what defeat it.
// GITLEAKS_REQUIRED=1 (set in CI) turns a missing binary into a failure.
func TestRealGitleaks(t *testing.T) {
	bin, err := exec.LookPath("gitleaks")
	if err != nil {
		if os.Getenv("GITLEAKS_REQUIRED") == "1" {
			t.Fatal("gitleaks is required here but not installed")
		}
		t.Skip("gitleaks not installed")
	}
	// Random-looking, because gitleaks filters obvious placeholders. Assembled
	// here so this file holds no scannable token. It was never a real credential.
	token := "ghp_" + "Xk2mQ9vLt7RwB4nZpY" + "8sHc3JfD6aGe1TuKo5"
	line := `const k = "` + token + `";`
	write := func(t *testing.T, dir, name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	scan := func(t *testing.T, dir string) []models.CheckFinding {
		t.Helper()
		findings, err := (&Gitleaks{Path: bin}).Scan(context.Background(), dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range findings {
			if strings.Contains(f.File+f.Rule, token) {
				t.Errorf("finding holds the secret: %+v", f)
			}
		}
		return findings
	}
	// bare runs gitleaks as someone would by default, inside the directory.
	bare := func(t *testing.T, dir string) int {
		t.Helper()
		cmd := exec.Command(bin, "dir", ".", "--no-banner", "--log-level", "error", "--exit-code", "0", "--report-format", "json", "--report-path", "-")
		cmd.Dir = dir
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("bare gitleaks: %v", err)
		}
		return strings.Count(string(out), `"RuleID"`)
	}
	t.Run("clean", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, "a.js", "console.log(1)\n")
		if n := len(scan(t, dir)); n != 0 {
			t.Errorf("findings = %d", n)
		}
	})
	t.Run("planted", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, "a.js", line+"\n")
		findings := scan(t, dir)
		if len(findings) == 0 {
			t.Fatal("missed the planted token")
		}
		if f := findings[0]; f.File != "a.js" || f.Line != 1 || f.Rule == "" {
			t.Errorf("finding = %+v", f)
		}
	})
	suppressions := []struct {
		name  string
		setup func(t *testing.T, dir string)
	}{
		{"repository config", func(t *testing.T, dir string) {
			write(t, dir, "a.js", line+"\n")
			write(t, dir, ".gitleaks.toml", "[extend]\nuseDefault = true\n[allowlist]\npaths = ['''a\\.js''']\n")
		}},
		{"inline comment", func(t *testing.T, dir string) {
			write(t, dir, "a.js", line+" // gitleaks:allow\n")
		}},
		{"ignore file", func(t *testing.T, dir string) {
			write(t, dir, "a.js", line+"\n")
			write(t, dir, ".gitleaksignore", "a.js:github-pat:1\n"+filepath.Join(dir, "a.js")+":github-pat:1\n")
		}},
	}
	for _, s := range suppressions {
		t.Run(s.name, func(t *testing.T) {
			dir := t.TempDir()
			s.setup(t, dir)
			if n := bare(t, dir); n != 0 {
				t.Fatalf("control: bare gitleaks found %d, so this suppression proves nothing", n)
			}
			before, _ := os.ReadFile(filepath.Join(dir, ".gitleaksignore"))
			if n := len(scan(t, dir)); n == 0 {
				t.Error("the repository suppressed the finding")
			}
			// The build sees the source exactly as committed.
			after, _ := os.ReadFile(filepath.Join(dir, ".gitleaksignore"))
			if string(before) != string(after) {
				t.Error("the scan changed .gitleaksignore")
			}
			if _, err := os.Stat(filepath.Join(dir, ".appit-held-gitleaksignore")); err == nil {
				t.Error("the held file was left behind")
			}
		})
	}
}
