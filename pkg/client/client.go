// Package client is the Go client for the control plane's public API, used by
// the app2it CLI.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/app2it/app2it/pkg/models"
)

// Client calls the control plane API.
type Client struct {
	// BaseURL is the control plane origin, e.g. http://localhost:4000.
	BaseURL string
	// Token is the user's API token, sent as a bearer credential.
	Token string
	// HTTP defaults to an http.Client with a 30 second timeout.
	HTTP *http.Client
}

// Deploy queues a deployment of ref (a branch or full commit SHA) for the
// project. An empty ref deploys the tip of the project's default branch.
func (c *Client) Deploy(ctx context.Context, slug, ref string, noTraffic bool) (*models.Deployment, error) {
	body, err := json.Marshal(models.DeployRequest{Ref: ref, NoTraffic: noTraffic})
	if err != nil {
		return nil, err
	}
	var dep models.Deployment
	path := "/api/projects/" + url.PathEscape(slug) + "/deployments"
	if err := c.do(ctx, http.MethodPost, path, body, &dep); err != nil {
		return nil, err
	}
	return &dep, nil
}

// PublishOptions apply only to a page's first publication, except Public,
// which is refused for a page that needs sign-in.
type PublishOptions struct {
	Org    string // organization slug, or "" for the default
	Public bool   // anyone may open it
	Reason string // why, where the installation requires sign-in
}

// publishTimeout covers a slow upload and the server's checks.
const publishTimeout = 4 * time.Minute

// Publish uploads an HTML file as the page called name, creating the page if
// there is none.
func (c *Client) Publish(ctx context.Context, name string, html []byte, opts PublishOptions) (*models.PublishResponse, error) {
	query := url.Values{}
	if opts.Org != "" {
		query.Set("org", opts.Org)
	}
	if opts.Public {
		query.Set("public", "1")
		query.Set("reason", opts.Reason)
	}
	upload := *c
	if upload.HTTP == nil {
		upload.HTTP = &http.Client{Timeout: publishTimeout}
	}
	var resp models.PublishResponse
	if err := upload.doType(ctx, http.MethodPut, "/api/pages/"+url.PathEscape(name)+"?"+query.Encode(), "text/html; charset=utf-8", html, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// Rollback queues a release of an earlier deployment's bundle (id, or the
// previous release when empty) and pauses auto-deploy. With dryRun it only
// reports the target.
func (c *Client) Rollback(ctx context.Context, slug, id string, dryRun bool) (*models.RollbackResponse, error) {
	body, err := json.Marshal(models.RollbackRequest{DeploymentID: id, DryRun: dryRun})
	if err != nil {
		return nil, err
	}
	var resp models.RollbackResponse
	if err := c.do(ctx, http.MethodPost, "/api/projects/"+url.PathEscape(slug)+"/rollback", body, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// Promote moves live traffic to the release waiting at the next host.
func (c *Client) Promote(ctx context.Context, slug string) (*models.Deployment, error) {
	var dep models.Deployment
	if err := c.do(ctx, http.MethodPost, "/api/projects/"+url.PathEscape(slug)+"/promote", nil, &dep); err != nil {
		return nil, err
	}
	return &dep, nil
}

// SetVerifyFirst turns verify-before-switch on or off for the project.
func (c *Client) SetVerifyFirst(ctx context.Context, slug string, on bool) (*models.Project, error) {
	body, err := json.Marshal(map[string]bool{"verify_first": on})
	if err != nil {
		return nil, err
	}
	var p models.Project
	if err := c.do(ctx, http.MethodPatch, "/api/projects/"+url.PathEscape(slug), body, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// ListPreviews returns the project's branch previews.
func (c *Client) ListPreviews(ctx context.Context, slug string) ([]models.PreviewInfo, error) {
	var out []models.PreviewInfo
	if err := c.do(ctx, http.MethodGet, "/api/projects/"+url.PathEscape(slug)+"/previews", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// PreviewLink signs a link to a branch preview, or to the next host.
func (c *Client) PreviewLink(ctx context.Context, slug string, req models.PreviewLinkRequest) (*models.PreviewLink, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	var link models.PreviewLink
	if err := c.do(ctx, http.MethodPost, "/api/projects/"+url.PathEscape(slug)+"/previews/link", body, &link); err != nil {
		return nil, err
	}
	return &link, nil
}

// RemovePreview tears a branch's preview down.
func (c *Client) RemovePreview(ctx context.Context, slug, branch string) error {
	return c.do(ctx, http.MethodDelete, "/api/projects/"+url.PathEscape(slug)+"/previews?branch="+url.QueryEscape(branch), nil, nil)
}

// Jobs returns the project's scheduled jobs and recent runs (of job, or all).
func (c *Client) Jobs(ctx context.Context, slug, job string) (*models.JobsInfo, error) {
	var out models.JobsInfo
	if err := c.do(ctx, http.MethodGet, "/api/projects/"+url.PathEscape(slug)+"/jobs?job="+url.QueryEscape(job), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// LiveCheck returns the newest daily check of the live app's packages.
func (c *Client) LiveCheck(ctx context.Context, slug string) (*models.LiveCheckView, error) {
	var out models.LiveCheckView
	if err := c.do(ctx, http.MethodGet, "/api/projects/"+url.PathEscape(slug)+"/checks", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RunJob starts a job now.
func (c *Client) RunJob(ctx context.Context, slug, name string) (*models.JobRun, error) {
	var run models.JobRun
	if err := c.do(ctx, http.MethodPost, "/api/projects/"+url.PathEscape(slug)+"/jobs/"+url.PathEscape(name)+"/run", nil, &run); err != nil {
		return nil, err
	}
	return &run, nil
}

// Tasks returns the live release's tasks and recent runs by hand (of task, or
// all).
func (c *Client) Tasks(ctx context.Context, slug, task string) (*models.TasksInfo, error) {
	var out models.TasksInfo
	if err := c.do(ctx, http.MethodGet, "/api/projects/"+url.PathEscape(slug)+"/tasks?task="+url.QueryEscape(task), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RunTask starts a task on the live app, or on branch's preview.
func (c *Client) RunTask(ctx context.Context, slug, name, branch string) (*models.TaskRun, error) {
	body, err := json.Marshal(models.RunTaskRequest{Branch: branch})
	if err != nil {
		return nil, err
	}
	var run models.TaskRun
	if err := c.do(ctx, http.MethodPost, "/api/projects/"+url.PathEscape(slug)+"/tasks/"+url.PathEscape(name)+"/run", body, &run); err != nil {
		return nil, err
	}
	return &run, nil
}

// TaskRun returns one run, with the answer so far.
func (c *Client) TaskRun(ctx context.Context, slug, id string) (*models.TaskRun, error) {
	var run models.TaskRun
	if err := c.do(ctx, http.MethodGet, "/api/projects/"+url.PathEscape(slug)+"/task-runs/"+url.PathEscape(id), nil, &run); err != nil {
		return nil, err
	}
	return &run, nil
}

// CancelTaskRun ends the call of a run that was started by hand.
func (c *Client) CancelTaskRun(ctx context.Context, slug, id string) error {
	return c.do(ctx, http.MethodPost, "/api/projects/"+url.PathEscape(slug)+"/task-runs/"+url.PathEscape(id)+"/cancel", nil, nil)
}

// SetRootDir sets the repository subdirectory the project builds from
// ("" for the repository root).
func (c *Client) SetRootDir(ctx context.Context, slug, dir string) (*models.Project, error) {
	body, err := json.Marshal(map[string]string{"root_dir": dir})
	if err != nil {
		return nil, err
	}
	var p models.Project
	if err := c.do(ctx, http.MethodPatch, "/api/projects/"+url.PathEscape(slug), body, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// DeleteProject deletes a project (confirm must equal slug); its resources
// are removed in the background.
func (c *Client) DeleteProject(ctx context.Context, slug, confirm, reason string) (*models.Project, error) {
	body, err := json.Marshal(map[string]string{"reason": reason})
	if err != nil {
		return nil, err
	}
	var p models.Project
	path := "/api/projects/" + url.PathEscape(slug) + "?confirm=" + url.QueryEscape(confirm)
	if err := c.do(ctx, http.MethodDelete, path, body, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// ConnectGitHub makes repo ("owner/name") the project's source; empty
// disconnects it.
func (c *Client) ConnectGitHub(ctx context.Context, slug, repo string) (*models.Project, error) {
	method, body := http.MethodDelete, []byte(nil)
	if repo != "" {
		method = http.MethodPut
		var err error
		if body, err = json.Marshal(map[string]string{"repo": repo}); err != nil {
			return nil, err
		}
	}
	var p models.Project
	if err := c.do(ctx, method, "/api/projects/"+url.PathEscape(slug)+"/github", body, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// CreateProject registers a project owned by the authenticated user.
func (c *Client) CreateProject(ctx context.Context, req models.CreateProjectRequest) (*models.ProjectInfo, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	var info models.ProjectInfo
	if err := c.do(ctx, http.MethodPost, "/api/projects", body, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// ListTokens returns the caller's API tokens (without their secrets).
func (c *Client) ListTokens(ctx context.Context) ([]models.APIToken, error) {
	var tokens []models.APIToken
	if err := c.do(ctx, http.MethodGet, "/api/tokens", nil, &tokens); err != nil {
		return nil, err
	}
	return tokens, nil
}

// ListAllTokens returns every working token with its owner (admin only).
func (c *Client) ListAllTokens(ctx context.Context) ([]models.AdminToken, error) {
	var tokens []models.AdminToken
	if err := c.do(ctx, http.MethodGet, "/api/admin/tokens", nil, &tokens); err != nil {
		return nil, err
	}
	return tokens, nil
}

// RevokeAnyToken revokes one token of any user (admin only).
func (c *Client) RevokeAnyToken(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/api/admin/tokens/"+url.PathEscape(id), nil, nil)
}

// CreateToken issues a new API token for the caller; its plaintext is
// returned only once.
func (c *Client) CreateToken(ctx context.Context, name string) (*models.CreateTokenResponse, error) {
	return c.CreateScopedToken(ctx, models.CreateTokenRequest{Name: name})
}

// CreateScopedToken creates a token, optionally limited to projects and a
// role and expiring.
func (c *Client) CreateScopedToken(ctx context.Context, req models.CreateTokenRequest) (*models.CreateTokenResponse, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	var res models.CreateTokenResponse
	if err := c.do(ctx, http.MethodPost, "/api/tokens", body, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// RevokeToken deletes one of the caller's tokens.
func (c *Client) RevokeToken(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/api/tokens/"+url.PathEscape(id), nil, nil)
}

// GetProject returns the project's settings and git URL.
func (c *Client) GetProject(ctx context.Context, slug string) (*models.ProjectInfo, error) {
	var info models.ProjectInfo
	if err := c.do(ctx, http.MethodGet, "/api/projects/"+url.PathEscape(slug), nil, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// SetManualDeploy turns push-to-deploy off (true) or on (false).
func (c *Client) SetManualDeploy(ctx context.Context, slug string, manual bool) (*models.Project, error) {
	body, err := json.Marshal(map[string]bool{"manual_deploy": manual})
	if err != nil {
		return nil, err
	}
	var p models.Project
	if err := c.do(ctx, http.MethodPatch, "/api/projects/"+url.PathEscape(slug), body, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// ListDeployments returns the project's recent deployments, newest first,
// without build logs.
func (c *Client) ListDeployments(ctx context.Context, slug string) ([]*models.Deployment, error) {
	var deps []*models.Deployment
	if err := c.do(ctx, http.MethodGet, "/api/projects/"+url.PathEscape(slug)+"/deployments", nil, &deps); err != nil {
		return nil, err
	}
	return deps, nil
}

// GetDeployment returns one deployment, including its build log.
func (c *Client) GetDeployment(ctx context.Context, slug, id string) (*models.Deployment, error) {
	var d models.Deployment
	path := "/api/projects/" + url.PathEscape(slug) + "/deployments/" + url.PathEscape(id)
	if err := c.do(ctx, http.MethodGet, path, nil, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

// ListEnv returns the project's variables; secret values are withheld.
func (c *Client) ListEnv(ctx context.Context, slug string) ([]models.EnvVarView, error) {
	var vars []models.EnvVarView
	if err := c.do(ctx, http.MethodGet, "/api/projects/"+url.PathEscape(slug)+"/env", nil, &vars); err != nil {
		return nil, err
	}
	return vars, nil
}

// SetEnv creates or replaces variables and returns the full list.
func (c *Client) SetEnv(ctx context.Context, slug string, vars []models.EnvVarInput) ([]models.EnvVarView, error) {
	body, err := json.Marshal(vars)
	if err != nil {
		return nil, err
	}
	var out []models.EnvVarView
	if err := c.do(ctx, http.MethodPost, "/api/projects/"+url.PathEscape(slug)+"/env", body, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// UnsetEnv removes a variable.
func (c *Client) UnsetEnv(ctx context.Context, slug, key string) error {
	return c.do(ctx, http.MethodDelete, "/api/projects/"+url.PathEscape(slug)+"/env/"+url.PathEscape(key), nil, nil)
}

// CreateDatabase provisions the project's database, or returns the
// existing one.
func (c *Client) CreateDatabase(ctx context.Context, slug string) (*models.DatabaseInfo, error) {
	var info models.DatabaseInfo
	if err := c.do(ctx, http.MethodPost, "/api/projects/"+url.PathEscape(slug)+"/database", nil, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// GetDatabase describes the project's database; withURL includes the
// connection URL and password.
func (c *Client) GetDatabase(ctx context.Context, slug string, withURL bool) (*models.DatabaseInfo, error) {
	path := "/api/projects/" + url.PathEscape(slug) + "/database"
	if withURL {
		path += "?include=connection_url"
	} else {
		path += "?stats=true"
	}
	var info models.DatabaseInfo
	if err := c.do(ctx, http.MethodGet, path, nil, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// DestroyDatabase drops the project's database; confirm must equal slug.
func (c *Client) DestroyDatabase(ctx context.Context, slug, confirm string) error {
	path := "/api/projects/" + url.PathEscape(slug) + "/database?confirm=" + url.QueryEscape(confirm)
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}

// Me returns the authenticated user.
func (c *Client) Me(ctx context.Context) (*models.User, error) {
	var u models.User
	if err := c.do(ctx, http.MethodGet, "/api/me", nil, &u); err != nil {
		return nil, err
	}
	return &u, nil
}

// CreateUser creates a user (admin only) and returns their first token.
func (c *Client) CreateUser(ctx context.Context, req models.CreateUserRequest) (*models.CreateUserResponse, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	var res models.CreateUserResponse
	if err := c.do(ctx, http.MethodPost, "/api/admin/users", body, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// HTTPError is a non-2xx control-plane response. Error returns the API's
// message, so callers that only print errors are unchanged.
type HTTPError struct {
	Status  int
	Message string
	// BaseURL is the instance that answered.
	BaseURL string
}

func (e *HTTPError) Error() string { return e.Message }

func (c *Client) do(ctx context.Context, method, path string, body []byte, out any) error {
	return c.doType(ctx, method, path, "application/json", body, out)
}

func (c *Client) doType(ctx context.Context, method, path, contentType string, body []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(c.BaseURL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", contentType)
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("reach control plane: %w", err)
	}
	defer resp.Body.Close()

	const maxResponseBytes = 8 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if len(data) > maxResponseBytes {
		return fmt.Errorf("control plane response exceeds size limit")
	}
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var apiErr struct {
			Error string `json:"error"`
		}
		msg := fmt.Sprintf("control plane returned %s", resp.Status)
		if json.Unmarshal(data, &apiErr) == nil && apiErr.Error != "" {
			msg = apiErr.Error
		}
		return &HTTPError{Status: resp.StatusCode, Message: msg, BaseURL: c.BaseURL}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

// DeviceStart begins a CLI single sign-on (no token needed).
func (c *Client) DeviceStart(ctx context.Context, clientName string) (*models.DeviceStartResponse, error) {
	body, err := json.Marshal(models.DeviceStartRequest{ClientName: clientName})
	if err != nil {
		return nil, err
	}
	var res models.DeviceStartResponse
	if err := c.do(ctx, http.MethodPost, "/auth/device", body, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// Device-flow polling errors (RFC 8628), returned by DeviceToken.
var (
	ErrAuthorizationPending = errors.New("authorization_pending")
	ErrAccessDenied         = errors.New("access_denied")
	ErrExpiredToken         = errors.New("expired_token")
)

// DeviceToken polls once for the token of an approved device sign-in.
func (c *Client) DeviceToken(ctx context.Context, deviceCode string) (*models.DeviceTokenResponse, error) {
	body, err := json.Marshal(models.DeviceTokenRequest{DeviceCode: deviceCode})
	if err != nil {
		return nil, err
	}
	var res models.DeviceTokenResponse
	err = c.do(ctx, http.MethodPost, "/auth/device/token", body, &res)
	if err != nil {
		for _, known := range []error{ErrAuthorizationPending, ErrAccessDenied, ErrExpiredToken} {
			if err.Error() == known.Error() {
				return nil, known
			}
		}
		return nil, err
	}
	return &res, nil
}
