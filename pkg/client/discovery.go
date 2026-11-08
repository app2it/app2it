package client

import (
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
)

// ErrNoInstance means the CLI doesn't know which app2it instance to use.
var ErrNoInstance = errors.New("no app2it instance is configured: run `app2it login <your platform domain>`; your platform team can tell you the domain")

// Instance is an app2it control plane the CLI has confirmed.
type Instance struct {
	// BaseURL is the API origin, such as https://api.apps.example.com.
	BaseURL string
	// SSOEnabled reports whether the instance signs people in through
	// single sign-on.
	SSOEnabled bool
}

// Candidates turns what a person typed into API origins to try, in order.
// A platform domain such as apps.example.com tries api.apps.example.com
// first, because that's where the installer serves the API. A full URL,
// or a host already starting with "api.", is used as given. Localhost
// addresses use plain HTTP, for development.
func Candidates(input string) ([]string, error) {
	text := strings.TrimSuffix(strings.TrimSpace(input), "/")
	if text == "" || strings.ContainsAny(text, " \t") {
		return nil, fmt.Errorf("%q isn't an address: give your platform domain, such as apps.example.com", input)
	}
	if strings.Contains(text, "://") {
		u, err := url.Parse(text)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" {
			return nil, fmt.Errorf("%q isn't an API address: use https://api.<your domain>, or just the domain", input)
		}
		return []string{strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)}, nil
	}
	if strings.ContainsAny(text, "/?#@") {
		return nil, fmt.Errorf("%q isn't a domain: give just the domain, such as apps.example.com", input)
	}
	host := strings.ToLower(text)
	name := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		name = h
	}
	if name == "localhost" || name == "127.0.0.1" || name == "::1" {
		return []string{"http://" + host}, nil
	}
	if strings.HasPrefix(host, "api.") || name != host {
		return []string{"https://" + host}, nil
	}
	return []string{"https://api." + host, "https://" + host}, nil
}

// Discover finds the app2it API for what a person typed, and confirms it's
// an app2it install. httpClient may be nil.
func Discover(ctx context.Context, httpClient *http.Client, input string) (Instance, error) {
	candidates, err := Candidates(input)
	if err != nil {
		return Instance{}, err
	}
	return discoverFrom(ctx, httpClient, candidates)
}

func discoverFrom(ctx context.Context, httpClient *http.Client, candidates []string) (Instance, error) {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	var reasons []string
	for _, base := range candidates {
		inst, err := probe(ctx, httpClient, base)
		if err == nil {
			return inst, nil
		}
		reasons = append(reasons, base+" ("+err.Error()+")")
	}
	return Instance{}, fmt.Errorf("%s doesn't look like an app2it install; tried %s. Check the domain with your platform team, or give the full API address, such as https://api.apps.example.com",
		strings.TrimPrefix(strings.TrimPrefix(candidates[len(candidates)-1], "https://"), "http://"), strings.Join(reasons, ", "))
}

// probe reads the public sign-in configuration every app2it control plane
// serves at /auth/browser/config, without credentials.
func probe(ctx context.Context, httpClient *http.Client, base string) (Instance, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/auth/browser/config", nil)
	if err != nil {
		return Instance{}, err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return Instance{}, errors.New("no answer")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Instance{}, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var config struct {
		SSOEnabled bool   `json:"sso_enabled"`
		LoginPath  string `json:"login_path"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&config); err != nil || config.LoginPath == "" {
		return Instance{}, errors.New("not an app2it response")
	}
	return Instance{BaseURL: base, SSOEnabled: config.SSOEnabled}, nil
}
