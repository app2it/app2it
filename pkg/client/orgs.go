package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"

	"github.com/appit-platform/appit/pkg/models"
)

// Organizations, teams and project access (DECISIONS.md D36). The response
// shapes mirror pkg/api's OrgInfo, OrgDetail, TeamInfo and AccessEntry.

type OrgInfo struct {
	models.Organization
	Role string `json:"role,omitempty"`
}

type TeamInfo struct {
	models.Team
	Members []string `json:"members"`
}

type OrgDetail struct {
	OrgInfo
	Members []models.OrgMembership `json:"members"`
	Teams   []TeamInfo             `json:"teams"`
}

type AccessEntry struct {
	Team string `json:"team"`
	Role string `json:"role"`
}

func esc(s string) string { return url.PathEscape(s) }

func (c *Client) send(ctx context.Context, method, path string, in, out any) error {
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return err
		}
	}
	return c.do(ctx, method, path, body, out)
}

func (c *Client) ListProjects(ctx context.Context, all bool) ([]models.ProjectInfo, error) {
	path := "/api/projects"
	if all {
		path += "?all=1"
	}
	var out []models.ProjectInfo
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) ListOrgs(ctx context.Context) ([]OrgInfo, error) {
	var out []OrgInfo
	if err := c.do(ctx, http.MethodGet, "/api/orgs", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) CreateOrg(ctx context.Context, slug, name string) (*OrgInfo, error) {
	var out OrgInfo
	if err := c.send(ctx, http.MethodPost, "/api/orgs", map[string]string{"slug": slug, "name": name}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetOrg(ctx context.Context, org string) (*OrgDetail, error) {
	var out OrgDetail
	if err := c.do(ctx, http.MethodGet, "/api/orgs/"+esc(org), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SetOrgMember adds user (email or ID) to org with role owner or member.
func (c *Client) SetOrgMember(ctx context.Context, org, user, role string) error {
	return c.send(ctx, http.MethodPut, "/api/orgs/"+esc(org)+"/members/"+esc(user), map[string]string{"role": role}, nil)
}

func (c *Client) RemoveOrgMember(ctx context.Context, org, user string) error {
	return c.do(ctx, http.MethodDelete, "/api/orgs/"+esc(org)+"/members/"+esc(user), nil, nil)
}

func (c *Client) CreateTeam(ctx context.Context, org, slug, name string) (*TeamInfo, error) {
	var out TeamInfo
	if err := c.send(ctx, http.MethodPost, "/api/orgs/"+esc(org)+"/teams", map[string]string{"slug": slug, "name": name}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteTeam(ctx context.Context, org, team string) error {
	return c.do(ctx, http.MethodDelete, "/api/orgs/"+esc(org)+"/teams/"+esc(team), nil, nil)
}

func teamPath(org, team string) string { return "/api/orgs/" + esc(org) + "/teams/" + esc(team) }

// SetTeamMember adds (member true) or removes a user.
func (c *Client) SetTeamMember(ctx context.Context, org, team, user string, member bool) (*TeamInfo, error) {
	method := http.MethodDelete
	if member {
		method = http.MethodPut
	}
	var out TeamInfo
	if err := c.do(ctx, method, teamPath(org, team)+"/members/"+esc(user), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// LinkTeam links a team to a SCIM group (by name or ID); "" unlinks.
func (c *Client) LinkTeam(ctx context.Context, org, team, group string) (*TeamInfo, error) {
	var out TeamInfo
	var err error
	if group == "" {
		err = c.do(ctx, http.MethodDelete, teamPath(org, team)+"/scim-group", nil, &out)
	} else {
		err = c.send(ctx, http.MethodPut, teamPath(org, team)+"/scim-group", map[string]string{"group": group}, &out)
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) ListAccess(ctx context.Context, project string) ([]AccessEntry, error) {
	var out []AccessEntry
	if err := c.do(ctx, http.MethodGet, "/api/projects/"+esc(project)+"/access", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// SetAccess grants a team a role on a project; role "" revokes.
func (c *Client) SetAccess(ctx context.Context, project, team, role string) ([]AccessEntry, error) {
	var out []AccessEntry
	var err error
	path := "/api/projects/" + esc(project) + "/access/" + esc(team)
	if role == "" {
		err = c.do(ctx, http.MethodDelete, path, nil, &out)
	} else {
		err = c.send(ctx, http.MethodPut, path, map[string]string{"role": role}, &out)
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ServiceAccount mirrors pkg/api's ServiceAccount.
type ServiceAccount struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

func saPath(org string) string { return "/api/orgs/" + esc(org) + "/service-accounts" }

func (c *Client) CreateServiceAccount(ctx context.Context, org, name string) (*ServiceAccount, error) {
	var out ServiceAccount
	if err := c.send(ctx, http.MethodPost, saPath(org), models.ServiceAccountRequest{Name: name}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) ListServiceAccounts(ctx context.Context, org string) ([]ServiceAccount, error) {
	var out []ServiceAccount
	if err := c.do(ctx, http.MethodGet, saPath(org), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) ServiceAccountToken(ctx context.Context, org, name string, req models.CreateTokenRequest) (*models.CreateTokenResponse, error) {
	var out models.CreateTokenResponse
	if err := c.send(ctx, http.MethodPost, saPath(org)+"/"+esc(name)+"/tokens", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteServiceAccount(ctx context.Context, org, name string) error {
	return c.do(ctx, http.MethodDelete, saPath(org)+"/"+esc(name), nil, nil)
}
