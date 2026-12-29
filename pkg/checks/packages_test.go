package checks

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/models"
)

type fakePackages struct {
	report PackageReport
	err    error
}

func (f fakePackages) ScanPackages(context.Context, Packages) (*PackageReport, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &f.report, nil
}

func finding(name, severity, fixed string, dev bool) models.CheckFinding {
	return models.CheckFinding{File: "package-lock.json", Package: name, Version: "1.0.0", Rule: "GHSA-" + name, Severity: severity, Fixed: fixed, Dev: dev}
}

func TestDependencies(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	fresh := now.Add(-time.Hour)
	lock := Packages{File: "package-lock.json", Format: "package-lock.json", Content: []byte("{}"), Declared: true}
	found := func(f ...models.CheckFinding) PackageScanner {
		return fakePackages{report: PackageReport{Findings: f, DatabaseTime: fresh}}
	}
	partly := Packages{File: "requirements.txt", Format: "requirements.txt", Content: []byte("jinja2==3.1.6\n"), Declared: true, Unpinned: []string{"flask"}}
	loose := partly
	loose.Content = nil
	tests := []struct {
		name          string
		packages      Packages
		scanner       PackageScanner
		report, block string
		says          []string
	}{
		{"clean", lock, found(), models.CheckPassed, models.CheckPassed, nil},
		{"no packages", Packages{}, nil, models.CheckPassed, models.CheckPassed, nil},
		{"malicious", lock, found(finding("evil", "malicious", "", false)), models.CheckFailed, models.CheckBlocked, []string{"evil 1.0.0 is a known malicious package (GHSA-evil): remove it"}},
		{"malicious in development", lock, found(finding("evil", "malicious", "", true)), models.CheckFailed, models.CheckBlocked, nil},
		{"critical with a fix", lock, found(finding("old", "critical", "1.2.0", false)), models.CheckFailed, models.CheckBlocked, []string{"old 1.0.0 has a critical vulnerability (GHSA-old): update to 1.2.0 or later", "Update package-lock.json, commit it and push again."}},
		{"critical without a fix", lock, found(finding("old", "critical", "", false)), models.CheckPassed, models.CheckPassed, []string{"Known vulnerabilities that don't stop a deploy: 1 critical."}},
		{"critical in development", lock, found(finding("old", "critical", "1.2.0", true)), models.CheckPassed, models.CheckPassed, nil},
		{"high and low", lock, found(finding("a", "low", "2", false), finding("b", "high", "2", false), finding("c", "high", "2", false)), models.CheckPassed, models.CheckPassed, []string{"Known vulnerabilities that don't stop a deploy: 2 high, 1 low."}},
		{"no lockfile", Packages{Missing: "there is no package-lock.json"}, nil, models.CheckNotRun, models.CheckNotRun, []string{"there is no package-lock.json"}},
		{"unreadable lockfile", Packages{File: "yarn.lock", Unreadable: true}, nil, models.CheckNotRun, models.CheckBlocked, nil},
		{"lockfile without the packages", lock, fakePackages{report: PackageReport{NoPackages: true, DatabaseTime: fresh}}, models.CheckNotRun, models.CheckBlocked, []string{"found no packages in package-lock.json"}},
		{"some versions not exact", partly, found(), models.CheckPassed, models.CheckPassed, []string{"Not checked, because requirements.txt gives no exact version (==): flask."}},
		{"no versions exact", loose, nil, models.CheckNotRun, models.CheckNotRun, []string{"flask"}},
		{"scan failed", lock, fakePackages{err: errors.New("exit 127: /private/path")}, models.CheckNotRun, models.CheckBlocked, []string{"did not finish"}},
		{"no scanner", lock, nil, models.CheckNotRun, models.CheckBlocked, nil},
		{"old data", lock, fakePackages{report: PackageReport{DatabaseTime: now.Add(-9 * 24 * time.Hour)}}, models.CheckPassed, models.CheckPassed, []string{"9 days old"}},
	}
	for _, tt := range tests {
		for mode, want := range map[Mode]string{Report: tt.report, Block: tt.block} {
			t.Run(tt.name+" "+string(mode), func(t *testing.T) {
				c := &Checker{Policy: Policy{Secrets: Off, Dependencies: mode, SignIn: Off, Owner: Off}, Packages: tt.scanner, Now: func() time.Time { return now }}
				got := find(t, c.Run(context.Background(), &models.Project{}, &models.Deployment{}, "", &tt.packages), models.CheckDependencies)
				if got.Result != want {
					t.Errorf("result = %s, want %s (%s)", got.Result, want, got.Message)
				}
				for _, s := range tt.says {
					if !strings.Contains(got.Message, s) {
						t.Errorf("message = %q, want %q", got.Message, s)
					}
				}
				if strings.Contains(got.Message, "/private/path") {
					t.Error("the scanner's own error reached the message")
				}
			})
		}
	}
}

func TestDependenciesPutsWhatStopsFirstAndBoundsTheList(t *testing.T) {
	var many []models.CheckFinding
	for range 200 {
		many = append(many, finding("a", "high", "2", false))
	}
	many = append(many, finding("old", "critical", "2", false), finding("evil", "malicious", "", false))
	c := &Checker{Policy: Policy{Secrets: Off, Dependencies: Block, SignIn: Off, Owner: Off}, Packages: fakePackages{report: PackageReport{Findings: many, DatabaseTime: time.Now()}}}
	got := find(t, c.Run(context.Background(), &models.Project{}, &models.Deployment{}, "", &Packages{File: "yarn.lock", Content: []byte("x")}), models.CheckDependencies)
	if len(got.Findings) != maxFindings || got.Findings[0].Package != "evil" || got.Findings[1].Package != "old" || !strings.Contains(got.Message, "200 high") {
		t.Fatalf("%d findings, first %+v, message %q", len(got.Findings), got.Findings[:2], got.Message)
	}
}

func TestDependenciesOffOrUnknownSourceAddsNoResult(t *testing.T) {
	c := &Checker{Policy: Policy{Secrets: Off, Dependencies: Off, SignIn: Off, Owner: Off}}
	if o := c.Run(context.Background(), &models.Project{}, &models.Deployment{}, "", &Packages{}); len(o.Results) != 0 {
		t.Errorf("off: %+v", o.Results)
	}
	c.Policy.Dependencies = Block
	if o := c.Run(context.Background(), &models.Project{}, &models.Deployment{}, "", nil); len(o.Results) != 0 {
		t.Errorf("no source: %+v", o.Results)
	}
	if o := c.RunMetadata(context.Background(), &models.Project{}, &models.Deployment{}); len(o.Results) != 0 {
		t.Errorf("promotion: %+v", o.Results)
	}
}

func TestCompareVersions(t *testing.T) {
	order := []string{"0.9", "1.0.0-beta.1", "1.0.0", "1.0.1", "1.2", "1.10.0", "2.0.0rc1", "2.0", "4.17.21"}
	for i := range order {
		for j := range order {
			got := compareVersions(order[i], order[j])
			if (got < 0) != (i < j) || (got > 0) != (i > j) {
				t.Errorf("compare(%s, %s) = %d", order[i], order[j], got)
			}
		}
	}
	if compareVersions("v1.0+build", "1.0.0") != 0 {
		t.Error("build metadata or trailing zeros changed the order")
	}
}
