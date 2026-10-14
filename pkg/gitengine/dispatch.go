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

// Dispatcher is a PushHook that forwards push events to the control plane.
type Dispatcher struct {
	// BaseURL is the control plane origin, e.g. http://localhost:4000.
	BaseURL string
	// Token is sent in api.InternalTokenHeader when non-empty.
	Token string
	// Client defaults to an http.Client with a 10 second timeout.
	Client *http.Client
}

// OnPush posts ev to the control plane and returns its message for the developer.
func (d *Dispatcher) OnPush(ctx context.Context, ev models.PushEvent) (string, error) {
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

	client := d.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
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
