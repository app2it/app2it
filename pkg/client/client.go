// Package client is the Go client for the control plane's public API, used by
// the appit CLI.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/appit-platform/appit/pkg/models"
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
func (c *Client) Deploy(ctx context.Context, slug, ref string) (*models.Deployment, error) {
	body, err := json.Marshal(models.DeployRequest{Ref: ref})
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

// CreateToken issues a new API token for the caller; its plaintext is
// returned only once.
func (c *Client) CreateToken(ctx context.Context, name string) (*models.CreateTokenResponse, error) {
	body, err := json.Marshal(models.CreateTokenRequest{Name: name})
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

func (c *Client) do(ctx context.Context, method, path string, body []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(c.BaseURL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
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
		if json.Unmarshal(data, &apiErr) == nil && apiErr.Error != "" {
			return fmt.Errorf("%s", apiErr.Error)
		}
		return fmt.Errorf("control plane returned %s", resp.Status)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}
