package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"

	"github.com/app2it/app2it/pkg/models"
)

// Admin calls (platform admins only). A user is named by
// email address or ID.

func (c *Client) post(ctx context.Context, path string, in, out any) error {
	body := []byte("{}")
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return err
		}
	}
	return c.do(ctx, http.MethodPost, path, body, out)
}

func userPath(user string) string { return "/api/admin/users/" + url.PathEscape(user) }

// ListUsers returns users oldest first; deleted ones only with includeDeleted.
func (c *Client) ListUsers(ctx context.Context, includeDeleted bool) ([]models.UserSummary, error) {
	path := "/api/admin/users"
	if includeDeleted {
		path += "?all=1"
	}
	var users []models.UserSummary
	if err := c.do(ctx, http.MethodGet, path, nil, &users); err != nil {
		return nil, err
	}
	return users, nil
}

func (c *Client) GetUser(ctx context.Context, user string) (*models.UserSummary, error) {
	var u models.UserSummary
	if err := c.do(ctx, http.MethodGet, userPath(user), nil, &u); err != nil {
		return nil, err
	}
	return &u, nil
}

// SetUserDisabled disables (or enables) a user's API and Git access.
func (c *Client) SetUserDisabled(ctx context.Context, user string, disabled bool) (*models.UserSummary, error) {
	action := "/enable"
	if disabled {
		action = "/disable"
	}
	var u models.UserSummary
	if err := c.post(ctx, userPath(user)+action, nil, &u); err != nil {
		return nil, err
	}
	return &u, nil
}

// DeleteUser soft-deletes a user, recording reason.
func (c *Client) DeleteUser(ctx context.Context, user, reason string) (*models.UserSummary, error) {
	var u models.UserSummary
	if err := c.post(ctx, userPath(user)+"/delete", models.DeleteUserRequest{Reason: reason}, &u); err != nil {
		return nil, err
	}
	return &u, nil
}

// EraseUser clears a deleted user's personal data. confirm is their email address.
func (c *Client) EraseUser(ctx context.Context, user, confirm string) (*models.UserSummary, error) {
	var u models.UserSummary
	if err := c.post(ctx, userPath(user)+"/erase", models.EraseUserRequest{Confirm: confirm}, &u); err != nil {
		return nil, err
	}
	return &u, nil
}

// LinkUserSSO links a user to their identity provider's user ID.
func (c *Client) LinkUserSSO(ctx context.Context, user string, req models.LinkSSORequest) (*models.UserSummary, error) {
	var res models.UserSummary
	if err := c.post(ctx, userPath(user)+"/sso-subject", req, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// ResetUserTokens revokes all of a user's tokens and optionally issues one.
func (c *Client) ResetUserTokens(ctx context.Context, user string, req models.ResetTokensRequest) (*models.ResetTokensResponse, error) {
	var res models.ResetTokensResponse
	if err := c.post(ctx, userPath(user)+"/tokens/reset", req, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// ListAdminProjects returns every project with its owner's state.
func (c *Client) ListAdminProjects(ctx context.Context, needsOwner bool) ([]models.AdminProject, error) {
	path := "/api/admin/projects"
	if needsOwner {
		path += "?needs_owner=1"
	}
	var projects []models.AdminProject
	if err := c.do(ctx, http.MethodGet, path, nil, &projects); err != nil {
		return nil, err
	}
	return projects, nil
}

// ListDeletedProjects returns the deleted projects, latest first.
func (c *Client) ListDeletedProjects(ctx context.Context) ([]models.DeletedProject, error) {
	var projects []models.DeletedProject
	if err := c.do(ctx, http.MethodGet, "/api/admin/projects/deleted", nil, &projects); err != nil {
		return nil, err
	}
	return projects, nil
}

// AppInventory is GET /api/admin/apps: every app with its owner, sign-in,
// people, newest deployment and check results.
func (c *Client) AppInventory(ctx context.Context) (*models.AppInventory, error) {
	var inv models.AppInventory
	if err := c.do(ctx, http.MethodGet, "/api/admin/apps", nil, &inv); err != nil {
		return nil, err
	}
	return &inv, nil
}

// TransferProject gives a project to another (active) user.
func (c *Client) TransferProject(ctx context.Context, slug, owner string) (*models.AdminProject, error) {
	var p models.AdminProject
	if err := c.post(ctx, "/api/admin/projects/"+url.PathEscape(slug)+"/transfer", models.TransferProjectRequest{Owner: owner}, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// ListAuditEvents returns up to limit events after sequence number after.
func (c *Client) ListAuditEvents(ctx context.Context, after int64, limit int) ([]models.AuditEntry, error) {
	var events []models.AuditEntry
	if err := c.do(ctx, http.MethodGet, fmt.Sprintf("/api/admin/audit?after=%d&limit=%d", after, limit), nil, &events); err != nil {
		return nil, err
	}
	return events, nil
}

// LatestAuditEvents returns the newest limit events, oldest first.
func (c *Client) LatestAuditEvents(ctx context.Context, limit int) ([]models.AuditEntry, error) {
	var events []models.AuditEntry
	if err := c.do(ctx, http.MethodGet, fmt.Sprintf("/api/admin/audit?latest=true&limit=%d", limit), nil, &events); err != nil {
		return nil, err
	}
	return events, nil
}

// RotateSCIMToken creates the identity provider's SCIM token (shown once).
// RotateSCIMToken creates a SCIM token lasting days (0 never expires).
func (c *Client) RotateSCIMToken(ctx context.Context, days int) (*models.SCIMTokenResponse, error) {
	var res models.SCIMTokenResponse
	if err := c.post(ctx, "/api/admin/scim/token", map[string]int{"expires_in_days": days}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// RevokeSCIMToken turns provisioning off.
func (c *Client) RevokeSCIMToken(ctx context.Context) error {
	return c.do(ctx, http.MethodDelete, "/api/admin/scim/token", nil, nil)
}
