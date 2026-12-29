package checks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/app2it/app2it/pkg/models"
)

// OSVScanner looks up packages in a local copy of the OSV database, by running
// the osv-scanner executable offline. It sends nothing about an app anywhere.
type OSVScanner struct {
	// Path is the executable.
	Path string
	// Database is the local copy.
	Database *VulnerabilityDatabase
	// Timeout overrides scanTimeout, for tests.
	Timeout time.Duration

	// One scan at a time: each loads the database, about 200 MB of memory.
	slot chan struct{}
}

// NewOSVScanner returns a scanner that uses database.
func NewOSVScanner(path string, database *VulnerabilityDatabase) *OSVScanner {
	return &OSVScanner{Path: path, Database: database, slot: make(chan struct{}, 1)}
}

// osv-scanner's exit codes. Any other one is a failure, such as an unreadable
// lockfile (127), and must not read as a pass.
const (
	osvClean      = 0
	osvVulnerable = 1
	osvNoPackages = 128
)

// ScanPackages implements PackageScanner. The scanner gets a copy of the
// lockfile in an empty directory and app2it's own settings, so an
// osv-scanner.toml or .gitignore in the repository can't hide anything.
func (s *OSVScanner) ScanPackages(ctx context.Context, p Packages) (*PackageReport, error) {
	if err := s.Database.wait(ctx); err != nil {
		return nil, err
	}
	select {
	case s.slot <- struct{}{}:
		defer func() { <-s.slot }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	updated, err := s.Database.Updated()
	if err != nil {
		return nil, err
	}
	timeout := s.Timeout
	if timeout == 0 {
		timeout = scanTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	dir, err := os.MkdirTemp("", "app2it-osv-")
	if err != nil {
		return nil, fmt.Errorf("create scan directory: %w", err)
	}
	defer os.RemoveAll(dir)
	config, lockfile := filepath.Join(dir, "settings.toml"), filepath.Join(dir, filepath.Base(p.Format))
	if err := errors.Join(os.WriteFile(config, nil, 0o600), os.WriteFile(lockfile, p.Content, 0o600)); err != nil {
		return nil, fmt.Errorf("prepare the scan: %w", err)
	}
	cmd := exec.CommandContext(ctx, s.Path, "scan", "source", "--offline", "--config", config, "--format", "json", "--verbosity", "error", "-L", lockfile)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "PATH=/usr/bin:/bin", "OSV_SCANNER_LOCAL_DB_CACHE_DIRECTORY=" + s.Database.Dir}
	stdout, stderr := limitedBuffer{max: maxReportBytes}, limitedBuffer{max: 4 << 10}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	if ctx.Err() != nil {
		return nil, errors.New("dependency scan timed out")
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return nil, fmt.Errorf("run the dependency scanner: %w", err)
	}
	report := &PackageReport{DatabaseTime: updated}
	switch code := cmd.ProcessState.ExitCode(); code {
	case osvNoPackages:
		report.NoPackages = true
		return report, nil
	case osvClean, osvVulnerable:
		if stdout.over {
			return nil, errors.New("dependency scan report too large")
		}
		report.Findings, err = decodeOSV(stdout.Bytes(), p.File)
		if err == nil && code == osvVulnerable && len(report.Findings) == 0 {
			err = errors.New("dependency scanner reported a problem but no findings")
		}
		return report, err
	default:
		return nil, fmt.Errorf("dependency scanner exited with %d: %s", code, strings.TrimSpace(stderr.String()))
	}
}

type osvVulnerability struct {
	ID               string `json:"id"`
	DatabaseSpecific struct {
		Severity any `json:"severity"`
	} `json:"database_specific"`
	Affected []struct {
		Package struct {
			Name string `json:"name"`
		} `json:"package"`
		Ranges []struct {
			Type   string `json:"type"`
			Events []struct {
				Introduced string `json:"introduced"`
				Fixed      string `json:"fixed"`
			} `json:"events"`
		} `json:"ranges"`
	} `json:"affected"`
}

func decodeOSV(raw []byte, file string) ([]models.CheckFinding, error) {
	var report struct {
		Results []struct {
			Packages []struct {
				Package struct {
					Name    string `json:"name"`
					Version string `json:"version"`
				} `json:"package"`
				Groups []struct {
					IDs         []string `json:"ids"`
					Aliases     []string `json:"aliases"`
					MaxSeverity string   `json:"max_severity"`
				} `json:"groups"`
				Dependencies    []string           `json:"dependency_groups"`
				Vulnerabilities []osvVulnerability `json:"vulnerabilities"`
			} `json:"packages"`
		} `json:"results"`
	}
	if err := json.Unmarshal(raw, &report); err != nil {
		return nil, errors.New("dependency scanner returned an unreadable report")
	}
	findings := []models.CheckFinding{}
	for _, r := range report.Results {
		for _, p := range r.Packages {
			// npm marks a package that is optional for the app and also used in
			// development as both, so only "dev" alone means it isn't shipped.
			dev := slices.Equal(p.Dependencies, []string{"dev"})
			for _, g := range p.Groups {
				if len(g.IDs) == 0 {
					continue
				}
				f := models.CheckFinding{File: file, Rule: g.IDs[0], Package: p.Package.Name, Version: p.Package.Version, Dev: dev}
				f.Severity = scoreSeverity(g.MaxSeverity)
				for _, v := range p.Vulnerabilities {
					if !slices.Contains(g.IDs, v.ID) {
						continue
					}
					label, _ := v.DatabaseSpecific.Severity.(string)
					f.Severity = worse(f.Severity, strings.ToLower(label))
					if fixed := v.fixedAfter(p.Package.Name, p.Package.Version); fixed != "" && (f.Fixed == "" || compareVersions(fixed, f.Fixed) > 0) {
						f.Fixed = fixed // every advisory in the group needs fixing
					}
				}
				for _, id := range slices.Concat(g.IDs, g.Aliases) {
					if strings.HasPrefix(id, "MAL-") {
						f.Severity, f.Rule = severityMalicious, id
						break
					}
				}
				findings = append(findings, f)
			}
		}
	}
	return findings, nil
}

// scoreSeverity names a CVSS score the way GitHub's advisories do.
func scoreSeverity(score string) string {
	n, err := strconv.ParseFloat(score, 64)
	switch {
	case err != nil || n <= 0:
		return severityUnknown
	case n >= 9:
		return severityCritical
	case n >= 7:
		return severityHigh
	case n >= 4:
		return severityModerate
	}
	return severityLow
}

func worse(a, b string) string {
	if i := slices.Index(severities, b); i > 0 && i < slices.Index(severities, a) { // never "malicious" from a label
		return b
	}
	return a
}

// fixedAfter is the lowest version that fixes v for the package at version, or
// "" when there is none.
func (v osvVulnerability) fixedAfter(name, version string) string {
	best := ""
	for _, a := range v.Affected {
		if !strings.EqualFold(a.Package.Name, name) {
			continue
		}
		for _, r := range a.Ranges {
			if r.Type == "GIT" {
				continue
			}
			introduced := ""
			for _, e := range r.Events {
				if e.Introduced != "" {
					introduced = e.Introduced
				}
				if e.Fixed != "" && compareVersions(introduced, version) <= 0 && compareVersions(e.Fixed, version) > 0 &&
					(best == "" || compareVersions(e.Fixed, best) < 0) {
					best = e.Fixed
				}
			}
		}
	}
	return best
}

// compareVersions orders versions by their leading numbers, then puts a
// pre-release before its release. That is enough to choose which fix to
// suggest; the scanner itself decides whether a version is affected.
func compareVersions(a, b string) int {
	an, as := splitVersion(a)
	bn, bs := splitVersion(b)
	for i := range max(len(an), len(bn)) {
		var x, y int
		if i < len(an) {
			x = an[i]
		}
		if i < len(bn) {
			y = bn[i]
		}
		if x != y {
			return x - y
		}
	}
	switch {
	case as == bs:
		return 0
	case as == "":
		return 1
	case bs == "":
		return -1
	}
	return strings.Compare(as, bs)
}

func splitVersion(v string) ([]int, string) {
	v, _, _ = strings.Cut(strings.TrimPrefix(v, "v"), "+")
	var nums []int
	for {
		i := 0
		for i < len(v) && v[i] >= '0' && v[i] <= '9' {
			i++
		}
		n, err := strconv.Atoi(v[:i])
		if err != nil {
			return nums, v
		}
		nums = append(nums, n)
		v = v[i:]
		if len(v) < 2 || v[0] != '.' || v[1] < '0' || v[1] > '9' {
			return nums, v
		}
		v = v[1:]
	}
}
