package client

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/app2it/app2it/pkg/logger"
)

// FollowLogs consumes SSE until cancellation or a permanent server error.
// Reconnects carry the last successfully delivered cursor. onGap warns when
// replay cannot cover a restart or retention gap; onLog may stop consumption.
func (c *Client) FollowLogs(ctx context.Context, slug, id string, onLog func(logger.Event) error, onGap func()) error {
	client := &http.Client{}
	if c.HTTP != nil {
		copy := *c.HTTP
		client = &copy
	}
	// Individual API requests have timeouts, but SSE is intentionally long-lived.
	client.Timeout = 0
	path := strings.TrimSuffix(c.BaseURL, "/") + "/api/projects/" + url.PathEscape(slug) + "/deployments/" + url.PathEscape(id) + "/logs"
	cursor := ""
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, "GET", path, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+c.Token)
		req.Header.Set("Accept", "text/event-stream")
		if cursor != "" {
			req.Header.Set("Last-Event-ID", cursor)
		}
		resp, err := client.Do(req)
		if err == nil {
			if resp.StatusCode != http.StatusOK {
				resp.Body.Close()
				if resp.StatusCode != 429 && resp.StatusCode < 500 {
					return &HTTPError{Status: resp.StatusCode, Message: fmt.Sprintf("log stream: HTTP %d", resp.StatusCode), BaseURL: c.BaseURL}
				}
			} else {
				if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
					resp.Body.Close()
					return fmt.Errorf("log stream returned unexpected content type")
				}
				err = readLogStream(resp.Body, &cursor, onLog, onGap)
				resp.Body.Close()
				if err != nil && err != io.EOF {
					var networkError net.Error
					if !errors.As(err, &networkError) && !errors.Is(err, io.ErrUnexpectedEOF) {
						return err
					}
				}
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func readLogStream(body io.Reader, cursor *string, onLog func(logger.Event) error, onGap func()) error {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 4096), 2<<20)
	kind, id := "", ""
	var data strings.Builder
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if kind == "gap" {
				if onGap != nil {
					onGap()
				}
				*cursor = ""
			}
			if kind == "log" && data.Len() > 0 {
				var event logger.Event
				if err := json.Unmarshal([]byte(data.String()), &event); err != nil {
					return fmt.Errorf("decode log event: %w", err)
				}
				if onLog != nil {
					if err := onLog(event); err != nil {
						return err
					}
				}
				if id != "" {
					*cursor = id
				}
			}
			kind, id = "", ""
			data.Reset()
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, value, found := strings.Cut(line, ":")
		if !found {
			value = ""
		}
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			kind = value
		case "id":
			if !strings.ContainsRune(value, 0) {
				id = value
			}
		case "data":
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(value)
			if data.Len() > 2<<20 {
				return fmt.Errorf("log event exceeds size limit")
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return io.EOF
}

// RuntimeHistory returns a revision-scoped page. Empty pages may have a next token.
func (c *Client) RuntimeHistory(ctx context.Context, slug, id, token string) (*logger.HistoryPage, error) {
	path := "/api/projects/" + url.PathEscape(slug) + "/deployments/" + url.PathEscape(id) + "/logs/history"
	if token != "" {
		path += "?next_token=" + url.QueryEscape(token)
	}
	var page logger.HistoryPage
	if err := c.do(ctx, http.MethodGet, path, nil, &page); err != nil {
		return nil, err
	}
	return &page, nil
}
