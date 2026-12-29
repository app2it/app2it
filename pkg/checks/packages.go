package checks

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/app2it/app2it/pkg/models"
)

// Packages is what an app installs, read from its lockfile before any of its
// code runs. The zero value is an app with no packages.
type Packages struct {
	// File is the lockfile as the builder knows it, relative to the repository.
	File string
	// Format is the name the scanner knows the lockfile by.
	Format string
	// Content is the lockfile. The scanner reads this copy, never the repository.
	Content []byte
	// Declared is true when the app names packages, so that finding none is an error.
	Declared bool
	// Unpinned are packages with no exact version, which can't be checked.
	Unpinned []string
	// Missing says how to add the lockfile, when there is none.
	Missing string
	// Unreadable is true when a lockfile exists but can't be read.
	Unreadable bool
}

// PackageReport is one scan's result.
type PackageReport struct {
	Findings []models.CheckFinding
	// NoPackages is true when the lockfile lists none.
	NoPackages bool
	// DatabaseTime is when the vulnerability data was last known to be current.
	DatabaseTime time.Time
}

// PackageScanner looks up packages' known vulnerabilities.
type PackageScanner interface {
	ScanPackages(ctx context.Context, p Packages) (*PackageReport, error)
}

// Severities of a dependency finding, worst first.
const (
	severityMalicious = "malicious"
	severityCritical  = "critical"
	severityHigh      = "high"
	severityModerate  = "moderate"
	severityLow       = "low"
	severityUnknown   = "unknown"
)

var severities = []string{severityMalicious, severityCritical, severityHigh, severityModerate, severityLow, severityUnknown}

// maxFindings bounds what one deployment stores. The message has the full count.
const maxFindings = 50

// staleDatabase is when results start to say how old the vulnerability data is.
const staleDatabase = 7 * 24 * time.Hour

// stops reports whether a finding stops a deployment in block mode: a
// malicious package always does, because it runs during the build; a critical
// vulnerability does when there is a version to update to and the app ships it.
func stops(f models.CheckFinding) bool {
	return f.Severity == severityMalicious || f.Severity == severityCritical && f.Fixed != "" && !f.Dev
}

func (c *Checker) dependencies(ctx context.Context, p Packages) models.CheckResult {
	const check = models.CheckDependencies
	mode := c.Policy.Dependencies
	switch {
	case p.Unreadable:
		return notEvaluated(check, mode, "could not read "+p.File+"; it must be an ordinary file under 64 MB")
	case p.Missing != "":
		// Not a block, even in block mode: the app still deploys as before.
		return models.CheckResult{Check: check, Result: models.CheckNotRun, Message: p.Missing}
	}
	unpinned := ""
	if len(p.Unpinned) > 0 {
		unpinned = "Not checked, because " + p.File + " gives no exact version (==): " + some(p.Unpinned, 5) + "."
	}
	if p.File == "" {
		return result(check, mode, "", nil)
	}
	if len(p.Content) == 0 && unpinned != "" {
		return models.CheckResult{Check: check, Result: models.CheckNotRun, Message: unpinned}
	}
	if c.Packages == nil {
		return notEvaluated(check, mode, "the dependency scanner is not available; ask your platform team")
	}
	report, err := c.Packages.ScanPackages(ctx, p)
	if err != nil {
		return notEvaluated(check, mode, "the dependency scan did not finish; try again or ask your platform team")
	}
	if report.NoPackages && p.Declared {
		return notEvaluated(check, mode, "found no packages in "+p.File+", although the app uses some; create it again and commit it")
	}

	findings := slices.Clone(report.Findings)
	slices.SortStableFunc(findings, func(a, b models.CheckFinding) int {
		if stops(a) != stops(b) {
			if stops(a) {
				return -1
			}
			return 1
		}
		return slices.Index(severities, a.Severity) - slices.Index(severities, b.Severity)
	})
	var stopping []string
	others := map[string]int{}
	for _, f := range findings {
		if stops(f) {
			stopping = append(stopping, describe(f))
		} else {
			others[f.Severity]++
		}
	}
	failure := ""
	if len(stopping) > 0 {
		failure = some(stopping, 3) + ". Update " + p.File + ", commit it and push again."
	}
	var notes []string
	if len(findings) > len(stopping) {
		var counts []string
		for _, s := range severities {
			if others[s] > 0 {
				counts = append(counts, fmt.Sprintf("%d %s", others[s], s))
			}
		}
		notes = append(notes, fmt.Sprintf("Known vulnerabilities that don't stop a deploy: %s.", strings.Join(counts, ", ")))
	}
	if unpinned != "" {
		notes = append(notes, unpinned)
	}
	if age := c.now().Sub(report.DatabaseTime); age > staleDatabase {
		notes = append(notes, fmt.Sprintf("The vulnerability data is %d days old; tell your platform team.", int(age.Hours()/24)))
	}
	r := result(check, mode, failure, findings[:min(len(findings), maxFindings)])
	r.Message = strings.TrimSpace(strings.Join(append([]string{r.Message}, notes...), " "))
	return r
}

// LiveResult is the packages check of an app that is already live.
type LiveResult struct {
	Result  string // CheckPassed, CheckFailed or CheckNotRun
	Message string
	// Findings are only the ones that would stop a deploy in block mode.
	Findings []models.CheckFinding
}

// Live checks the packages of an app that is already live, whatever the
// policy's mode. CheckNotRun means that the app doesn't say which versions it
// installs; an error, that the check couldn't finish.
func (c *Checker) Live(ctx context.Context, p Packages) (LiveResult, error) {
	report := *c
	report.Policy.Dependencies = Report
	r := report.dependencies(ctx, p)
	if r.Result == models.CheckNotRun && p.Missing == "" && (len(p.Content) > 0 || len(p.Unpinned) == 0) {
		return LiveResult{}, errors.New(r.Message)
	}
	out := LiveResult{Result: r.Result, Message: r.Message}
	for _, f := range r.Findings {
		if stops(f) {
			out.Findings = append(out.Findings, f)
		}
	}
	return out, nil
}

func (c *Checker) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func describe(f models.CheckFinding) string {
	if f.Severity == severityMalicious {
		return fmt.Sprintf("%s %s is a known malicious package (%s): remove it, and replace any secrets on computers that installed it", f.Package, f.Version, f.Rule)
	}
	return fmt.Sprintf("%s %s has a critical vulnerability (%s): update to %s or later", f.Package, f.Version, f.Rule, f.Fixed)
}

// some joins the first n of list and counts the rest.
func some(list []string, n int) string {
	if len(list) <= n {
		return strings.Join(list, "; ")
	}
	return fmt.Sprintf("%s; and %d more", strings.Join(list[:n], "; "), len(list)-n)
}
