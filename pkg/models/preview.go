package models

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"
)

// MaxPreviews is how many branch previews a project can have at once: Web
// Functions allow 10 endpoints per function (verified Oct 19), and production
// and next use two.
const MaxPreviews = 8

// NextLabel is the private host of a project's release awaiting promote.
func NextLabel(slug string) string { return slug + "--next" }

// PreviewEndpoint names the Web Function endpoint serving branch.
func PreviewEndpoint(branch string) string {
	return "pv-" + branchHash(branch)[:10]
}

// PreviewLabel returns the DNS label for a branch preview of slug:
// <slug>--<branch> with the branch reduced to [a-z0-9-]. With unique set, or
// when the label would be too long or would clash with the next host, a
// 6-hex suffix derived from the branch name is added. Callers retry with
// unique when the plain label is taken.
func PreviewLabel(slug, branch string, unique bool) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(branch) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	name := strings.TrimRight(b.String(), "-")
	if name == "" || name == "next" {
		unique = true
	}
	label := slug + "--" + name
	if !unique && len(label) <= 63 {
		return label
	}
	suffix := branchHash(branch)[:6]
	if name == "" {
		return trimLabel(slug+"--", 63-len(suffix)) + suffix
	}
	return trimLabel(label, 63-len(suffix)-1) + "-" + suffix
}

// trimLabel cuts s to at most n bytes without leaving a trailing hyphen.
func trimLabel(s string, n int) string {
	if len(s) > n {
		s = s[:n]
	}
	if !strings.HasSuffix(s, "--") {
		s = strings.TrimRight(s, "-")
	}
	return s
}

func branchHash(branch string) string {
	sum := sha256.Sum256([]byte(branch))
	return hex.EncodeToString(sum[:])
}

// PreviewInfo is a preview as the API lists it.
type PreviewInfo struct {
	*Preview
	Host string `json:"host"` // https://<label>.<domain>; needs a signed link
}

// PreviewLinkRequest is the body of POST /api/projects/{slug}/previews/link.
// Next selects the release awaiting promote instead of a branch.
type PreviewLinkRequest struct {
	Branch     string `json:"branch,omitempty"`
	Next       bool   `json:"next,omitempty"`
	Path       string `json:"path,omitempty"`
	TTLSeconds int64  `json:"ttl_seconds,omitempty"`
}

// PreviewLink is a signed link to a private host.
type PreviewLink struct {
	URL     string    `json:"url"`
	Expires time.Time `json:"expires"`
}

// MirrorRequest asks the git server to copy one branch of a connected GitHub
// repository into the project's repository (D59). Token is a short-lived
// GitHub installation token; it is used once and never logged or stored.
type MirrorRequest struct {
	URL     string `json:"url"`
	Token   string `json:"token,omitempty"`
	Branch  string `json:"branch"`
	SHA     string `json:"sha,omitempty"`
	Deleted bool   `json:"deleted,omitempty"`
}
