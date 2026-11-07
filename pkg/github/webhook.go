package github

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
)

// VerifySignature checks GitHub's X-Hub-Signature-256 header for body.
func VerifySignature(secret, body []byte, header string) bool {
	sig, ok := strings.CutPrefix(header, "sha256=")
	if !ok || len(secret) == 0 {
		return false
	}
	got, err := hex.DecodeString(sig)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	return hmac.Equal(got, mac.Sum(nil))
}

// Push is the part of a push webhook app2it uses.
type Push struct {
	Repo    string // owner/name
	Branch  string // "" for tags
	SHA     string // the new head; "" when Deleted
	Deleted bool
	Pusher  string // GitHub login of the sender
	Clone   string // HTTPS clone URL
	Install int64
}

// ParsePush reads a push webhook body. Tag pushes return a Push with no Branch.
func ParsePush(body []byte) (*Push, error) {
	var ev struct {
		Ref        string `json:"ref"`
		After      string `json:"after"`
		Deleted    bool   `json:"deleted"`
		Repository struct {
			FullName string `json:"full_name"`
			CloneURL string `json:"clone_url"`
		} `json:"repository"`
		Sender struct {
			Login string `json:"login"`
		} `json:"sender"`
		Installation struct {
			ID int64 `json:"id"`
		} `json:"installation"`
	}
	if err := json.Unmarshal(body, &ev); err != nil {
		return nil, err
	}
	if !validRepo(ev.Repository.FullName) {
		return nil, errors.New("push webhook without a valid repository")
	}
	p := &Push{Repo: ev.Repository.FullName, Deleted: ev.Deleted, Pusher: ev.Sender.Login, Clone: ev.Repository.CloneURL, Install: ev.Installation.ID}
	if branch, ok := strings.CutPrefix(ev.Ref, "refs/heads/"); ok {
		p.Branch = branch
	}
	if !p.Deleted {
		p.SHA = ev.After
	}
	return p, nil
}

// PullRequest is the part of a pull_request webhook app2it uses.
type PullRequest struct {
	Action   string
	Repo     string
	Number   int
	Branch   string // head branch
	HeadRepo string // owner/name of the head; differs from Repo for forks
	Install  int64
}

// ParsePullRequest reads a pull_request webhook body.
func ParsePullRequest(body []byte) (*PullRequest, error) {
	var ev struct {
		Action      string `json:"action"`
		Number      int    `json:"number"`
		PullRequest struct {
			Head struct {
				Ref  string `json:"ref"`
				Repo struct {
					FullName string `json:"full_name"`
				} `json:"repo"`
			} `json:"head"`
		} `json:"pull_request"`
		Repository struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
		Installation struct {
			ID int64 `json:"id"`
		} `json:"installation"`
	}
	if err := json.Unmarshal(body, &ev); err != nil {
		return nil, err
	}
	if !validRepo(ev.Repository.FullName) {
		return nil, errors.New("pull_request webhook without a valid repository")
	}
	return &PullRequest{Action: ev.Action, Repo: ev.Repository.FullName, Number: ev.Number, Branch: ev.PullRequest.Head.Ref,
		HeadRepo: ev.PullRequest.Head.Repo.FullName, Install: ev.Installation.ID}, nil
}
