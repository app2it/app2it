package models

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Outage says that an app was taken out of service, and why.
type Outage struct {
	Reason string    `json:"reason"`
	Since  time.Time `json:"since"`
	By     string    `json:"by"` // user ID
	// BackAt is when a maintenance is expected to end. It doesn't end it.
	BackAt *time.Time `json:"back_at,omitempty"`
	// ByAdmin marks an app that a platform administrator disabled. Only one
	// can enable it again.
	ByAdmin bool `json:"by_admin,omitempty"`
}

// OutageRequest is the body of POST /api/projects/{slug}/maintenance and
// /disable.
type OutageRequest struct {
	Reason string     `json:"reason"`
	BackAt *time.Time `json:"back_at,omitempty"`
}

const (
	maxOutageReason = 200
	// The reason travels in the app's route, and a route holds 1 KB in all.
	maxEncodedReason = 600
)

// CleanOutageReason checks a reason and puts it on one line.
func CleanOutageReason(reason string) (string, error) {
	reason = strings.Join(strings.Fields(reason), " ")
	switch {
	case reason == "":
		return "", errors.New("give a reason")
	case !utf8.ValidString(reason) || strings.ContainsFunc(reason, unicode.IsControl):
		return "", errors.New("the reason has characters that can't be shown")
	case utf8.RuneCountInString(reason) > maxOutageReason:
		return "", fmt.Errorf("keep the reason under %d characters", maxOutageReason)
	case len(url.QueryEscape(reason)) > maxEncodedReason:
		return "", errors.New("the reason is too long; use a shorter one")
	}
	return reason, nil
}
