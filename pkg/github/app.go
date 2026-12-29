// Package github connects projects to repositories through a GitHub App
// : webhooks deliver pushes, and app2it reports commit
// statuses and comments preview hosts on pull requests. Only the standard
// library is used: the App authenticates with an RS256 JWT, exchanged for
// short-lived installation tokens.
package github

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultAPI is github.com's REST API. GitHub Enterprise Server uses
// https://<host>/api/v3.
const DefaultAPI = "https://api.github.com"

// App is a GitHub App's identity and client.
type App struct {
	ID      int64
	Key     *rsa.PrivateKey
	BaseURL string // default DefaultAPI
	HTTP    *http.Client

	mu     sync.Mutex
	tokens map[int64]cachedToken
}

type cachedToken struct {
	token   string
	expires time.Time
}

// ErrNotInstalled means the App is not installed on the repository.
var ErrNotInstalled = errors.New("the app2it GitHub App is not installed on this repository")

// NewApp parses a PEM private key (PKCS#1 or PKCS#8), or the same PEM
// base64-encoded as host configuration stores it, for App id.
func NewApp(id int64, pemKey []byte, baseURL string) (*App, error) {
	if !bytes.Contains(pemKey, []byte("-----BEGIN")) {
		if decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(pemKey))); err == nil {
			pemKey = decoded
		}
	}
	block, _ := pem.Decode(pemKey)
	if id <= 0 || block == nil {
		return nil, errors.New("GitHub App needs an ID and a PEM private key")
	}
	var key *rsa.PrivateKey
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		key = k
	} else if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		rk, ok := k.(*rsa.PrivateKey)
		if !ok {
			return nil, errors.New("GitHub App key must be RSA")
		}
		key = rk
	} else {
		return nil, fmt.Errorf("parse GitHub App key: %w", err)
	}
	return &App{ID: id, Key: key, BaseURL: baseURL}, nil
}

// jwt signs a 9-minute App token, backdated a minute for clock drift.
func (a *App) jwt(now time.Time) (string, error) {
	enc := base64.RawURLEncoding
	header := enc.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, err := json.Marshal(map[string]any{"iat": now.Add(-time.Minute).Unix(), "exp": now.Add(9 * time.Minute).Unix(), "iss": strconv.FormatInt(a.ID, 10)})
	if err != nil {
		return "", err
	}
	signing := header + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, a.Key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signing + "." + enc.EncodeToString(sig), nil
}

// Installation returns the App's installation ID for "owner/repo".
func (a *App) Installation(ctx context.Context, repo string) (int64, error) {
	if !validRepo(repo) {
		return 0, fmt.Errorf("invalid repository %q; use owner/name", repo)
	}
	jwt, err := a.jwt(time.Now())
	if err != nil {
		return 0, err
	}
	var out struct {
		ID int64 `json:"id"`
	}
	err = a.call(ctx, "Bearer "+jwt, http.MethodGet, "/repos/"+repo+"/installation", nil, &out)
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
		return 0, ErrNotInstalled
	}
	return out.ID, err
}

// Token returns an installation access token, cached until five minutes
// before it expires.
func (a *App) Token(ctx context.Context, installation int64) (string, error) {
	a.mu.Lock()
	if t, ok := a.tokens[installation]; ok && time.Until(t.expires) > 5*time.Minute {
		a.mu.Unlock()
		return t.token, nil
	}
	a.mu.Unlock()
	jwt, err := a.jwt(time.Now())
	if err != nil {
		return "", err
	}
	var out struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := a.call(ctx, "Bearer "+jwt, http.MethodPost, fmt.Sprintf("/app/installations/%d/access_tokens", installation), nil, &out); err != nil {
		return "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.tokens == nil {
		a.tokens = map[int64]cachedToken{}
	}
	a.tokens[installation] = cachedToken{out.Token, out.ExpiresAt}
	return out.Token, nil
}

// ErrNoFile means the repository's default branch has no such file.
var ErrNoFile = errors.New("no such file on the repository's default branch")

// File reads a file of at most 1 MB from repo's default branch.
func (a *App) File(ctx context.Context, installation int64, repo, path string) ([]byte, error) {
	if !validRepo(repo) {
		return nil, fmt.Errorf("invalid repository %q; use owner/name", repo)
	}
	parts := strings.Split(path, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	var out struct {
		Encoding string `json:"encoding"`
		Content  []byte `json:"content"` // base64 with line breaks, which encoding/json accepts
	}
	err := a.installationCall(ctx, installation, http.MethodGet, "/repos/"+repo+"/contents/"+strings.Join(parts, "/"), nil, &out)
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
		return nil, ErrNoFile
	}
	if err != nil {
		return nil, err
	}
	if out.Encoding != "base64" {
		return nil, fmt.Errorf("read %s: not a file of at most 1 MB", path)
	}
	return out.Content, nil
}

// Status states GitHub accepts for commit statuses.
const (
	StatePending = "pending"
	StateSuccess = "success"
	StateFailure = "failure"
	StateError   = "error"
)

// SetStatus records a commit status. GitHub keeps the latest per context.
func (a *App) SetStatus(ctx context.Context, installation int64, repo, sha, state, statusContext, description, targetURL string) error {
	if len(description) > 140 {
		description = description[:137] + "..."
	}
	body := map[string]string{"state": state, "context": statusContext, "description": description}
	if targetURL != "" {
		body["target_url"] = targetURL
	}
	return a.installationCall(ctx, installation, http.MethodPost, "/repos/"+repo+"/statuses/"+sha, body, nil)
}

// OpenPullRequests returns the numbers of open pull requests from branch of
// repo itself (forks never get previews: their pushes do not reach app2it).
func (a *App) OpenPullRequests(ctx context.Context, installation int64, repo, branch string) ([]int, error) {
	owner, _, _ := strings.Cut(repo, "/")
	var prs []struct {
		Number int `json:"number"`
	}
	q := url.Values{"state": {"open"}, "head": {owner + ":" + branch}}
	if err := a.installationCall(ctx, installation, http.MethodGet, "/repos/"+repo+"/pulls?"+q.Encode(), nil, &prs); err != nil {
		return nil, err
	}
	out := make([]int, 0, len(prs))
	for _, pr := range prs {
		out = append(out, pr.Number)
	}
	return out, nil
}

// UpsertComment keeps one comment per pull request containing marker,
// creating it or replacing its body.
func (a *App) UpsertComment(ctx context.Context, installation int64, repo string, pr int, marker, body string) error {
	var comments []struct {
		ID   int64  `json:"id"`
		Body string `json:"body"`
	}
	path := fmt.Sprintf("/repos/%s/issues/%d/comments?per_page=100", repo, pr)
	if err := a.installationCall(ctx, installation, http.MethodGet, path, nil, &comments); err != nil {
		return err
	}
	body = marker + "\n" + body
	for _, c := range comments {
		if strings.Contains(c.Body, marker) {
			if c.Body == body {
				return nil
			}
			return a.installationCall(ctx, installation, http.MethodPatch, fmt.Sprintf("/repos/%s/issues/comments/%d", repo, c.ID), map[string]string{"body": body}, nil)
		}
	}
	return a.installationCall(ctx, installation, http.MethodPost, fmt.Sprintf("/repos/%s/issues/%d/comments", repo, pr), map[string]string{"body": body}, nil)
}

func (a *App) installationCall(ctx context.Context, installation int64, method, path string, in, out any) error {
	token, err := a.Token(ctx, installation)
	if err != nil {
		return fmt.Errorf("installation token: %w", err)
	}
	return a.call(ctx, "token "+token, method, path, in, out)
}

// APIError is a non-2xx GitHub response.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string { return fmt.Sprintf("GitHub API %d: %s", e.Status, e.Message) }

func (a *App) call(ctx context.Context, auth, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	base := a.BaseURL
	if base == "" {
		base = DefaultAPI
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(base, "/")+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := a.HTTP
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("GitHub API %s %s: %w", method, strings.SplitN(path, "?", 2)[0], err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(data, &e)
		return &APIError{Status: resp.StatusCode, Message: e.Message}
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

// validRepo accepts "owner/name" with GitHub's allowed characters.
func validRepo(repo string) bool {
	owner, name, ok := strings.Cut(repo, "/")
	return ok && validPart(owner) && validPart(name) && name != "." && name != ".."
}

func validPart(s string) bool {
	if s == "" || len(s) > 100 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return true
}

// ValidRepo reports whether repo is an "owner/name" GitHub repository.
func ValidRepo(repo string) bool { return validRepo(repo) }
