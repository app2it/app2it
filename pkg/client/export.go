package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/app2it/app2it/pkg/models"
)

// ExportProject returns a project's settings and history.
func (c *Client) ExportProject(ctx context.Context, slug string) (*models.ProjectExport, error) {
	var out models.ProjectExport
	if err := c.do(ctx, http.MethodPost, "/api/projects/"+url.PathEscape(slug)+"/export", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ExportDatabase copies the project's database to w as gzipped SQL. The caller
// must check that the gzip data is complete. Only ctx limits how long it takes.
func (c *Client) ExportDatabase(ctx context.Context, slug string, w io.Writer) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(c.BaseURL, "/")+"/api/projects/"+url.PathEscape(slug)+"/database/export", nil)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	httpClient := &http.Client{}
	if c.HTTP != nil {
		copied := *c.HTTP
		copied.Timeout = 0
		httpClient = &copied
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("reach control plane: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var apiErr struct {
			Error string `json:"error"`
		}
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if json.Unmarshal(data, &apiErr) != nil || apiErr.Error == "" {
			apiErr.Error = "control plane returned " + resp.Status
		}
		return &HTTPError{Status: resp.StatusCode, Message: apiErr.Error, BaseURL: c.BaseURL}
	}
	if _, err := io.Copy(w, resp.Body); err != nil {
		return fmt.Errorf("the connection ended early: %w", err)
	}
	return nil
}
