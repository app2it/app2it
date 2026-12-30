package client

import (
	"context"
	"net/http"

	"github.com/app2it/app2it/pkg/models"
)

// App sign-in. Shapes mirror pkg/api's AppAuthInfo
// and AppGrantInfo.

type AppGrant struct {
	models.AppGrant
	Name string `json:"name"`
}

type AppAuth struct {
	Protected bool       `json:"protected"`
	Available bool       `json:"available"`
	Grants    []AppGrant `json:"grants"`
	// PublicRequest is a request to make the app public that no platform
	// admin has answered.
	PublicRequest string `json:"public_request"`
}

// AppGrantRequest names a team slug or a user email/ID; Role defaults to
// "user" on the server.
type AppGrantRequest struct {
	Team string `json:"team,omitempty"`
	User string `json:"user,omitempty"`
	Role string `json:"role,omitempty"`
}

func appAuthPath(slug string) string { return "/api/projects/" + esc(slug) + "/app-auth" }

func (c *Client) GetAppAuth(ctx context.Context, slug string) (*AppAuth, error) {
	var out AppAuth
	return &out, c.send(ctx, http.MethodGet, appAuthPath(slug), nil, &out)
}

// SetAppProtection turns app sign-in on or off. A reason for turning it off
// asks for permission where sign-in is required.
func (c *Client) SetAppProtection(ctx context.Context, slug string, enabled bool, reason string) (*AppAuth, error) {
	var out AppAuth
	body := struct {
		Enabled bool   `json:"enabled"`
		Reason  string `json:"reason,omitempty"`
	}{enabled, reason}
	return &out, c.send(ctx, http.MethodPut, appAuthPath(slug), body, &out)
}

// SetAppGrant adds (add=true) or removes a grant and returns the policy.
func (c *Client) SetAppGrant(ctx context.Context, slug string, g AppGrantRequest, add bool) (*AppAuth, error) {
	method := http.MethodDelete
	if add {
		method = http.MethodPost
	}
	var out AppAuth
	return &out, c.send(ctx, method, appAuthPath(slug)+"/grants", g, &out)
}
