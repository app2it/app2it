package models

import "time"

// LiveRelease is what serves a project's public URL.
type LiveRelease struct {
	ProjectID    string
	Slug         string
	RootDir      string
	DeploymentID string
	CommitSHA    string
}

// LiveFinding is a serious problem in a package of a live app. FoundAt is when
// a daily check first saw it, whichever release was live then.
type LiveFinding struct {
	CheckFinding
	FoundAt time.Time `json:"found_at"`
}

// SameProblem reports whether two findings are one problem to the people who
// fix it: the same advisory for the same package, whatever its version.
func (f LiveFinding) SameProblem(o LiveFinding) bool {
	return f.Package == o.Package && f.Rule == o.Rule
}

// LiveCheck is the newest daily dependency check of a project's live app.
type LiveCheck struct {
	ProjectID string
	CreatedAt time.Time // the first attempt

	TriedAt           time.Time
	TriedDeploymentID string
	Problem           string // why the last attempt gave no result

	// The last result, about DeploymentID. CheckedAt is nil before there is
	// one. Findings are kept while a lockfile is missing, but say nothing then.
	CheckedAt    *time.Time
	DeploymentID string
	CommitSHA    string
	Result       string // CheckPassed, CheckFailed or CheckNotRun
	Message      string
	Findings     []LiveFinding
}

// Statuses of a LiveCheckView, besides CheckPassed, CheckFailed and CheckNotRun.
const (
	LiveCheckOff     = "off"      // the installation doesn't check packages
	LiveCheckNotLive = "not_live" // nothing is live
	LiveCheckWaiting = "waiting"  // no result about the live release yet
)

// LiveCheckOverdue is how long an app goes without a result before people are told.
const LiveCheckOverdue = 3 * 24 * time.Hour

// LiveCheckView is what people see of a LiveCheck
// (GET /api/projects/{slug}/checks).
type LiveCheckView struct {
	Status       string        `json:"status"`
	DeploymentID string        `json:"deployment_id,omitempty"`
	CommitSHA    string        `json:"commit_sha,omitempty"`
	CheckedAt    *time.Time    `json:"checked_at,omitempty"`
	Message      string        `json:"message,omitempty"`
	Findings     []LiveFinding `json:"findings,omitempty"`
	// OverdueSince is set when there has been no result for LiveCheckOverdue.
	OverdueSince *time.Time `json:"overdue_since,omitempty"`
}

// ViewLiveCheck describes check, which may be nil, for a project whose live
// deployment is live. A result about another release says nothing about this one.
func ViewLiveCheck(check *LiveCheck, live string, now time.Time) LiveCheckView {
	if live == "" {
		return LiveCheckView{Status: LiveCheckNotLive}
	}
	if check == nil {
		return LiveCheckView{Status: LiveCheckWaiting, DeploymentID: live}
	}
	v := LiveCheckView{Status: LiveCheckWaiting, DeploymentID: live}
	since := check.CreatedAt
	if check.CheckedAt != nil {
		since = *check.CheckedAt
		if check.DeploymentID == live {
			v = LiveCheckView{Status: check.Result, DeploymentID: live, CommitSHA: check.CommitSHA, CheckedAt: check.CheckedAt, Message: check.Message}
			if check.Result == CheckFailed {
				v.Findings = check.Findings
			}
		}
	}
	if v.Status == LiveCheckWaiting && check.TriedDeploymentID == live {
		v.Message = check.Problem
	}
	if now.Sub(since) > LiveCheckOverdue {
		v.OverdueSince = &since
	}
	return v
}
