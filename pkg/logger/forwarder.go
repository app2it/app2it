package logger

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

type Forwarder struct {
	URL, Token, Account string
	HTTP                *http.Client
}

func (f *Forwarder) Handle(ctx context.Context, payload json.RawMessage) (any, error) {
	if f.Token == "" || f.Account == "" {
		return nil, fmt.Errorf("log forwarding requires credential and account")
	}
	endpoint, err := url.Parse(f.URL)
	if err != nil || endpoint.Scheme != "https" || endpoint.Host == "" || endpoint.User != nil {
		return nil, fmt.Errorf("log ingestion requires an HTTPS URL")
	}
	batch, err := DecodeCloudWatch(payload)
	if err != nil {
		return nil, err
	}
	if batch.Owner != f.Account {
		return nil, fmt.Errorf("unexpected CloudWatch owner")
	}
	if batch.MessageType == "CONTROL_MESSAGE" {
		return map[string]bool{"acknowledged": true}, nil
	}
	body, err := json.Marshal(batch)
	if err != nil {
		return nil, err
	}
	requestCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, "POST", f.URL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-App2it-Internal-Token", f.Token)
	client := &http.Client{}
	if f.HTTP != nil {
		copy := *f.HTTP
		client = &copy
	}
	// Never follow a redirect carrying the internal ingestion credential.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("forward runtime logs: %w", err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusNoContent {
		return nil, fmt.Errorf("log ingestion returned HTTP %d", resp.StatusCode)
	}
	return map[string]int{"forwarded": len(batch.Events)}, nil
}
