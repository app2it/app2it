package client

import (
	"context"
	"net/url"

	"github.com/appit-platform/appit/pkg/models"
)

// OverrideChecks queues a failed deployment again past its checks. Admin only.
func (c *Client) OverrideChecks(ctx context.Context, slug, id, reason string) (*models.Deployment, error) {
	var dep models.Deployment
	path := "/api/projects/" + url.PathEscape(slug) + "/deployments/" + url.PathEscape(id) + "/override-checks"
	if err := c.post(ctx, path, models.OverrideChecksRequest{Reason: reason}, &dep); err != nil {
		return nil, err
	}
	return &dep, nil
}

// SetProjectPublic grants or revokes a project's sign-in exemption. Admin only.
func (c *Client) SetProjectPublic(ctx context.Context, slug string, allowed bool, reason string) error {
	return c.post(ctx, "/api/admin/projects/"+url.PathEscape(slug)+"/public", models.ProjectPublicRequest{Allowed: allowed, Reason: reason}, nil)
}
