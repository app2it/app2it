package client

import (
	"context"
	"net/http"

	"github.com/appit-platform/appit/pkg/usage"
)

// UsagePrices is the admin usage-prices response.
type UsagePrices struct {
	Prices usage.Prices `json:"prices"`
	Custom bool         `json:"custom"`
}

// UsagePrices returns the effective usage prices and whether they are custom (admin only).
func (c *Client) UsagePrices(ctx context.Context) (*UsagePrices, error) {
	var out UsagePrices
	return &out, c.send(ctx, http.MethodGet, "/api/admin/usage-prices", nil, &out)
}

// SetUsagePrices replaces the usage prices (admin only).
func (c *Client) SetUsagePrices(ctx context.Context, p usage.Prices) (*UsagePrices, error) {
	var out UsagePrices
	return &out, c.send(ctx, http.MethodPut, "/api/admin/usage-prices", p, &out)
}

// ResetUsagePrices returns the usage prices to the defaults (admin only).
func (c *Client) ResetUsagePrices(ctx context.Context) (*UsagePrices, error) {
	var out UsagePrices
	return &out, c.send(ctx, http.MethodDelete, "/api/admin/usage-prices", nil, &out)
}
