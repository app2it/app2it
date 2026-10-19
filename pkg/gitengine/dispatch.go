package gitengine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/appit-platform/appit/pkg/api"
	"github.com/appit-platform/appit/pkg/models"
)

// DeployPath is the control plane endpoint that receives push events.
const DeployPath = "/internal/deploy"

// ControlPlane is the git server's client for the control plane's internal
// API. It is the PushHook that forwards push events and the Authorizer that
// checks git credentials.
type ControlPlane struct {
	// BaseURL is the control plane origin, e.g. http://localhost:4000.
	BaseURL string
	// Token is sent in api.InternalTokenHeader when non-empty.
	Token string
	// Client defaults to an http.Client with a 10 second timeout.
	Client *http.Client
}

// OnPush posts ev to the control plane and returns its message for the developer.
func (d *ControlPlane) OnPush(ctx context.Context, ev models.PushEvent) (string, error) {
	payload, err := json.Marshal(ev)
	if err != nil {
		return "", fmt.Errorf("encode push event: %w", err)
	}
	url := strings.TrimSuffix(d.BaseURL, "/") + DeployPath
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return "", fmt.Errorf("build deploy request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if d.Token != "" {
		req.Header.Set(api.InternalTokenHeader, d.Token)
	}

	resp, err := d.httpClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("reach control plane: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return "", fmt.Errorf("read control plane response: %w", err)
	}
	var result models.PushResult
	jsonErr := json.Unmarshal(body, &result)

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		if jsonErr == nil && result.Message != "" {
			return "", fmt.Errorf("control plane: %s", result.Message)
		}
		return "", fmt.Errorf("control plane returned %s", resp.Status)
	}
	if jsonErr != nil {
		return "", fmt.Errorf("decode control plane response: %w", jsonErr)
	}
	return result.Message, nil
}

// Authorize asks the control plane whether token may perform action on slug.
func (d *ControlPlane) Authorize(ctx context.Context, token, slug, action string) (*Identity, error) {
	payload, err := json.Marshal(models.AuthorizeRequest{Token: token, Slug: slug, Action: action})
	if err != nil {
		return nil, err
	}
	url := strings.TrimSuffix(d.BaseURL, "/") + "/internal/authorize"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("build authorize request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if d.Token != "" {
		req.Header.Set(api.InternalTokenHeader, d.Token)
	}
	resp, err := d.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("reach control plane: %w", err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return nil, ErrUnauthenticated
	case http.StatusNotFound:
		return nil, ErrNoAccess
	case http.StatusForbidden:
		return nil, ErrReadOnly
	default:
		return nil, fmt.Errorf("control plane authorize returned %s", resp.Status)
	}
	var res models.AuthorizeResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&res); err != nil {
		return nil, fmt.Errorf("decode authorize response: %w", err)
	}
	return &Identity{UserID: res.UserID, Email: res.Email}, nil
}

func (d *ControlPlane) httpClient() *http.Client {
	if d.Client != nil {
		return d.Client
	}
	return &http.Client{Timeout: 10 * time.Second}
}
