// Package checks runs the deploy checks: a secrets scan of
// the source, known problems in its packages, required sign-in and an active owner. They run before any of the
// app's own code, and each is off, report or block for the whole installation.
package checks

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

// Mode is how one check is enforced.
type Mode string

const (
	Off    Mode = "off"
	Report Mode = "report"
	Block  Mode = "block"
)

// ParseMode reads a setting. An empty value is Report, so that upgrading an
// installation never starts blocking its deploys.
func ParseMode(s string) (Mode, error) {
	switch Mode(s) {
	case "":
		return Report, nil
	case Off, Report, Block:
		return Mode(s), nil
	}
	return "", fmt.Errorf("unknown check mode %q (want off, report or block)", s)
}

// Policy is the installation's setting for each check.
type Policy struct {
	Secrets      Mode
	Dependencies Mode
	SignIn       Mode
	Owner        Mode
}

// Scanner looks for secrets in a directory. Findings hold no secret values.
type Scanner interface {
	Scan(ctx context.Context, dir string) ([]models.CheckFinding, error)
}

// Store is what the checks read.
type Store interface {
	GetUserByID(ctx context.Context, id string) (*models.User, error)
	GetOrgByID(ctx context.Context, id string) (*models.Organization, error)
	GetAppAuthPolicy(ctx context.Context, projectID string) (*models.AppAuthPolicy, error)
}

// Checker runs the checks.
type Checker struct {
	Policy   Policy
	Scanner  Scanner
	Packages PackageScanner
	Store    Store
	// Now overrides the clock, for tests.
	Now func() time.Time
}

// Outcome is a set of results.
type Outcome struct {
	Results []models.CheckResult
}

// Blocked reports whether any result stops the deployment.
func (o Outcome) Blocked() bool {
	for _, r := range o.Results {
		if r.Result == models.CheckBlocked {
			return true
		}
	}
	return false
}

// Summary is the one-line reason a deployment was blocked.
func (o Outcome) Summary() string {
	var names []string
	for _, r := range o.Results {
		if r.Result == models.CheckBlocked {
			names = append(names, r.Check)
		}
	}
	return "deploy checks failed: " + strings.Join(names, ", ")
}

// Lines are the build log lines for the results, one per check.
func (o Outcome) Lines() []string {
	lines := make([]string, 0, len(o.Results))
	for _, r := range o.Results {
		switch r.Result {
		case models.CheckPassed:
			line := "# check passed: " + r.Check
			if r.Message != "" {
				line += ": " + r.Message
			}
			lines = append(lines, line)
		case models.CheckBlocked:
			lines = append(lines, fmt.Sprintf("# check failed: %s: %s", r.Check, r.Message))
		case models.CheckFailed:
			lines = append(lines, fmt.Sprintf("# check warning (not blocking): %s: %s", r.Check, r.Message))
		case models.CheckNotRun:
			lines = append(lines, fmt.Sprintf("# check not run: %s: %s", r.Check, r.Message))
		}
	}
	return lines
}

// Run runs every check for a build, with dir holding the commit's files and
// packages what the app installs. Nil packages skips that check, for a source
// the build is about to refuse anyway.
// Each one reports, so that one failure does not hide another.
func (c *Checker) Run(ctx context.Context, p *models.Project, d *models.Deployment, dir string, packages *Packages) Outcome {
	var o Outcome
	if c.Policy.Secrets != Off {
		o.Results = append(o.Results, c.secrets(ctx, dir))
	}
	if c.Policy.Dependencies != Off && packages != nil {
		o.Results = append(o.Results, c.dependencies(ctx, *packages))
	}
	return c.metadata(ctx, p, d, o)
}

// Secrets runs only the secrets check, for a page: one file, whose project may
// not exist yet.
func (c *Checker) Secrets(ctx context.Context, dir string) Outcome {
	if c.Policy.Secrets == Off {
		return Outcome{}
	}
	r := c.secrets(ctx, dir)
	if len(r.Findings) > 0 {
		r.Message = found(r.Findings) + ". Remove it from the page, rotate it if it was ever shared, and publish again."
	}
	return Outcome{Results: []models.CheckResult{r}}
}

// found describes secrets without their values.
func found(findings []models.CheckFinding) string {
	first := findings[0]
	msg := fmt.Sprintf("possible secret at %s:%d (rule %s)", first.File, first.Line, first.Rule)
	if len(findings) > 1 {
		msg += fmt.Sprintf(" and %d more", len(findings)-1)
	}
	return msg
}

// RunMetadata runs the checks that need no source, for a deployment that
// reuses an existing bundle. A promotion must not get past the sign-in check
// that a direct live deploy would meet.
func (c *Checker) RunMetadata(ctx context.Context, p *models.Project, d *models.Deployment) Outcome {
	return c.metadata(ctx, p, d, Outcome{})
}

func (c *Checker) metadata(ctx context.Context, p *models.Project, d *models.Deployment, o Outcome) Outcome {
	// Previews and next hosts already need a share link or sign-in.
	if c.Policy.SignIn != Off && d.Live() {
		o.Results = append(o.Results, c.signIn(ctx, p))
	}
	if c.Policy.Owner != Off {
		o.Results = append(o.Results, c.owner(ctx, p))
	}
	return o
}

func result(check string, mode Mode, failure string, findings []models.CheckFinding) models.CheckResult {
	r := models.CheckResult{Check: check, Message: failure, Findings: findings}
	switch {
	case failure == "":
		r.Result = models.CheckPassed
	case mode == Block:
		r.Result = models.CheckBlocked
	default:
		r.Result = models.CheckFailed
	}
	return r
}

// notEvaluated records a check that could not run. In block mode that stops
// the deployment: an unavailable scanner must not read as a pass.
func notEvaluated(check string, mode Mode, msg string) models.CheckResult {
	if mode == Block {
		return models.CheckResult{Check: check, Result: models.CheckBlocked, Message: msg}
	}
	return models.CheckResult{Check: check, Result: models.CheckNotRun, Message: msg}
}

func (c *Checker) secrets(ctx context.Context, dir string) models.CheckResult {
	if c.Scanner == nil {
		return notEvaluated(models.CheckSecrets, c.Policy.Secrets, "the secrets scanner is not available; ask your platform team")
	}
	findings, err := c.Scanner.Scan(ctx, dir)
	if err != nil {
		// The error may quote scanner output, so it goes no further than this.
		return notEvaluated(models.CheckSecrets, c.Policy.Secrets, "the secrets scan did not finish; try again or ask your platform team")
	}
	if len(findings) == 0 {
		return result(models.CheckSecrets, c.Policy.Secrets, "", nil)
	}
	msg := found(findings) + ". Remove it from the code, set it with app2it env set --secret, rotate it if it was ever shared, and push again."
	return result(models.CheckSecrets, c.Policy.Secrets, msg, findings)
}

func (c *Checker) signIn(ctx context.Context, p *models.Project) models.CheckResult {
	if p.PublicAllowed {
		return result(models.CheckSignIn, c.Policy.SignIn, "", nil)
	}
	policy, err := c.Store.GetAppAuthPolicy(ctx, p.ID)
	if err != nil {
		return notEvaluated(models.CheckSignIn, c.Policy.SignIn, "could not read the project's sign-in setting; try again")
	}
	if policy.Protected {
		return result(models.CheckSignIn, c.Policy.SignIn, "", nil)
	}
	return result(models.CheckSignIn, c.Policy.SignIn,
		"this app has no sign-in. Turn it on with app2it protect on, or ask a platform admin to allow it to be public.", nil)
}

func (c *Checker) owner(ctx context.Context, p *models.Project) models.CheckResult {
	const fix = "Ask a platform admin to assign it an owner."
	if p.OrgID != "" {
		_, err := c.Store.GetOrgByID(ctx, p.OrgID)
		if err == nil {
			return result(models.CheckOwner, c.Policy.Owner, "", nil)
		}
		if !errors.Is(err, store.ErrNotFound) {
			return notEvaluated(models.CheckOwner, c.Policy.Owner, "could not read the project's owner; try again")
		}
	}
	if p.OwnerID == "" {
		return result(models.CheckOwner, c.Policy.Owner, "this project has no owner. "+fix, nil)
	}
	u, err := c.Store.GetUserByID(ctx, p.OwnerID)
	if errors.Is(err, store.ErrNotFound) {
		return result(models.CheckOwner, c.Policy.Owner, "this project's owner no longer exists. "+fix, nil)
	}
	if err != nil {
		return notEvaluated(models.CheckOwner, c.Policy.Owner, "could not read the project's owner; try again")
	}
	if u.DisabledAt != nil || u.DeletedAt != nil {
		return result(models.CheckOwner, c.Policy.Owner, "this project's owner is no longer active. "+fix, nil)
	}
	return result(models.CheckOwner, c.Policy.Owner, "", nil)
}
