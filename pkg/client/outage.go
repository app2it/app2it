package client

import (
	"context"
	"net/http"
	"net/url"

	"github.com/app2it/app2it/pkg/models"
)

// StartMaintenance shows a holding page at the app's live address.
func (c *Client) StartMaintenance(ctx context.Context, slug string, req models.OutageRequest) (*models.Project, error) {
	return c.outage(ctx, http.MethodPost, slug, "maintenance", req)
}

// EndMaintenance puts the app back at its live address.
func (c *Client) EndMaintenance(ctx context.Context, slug string) (*models.Project, error) {
	return c.outage(ctx, http.MethodDelete, slug, "maintenance", nil)
}

// DisableApp stops serving an app and running its jobs.
func (c *Client) DisableApp(ctx context.Context, slug, reason string) (*models.Project, error) {
	return c.outage(ctx, http.MethodPost, slug, "disable", models.OutageRequest{Reason: reason})
}

// EnableApp undoes DisableApp.
func (c *Client) EnableApp(ctx context.Context, slug string) (*models.Project, error) {
	return c.outage(ctx, http.MethodPost, slug, "enable", nil)
}

func (c *Client) outage(ctx context.Context, method, slug, action string, body any) (*models.Project, error) {
	var p models.Project
	return &p, c.send(ctx, method, "/api/projects/"+url.PathEscape(slug)+"/"+action, body, &p)
}
