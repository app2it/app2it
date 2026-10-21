package client

import (
	"context"
	"net/http"

	"github.com/appit-platform/appit/pkg/models"
)

// Quotas (DECISIONS.md D78-D81). The shapes mirror pkg/api's OrgQuotaInfo
// and AdminQuotas.

type OrgQuotaInfo struct {
	Org              OrgInfo                `json:"org"`
	Ceilings         models.QuotaValues     `json:"ceilings"`
	Limits           models.QuotaOverrides  `json:"limits"`
	Effective        models.QuotaValues     `json:"effective"`
	CeilingOverrides *models.QuotaOverrides `json:"ceiling_overrides,omitempty"`
	Usage            struct {
		Projects     int `json:"projects"`
		ActiveBuilds int `json:"active_builds"`
	} `json:"usage"`
	Members []struct {
		Email       string `json:"email"`
		Owned       int    `json:"owned"`
		Limit       int    `json:"limit"`
		MemberLimit *int   `json:"member_limit"`
	} `json:"members"`
	CanSetCeilings bool `json:"can_set_ceilings"`
}

type AdminQuotas struct {
	Defaults models.QuotaValues `json:"defaults"`
	Orgs     []*OrgQuotaInfo    `json:"orgs"`
}

func (c *Client) OrgQuota(ctx context.Context, org string) (*OrgQuotaInfo, error) {
	var out OrgQuotaInfo
	return &out, c.send(ctx, http.MethodGet, "/api/orgs/"+esc(org)+"/quota", nil, &out)
}

// SetOrgQuota replaces the organization's limits and, when ceilings is not
// nil (platform admins), its ceilings.
func (c *Client) SetOrgQuota(ctx context.Context, org string, limits models.QuotaOverrides, ceilings *models.QuotaOverrides) (*OrgQuotaInfo, error) {
	in := map[string]any{"limits": limits}
	if ceilings != nil {
		in["ceilings"] = ceilings
	}
	var out OrgQuotaInfo
	return &out, c.send(ctx, http.MethodPut, "/api/orgs/"+esc(org)+"/quota", in, &out)
}

// SetMemberQuota sets a member's owned-project limit, or clears it when
// projects is nil.
func (c *Client) SetMemberQuota(ctx context.Context, org, user string, projects *int) (*OrgQuotaInfo, error) {
	var out OrgQuotaInfo
	path := "/api/orgs/" + esc(org) + "/quota/members/" + esc(user)
	if projects == nil {
		return &out, c.send(ctx, http.MethodDelete, path, nil, &out)
	}
	return &out, c.send(ctx, http.MethodPut, path, map[string]int{"projects": *projects}, &out)
}

func (c *Client) AdminQuotas(ctx context.Context) (*AdminQuotas, error) {
	var out AdminQuotas
	return &out, c.send(ctx, http.MethodGet, "/api/admin/quotas", nil, &out)
}

func (c *Client) SetQuotaDefaults(ctx context.Context, v models.QuotaValues) (*AdminQuotas, error) {
	var out AdminQuotas
	return &out, c.send(ctx, http.MethodPut, "/api/admin/quotas/defaults", v, &out)
}
