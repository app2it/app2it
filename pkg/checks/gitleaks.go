package checks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/appit-platform/appit/pkg/models"
)

// scanTimeout bounds one secrets scan.
const scanTimeout = 60 * time.Second

// maxReportBytes bounds the report read from the scanner.
const maxReportBytes = 16 << 20

// gitleaksConfig is passed explicitly, so a .gitleaks.toml in the scanned
// source is never used. An agent could otherwise add one to pass the check.
const gitleaksConfig = "[extend]\nuseDefault = true\n"

// Gitleaks scans a directory by running the gitleaks executable.
type Gitleaks struct {
	// Path is the executable. Empty uses "gitleaks" from PATH.
	Path string
	// Timeout overrides scanTimeout, for tests.
	Timeout time.Duration
}

// gitleaksArgs builds the command line. The repository can't influence it:
// its config and ignore files aren't read, inline allow comments are ignored,
// and redaction keeps secret values out of the report.
func gitleaksArgs(dir, configPath, ignorePath string) []string {
	return []string{"dir", dir,
		"--config", configPath,
		"--gitleaks-ignore-path", ignorePath,
		"--ignore-gitleaks-allow",
		"--redact",
		"--no-banner",
		"--log-level", "error",
		"--exit-code", "0",
		"--report-format", "json",
		"--report-path", "-",
	}
}

// Scan implements Scanner. Errors never include scanner output.
func (g *Gitleaks) Scan(ctx context.Context, dir string) ([]models.CheckFinding, error) {
	path := g.Path
	if path == "" {
		path = "gitleaks"
	}
	timeout := g.Timeout
	if timeout == 0 {
		timeout = scanTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	settings, err := os.MkdirTemp("", "appit-gitleaks-")
	if err != nil {
		return nil, fmt.Errorf("create scan settings: %w", err)
	}
	defer os.RemoveAll(settings)
	configPath := filepath.Join(settings, "config.toml")
	if err := os.WriteFile(configPath, []byte(gitleaksConfig), 0o600); err != nil {
		return nil, fmt.Errorf("write scan config: %w", err)
	}
	ignorePath := filepath.Join(settings, "ignore")
	if err := os.WriteFile(ignorePath, nil, 0o600); err != nil {
		return nil, fmt.Errorf("write scan ignore file: %w", err)
	}

	// gitleaks also reads <source>/.gitleaksignore, whatever the flags say, so a
	// repository could suppress its own findings. Hold the file aside for the scan.
	restore, err := holdIgnoreFile(dir)
	if err != nil {
		return nil, err
	}
	defer restore()

	cmd := exec.CommandContext(ctx, path, gitleaksArgs(dir, configPath, ignorePath)...)
	cmd.Dir = settings // not the source: a relative lookup must not find its files
	cmd.Env = []string{"HOME=" + settings, "PATH=/usr/bin:/bin"}
	var stdout limitedBuffer
	stdout.max = maxReportBytes
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, errors.New("secrets scan timed out")
		}
		return nil, errors.New("secrets scanner failed")
	}
	if stdout.over {
		return nil, errors.New("secrets scan report too large")
	}
	return decodeReport(stdout.Bytes(), dir)
}

// holdIgnoreFile moves a repository's .gitleaksignore out of the scanner's way,
// and returns a function that puts it back for the build. The name is one
// gitleaks doesn't read, and it stays in dir so the move is a plain rename.
func holdIgnoreFile(dir string) (func(), error) {
	original := filepath.Join(dir, ".gitleaksignore")
	if _, err := os.Lstat(original); errors.Is(err, os.ErrNotExist) {
		return func() {}, nil
	} else if err != nil {
		return nil, errors.New("could not inspect the source before scanning")
	}
	held := filepath.Join(dir, ".appit-held-gitleaksignore")
	if err := os.Rename(original, held); err != nil {
		return nil, errors.New("could not prepare the source for scanning")
	}
	return func() { _ = os.Rename(held, original) }, nil
}

// decodeReport keeps only file, line and rule, so the matched text is dropped
// here even if a scanner version failed to redact it.
func decodeReport(report []byte, dir string) ([]models.CheckFinding, error) {
	if len(bytes.TrimSpace(report)) == 0 {
		return nil, errors.New("secrets scanner returned no report")
	}
	var entries []struct {
		File      string `json:"File"`
		StartLine int    `json:"StartLine"`
		RuleID    string `json:"RuleID"`
	}
	if err := json.Unmarshal(report, &entries); err != nil {
		return nil, errors.New("secrets scanner returned an unreadable report")
	}
	findings := make([]models.CheckFinding, 0, len(entries))
	for _, e := range entries {
		file := e.File
		if rel, err := filepath.Rel(dir, file); err == nil && !strings.HasPrefix(rel, "..") {
			file = rel
		}
		findings = append(findings, models.CheckFinding{File: file, Line: e.StartLine, Rule: e.RuleID})
	}
	return findings, nil
}

// limitedBuffer stops storing past max and remembers that it did.
type limitedBuffer struct {
	bytes.Buffer
	max  int
	over bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > b.max {
		b.over = true
		return len(p), nil
	}
	return b.Buffer.Write(p)
}
