package testutil

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Keycloak is the generic OIDC provider for SSO tests (DECISIONS.md D33).

// TestKeycloakEnv points SSO tests at a running Keycloak (admin/admin)
// instead of starting a container, e.g. http://localhost:8080.
const TestKeycloakEnv = "APP2IT_TEST_KEYCLOAK_URL"

// KeycloakImage is pinned; Keycloak changes its admin API and login pages
// between releases.
const KeycloakImage = "quay.io/keycloak/keycloak:26.7.5"

var (
	keycloakOnce      sync.Once
	keycloakURL       string
	keycloakContainer *Container
	keycloakErr       error
)

// KeycloakURL returns the base URL of a Keycloak shared by the test binary,
// starting one in development mode when TestKeycloakEnv is unset. It returns
// skip=true when neither is available.
func KeycloakURL() (url string, skip bool, err error) {
	keycloakOnce.Do(func() {
		if u := os.Getenv(TestKeycloakEnv); u != "" {
			keycloakURL = strings.TrimSuffix(u, "/")
			return
		}
		rt := ContainerRuntime()
		if rt == "" {
			keycloakErr = errNoRuntime
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		keycloakContainer, keycloakErr = RunContainer(ctx, rt, KeycloakImage, 8080,
			map[string]string{"KC_BOOTSTRAP_ADMIN_USERNAME": "admin", "KC_BOOTSTRAP_ADMIN_PASSWORD": "admin"}, "start-dev")
		if keycloakErr != nil {
			return
		}
		keycloakURL = "http://" + keycloakContainer.Addr
		keycloakErr = waitForHTTP(ctx, keycloakURL+"/realms/master/.well-known/openid-configuration")
	})
	if keycloakErr == errNoRuntime {
		return "", true, fmt.Errorf("no container runtime available and %s not set", TestKeycloakEnv)
	}
	return keycloakURL, false, keycloakErr
}

// StopKeycloak stops the shared container, if one was started.
func StopKeycloak() {
	if keycloakContainer != nil {
		if err := keycloakContainer.Stop(); err != nil {
			fmt.Fprintln(os.Stderr, "testutil:", err)
		}
	}
}

// KeycloakUser is a user created in a test realm.
type KeycloakUser struct {
	Username, Email, Password string
	EmailVerified             bool
}

// KeycloakRealm creates realm with one confidential client allowed to
// redirect to redirectURI, and the given users. It returns the issuer URL.
func KeycloakRealm(ctx context.Context, baseURL, realm, clientID, clientSecret, redirectURI string, users []KeycloakUser) (string, error) {
	token, err := keycloakAdminToken(ctx, baseURL)
	if err != nil {
		return "", err
	}
	admin := func(path string, body any) error {
		data, _ := json.Marshal(body)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/admin/realms"+path, strings.NewReader(string(data)))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			msg, _ := io.ReadAll(resp.Body)
			return fmt.Errorf("keycloak POST %s: %s: %s", path, resp.Status, msg)
		}
		return nil
	}
	if err := admin("", map[string]any{"realm": realm, "enabled": true}); err != nil {
		return "", err
	}
	if err := admin("/"+realm+"/clients", map[string]any{
		"clientId": clientID, "secret": clientSecret, "publicClient": false,
		"standardFlowEnabled": true, "directAccessGrantsEnabled": false,
		"redirectUris": []string{redirectURI},
		"attributes":   map[string]string{"pkce.code.challenge.method": "S256"},
	}); err != nil {
		return "", err
	}
	for _, u := range users {
		if err := admin("/"+realm+"/users", map[string]any{
			"username": u.Username, "email": u.Email, "emailVerified": u.EmailVerified, "enabled": true,
			"firstName": "Test", "lastName": u.Username,
			"credentials": []map[string]any{{"type": "password", "value": u.Password, "temporary": false}},
		}); err != nil {
			return "", err
		}
	}
	return baseURL + "/realms/" + realm, nil
}

// DeleteKeycloakRealm removes a realm created for one test run.
func DeleteKeycloakRealm(ctx context.Context, baseURL, realm string) error {
	token, err := keycloakAdminToken(ctx, baseURL)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, baseURL+"/admin/realms/"+url.PathEscape(realm), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		msg, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("keycloak DELETE realm %s: %s: %s", realm, resp.Status, msg)
	}
	return nil
}

func keycloakAdminToken(ctx context.Context, baseURL string) (string, error) {
	form := url.Values{"grant_type": {"password"}, "client_id": {"admin-cli"}, "username": {"admin"}, "password": {"admin"}}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/realms/master/protocol/openid-connect/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || out.AccessToken == "" {
		return "", fmt.Errorf("keycloak admin token: %s: %v", resp.Status, err)
	}
	return out.AccessToken, nil
}

var loginFormAction = regexp.MustCompile(`<form[^>]+id="kc-form-login"[^>]+action="([^"]+)"`)

// KeycloakSignIn plays the browser at Keycloak: it opens authURL, submits
// the login form, and returns the URL Keycloak redirects back to (the
// client's callback with code and state), without following it.
func KeycloakSignIn(ctx context.Context, authURL, username, password string) (string, error) {
	jar, _ := cookiejar.New(nil)
	browser := &http.Client{Jar: jar, Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, authURL, nil)
	resp, err := browser.Do(req)
	if err != nil {
		return "", err
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	m := loginFormAction.FindSubmatch(page)
	if m == nil {
		return "", fmt.Errorf("keycloak login page (%s) has no login form", resp.Status)
	}
	form := url.Values{"username": {username}, "password": {password}, "credentialId": {""}}
	req, _ = http.NewRequestWithContext(ctx, http.MethodPost, html.UnescapeString(string(m[1])), strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err = browser.Do(req)
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	location := resp.Header.Get("Location")
	if resp.StatusCode != http.StatusFound || location == "" {
		return "", errors.New("keycloak did not redirect after sign-in (wrong password, or the account needs an action)")
	}
	return location, nil
}
