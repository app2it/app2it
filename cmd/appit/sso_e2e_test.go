package main

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/appit-platform/appit/internal/testutil"
	"github.com/appit-platform/appit/pkg/api"
	"github.com/appit-platform/appit/pkg/auth"
	"github.com/appit-platform/appit/pkg/sso"
	"github.com/appit-platform/appit/pkg/store"
)

// TestSSOLoginEndToEnd: `appit login --sso` with the real CLI binary, the
// real /auth/ handler and a real Keycloak. A scripted browser opens the link
// the CLI prints, signs in at Keycloak and approves the code; the CLI then
// holds a 12-hour token that works for the API.
func TestSSOLoginEndToEnd(t *testing.T) {
	kc, skip, err := testutil.KeycloakURL()
	if skip {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	bin := buildCLI(t)
	ctx := context.Background()
	st := store.NewMemStore()
	if _, _, err := auth.CreateUser(ctx, st, "ada@example.com", "Ada", false); err != nil {
		t.Fatal(err)
	}

	// The control plane's URL must exist before the realm, which only
	// accepts its callback, and the provider needs the realm.
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	issuer, err := testutil.KeycloakRealm(ctx, kc, "appit-e2e-"+time.Now().Format("150405.000000"), "appit", "e2e-secret",
		server.URL+"/auth/callback", []testutil.KeycloakUser{{Username: "ada", Email: "ada@example.com", Password: "pw-ada", EmailVerified: true}})
	if err != nil {
		t.Fatal(err)
	}
	provider := sso.NewLazy(sso.Config{IssuerURL: issuer, ClientID: "appit", ClientSecret: "e2e-secret", RedirectURL: server.URL + "/auth/callback"})
	mux.Handle("/auth/", api.NewSSOHandler(st, provider, api.SSOOptions{PublicURL: server.URL}))
	mux.Handle("/api/", api.NewHandler(st, nil, ""))

	dev := newDeveloper(t, bin, server.URL)
	cmd := exec.Command(bin, "login", "--sso", "--no-browser")
	cmd.Env = dev.env
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })

	// Read until the CLI prints its link.
	lines := bufio.NewScanner(stdout)
	var link string
	var printed []string
	for link == "" && lines.Scan() {
		printed = append(printed, lines.Text())
		if m := regexp.MustCompile(`open (http\S+)`).FindStringSubmatch(lines.Text()); m != nil {
			link = m[1]
		}
	}
	if link == "" {
		t.Fatalf("CLI printed no link:\n%s", strings.Join(printed, "\n"))
	}

	// The browser: appit sends it to Keycloak, which sends it back.
	jar, _ := cookiejar.New(nil)
	keycloakHost := mustURL(t, issuer).Host
	browser := &http.Client{Jar: jar, CheckRedirect: func(req *http.Request, _ []*http.Request) error {
		if req.URL.Host == keycloakHost {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	resp, err := browser.Get(link)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("device link did not lead to the identity provider: %s", resp.Status)
	}
	callback, err := testutil.KeycloakSignIn(ctx, resp.Header.Get("Location"), "ada", "pw-ada")
	if err != nil {
		t.Fatal(err)
	}
	resp, err = browser.Get(callback)
	if err != nil {
		t.Fatal(err)
	}
	pageBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	csrf := regexp.MustCompile(`name="csrf" value="([0-9a-f]+)"`).FindSubmatch(pageBody)
	userCode := regexp.MustCompile(`name="user_code" value="([A-Z-]+)"`).FindSubmatch(pageBody)
	if resp.StatusCode != http.StatusOK || csrf == nil || userCode == nil || !strings.Contains(link, string(userCode[1])) {
		t.Fatalf("confirmation page (%s):\n%s", resp.Status, pageBody)
	}
	approval, err := http.NewRequest(http.MethodPost, server.URL+"/auth/device/approve", strings.NewReader(url.Values{
		"user_code": {string(userCode[1])}, "csrf": {string(csrf[1])}, "decision": {"approve"}}.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	approval.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	approval.Header.Set("Origin", server.URL)
	resp, err = browser.Do(approval)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("approve: %v %v", resp, err)
	}
	resp.Body.Close()

	// The CLI finishes on its next poll.
	rest, _ := io.ReadAll(stdout)
	if err := cmd.Wait(); err != nil {
		t.Fatalf("appit login --sso: %v\n%s%s", err, strings.Join(printed, "\n"), rest)
	}
	if !strings.Contains(string(rest), "as ada@example.com") {
		t.Fatalf("login output:\n%s", rest)
	}
	// The saved login works, and its token shows an expiry.
	out := dev.run(t.TempDir(), "appit", "tokens", "list")
	var ssoLine string
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "sso:appit CLI on") {
			ssoLine = line
		}
	}
	if ssoLine == "" || strings.HasSuffix(strings.TrimSpace(ssoLine), "never") {
		t.Fatalf("tokens list after SSO login:\n%s", out)
	}
}

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
