package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/app2it/app2it/pkg/client"
)

// instance fakes a control plane: its discovery address, /api/me for a token
// login, and a device-flow start that fails, so a test can see SSO was chosen.
func instance(t *testing.T, sso bool) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /auth/browser/config", func(w http.ResponseWriter, r *http.Request) {
		if sso {
			_, _ = w.Write([]byte(`{"sso_enabled":true,"login_path":"/auth/login"}`))
			return
		}
		_, _ = w.Write([]byte(`{"sso_enabled":false,"login_path":"/auth/login"}`))
	})
	mux.HandleFunc("GET /api/me", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer app2it_good" {
			http.Error(w, `{"error":"bad token"}`, http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"id":"usr_1","email":"ada@example.com"}`))
	})
	mux.HandleFunc("/auth/device/", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"device flow unavailable in this test"}`, http.StatusServiceUnavailable)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func isolatedHome(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	for _, key := range []string{"APP2IT_API_URL", "APP2IT_TOKEN", "APPIT_API_URL", "APPIT_TOKEN"} {
		t.Setenv(key, "")
	}
}

func runCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	root := newRootCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

func TestLoginByAddressSavesTheDiscoveredInstance(t *testing.T) {
	isolatedHome(t)
	srv := instance(t, false)
	if out, err := runCLI(t, "login", srv.URL, "--token", "app2it_good"); err != nil {
		t.Fatalf("login: %v\n%s", err, out)
	}
	c, err := client.Resolve("")
	if err != nil || c.BaseURL != srv.URL || c.Token != "app2it_good" {
		t.Fatalf("saved: %+v, %v", c, err)
	}
}

func TestLoginRefusesAnAddressThatIsntApp2it(t *testing.T) {
	isolatedHome(t)
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html>someone else's site</html>"))
	}))
	t.Cleanup(other.Close)
	_, err := runCLI(t, "login", other.URL, "--token", "app2it_good")
	if err == nil || !strings.Contains(err.Error(), "doesn't look like an app2it install") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoginUsesSingleSignOnWhenTheInstanceHasIt(t *testing.T) {
	isolatedHome(t)
	fakeTerminal(t, true)
	srv := instance(t, true)
	_, err := runCLI(t, "login", srv.URL, "--no-browser")
	if err == nil || !strings.Contains(err.Error(), "start single sign-on") {
		t.Fatalf("want the single sign-on flow, got %v", err)
	}
}

func TestLoginWithNoDomainUsesTheRememberedInstancesSingleSignOn(t *testing.T) {
	isolatedHome(t)
	fakeTerminal(t, true)
	srv := instance(t, true)
	if _, err := client.SaveLogin(srv.URL, "app2it_expired"); err != nil {
		t.Fatal(err)
	}
	_, err := runCLI(t, "login", "--no-browser")
	if err == nil || !strings.Contains(err.Error(), "start single sign-on at "+srv.URL) {
		t.Fatalf("want the single sign-on flow, got %v", err)
	}
}

func TestExpiredSignInSaysHowToLogInAgain(t *testing.T) {
	isolatedHome(t)
	refused := &client.HTTPError{Status: http.StatusUnauthorized, Message: "invalid or revoked token", BaseURL: "https://api.apps.example.com"}
	if got := explainSignedOut(refused).Error(); !strings.Contains(got, "`app2it login api.apps.example.com`") {
		t.Errorf("saved sign-in: %s", got)
	}
	t.Setenv("APP2IT_TOKEN", "app2it_old")
	if got := explainSignedOut(refused).Error(); !strings.Contains(got, "APP2IT_TOKEN") || strings.Contains(got, "app2it login") {
		t.Errorf("token from the environment: %s", got)
	}
	other := &client.HTTPError{Status: http.StatusNotFound, Message: "not found", BaseURL: "https://api.apps.example.com"}
	if explainSignedOut(other) != error(other) {
		t.Error("changed an unrelated error")
	}
}

func TestLoginKeepsAPipedTokenWhenTheInstanceHasSingleSignOn(t *testing.T) {
	isolatedHome(t)
	fakeTerminal(t, false)
	srv := instance(t, true)
	root := newRootCmd()
	root.SetArgs([]string{"login", "--api-url", srv.URL})
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.WriteString("app2it_good\n")
	w.Close()
	old := os.Stdin
	os.Stdin = r
	t.Cleanup(func() { os.Stdin = old })
	if err := root.Execute(); err != nil {
		t.Fatalf("piped token login: %v", err)
	}
	if c, err := client.Resolve(""); err != nil || c.Token != "app2it_good" {
		t.Fatalf("saved: %+v, %v", c, err)
	}
}

func fakeTerminal(t *testing.T, yes bool) {
	t.Helper()
	old := stdinIsTerminal
	stdinIsTerminal = func() bool { return yes }
	t.Cleanup(func() { stdinIsTerminal = old })
}

func TestLoginRejectsAnAddressGivenTwice(t *testing.T) {
	isolatedHome(t)
	_, err := runCLI(t, "login", "apps.example.com", "--api-url", "https://api.apps.example.com")
	if err == nil || !strings.Contains(err.Error(), "either") {
		t.Fatalf("err = %v", err)
	}
}

func TestCommandsWithoutAnInstanceSayHowToLogIn(t *testing.T) {
	isolatedHome(t)
	_, err := runCLI(t, "projects")
	if err == nil || !strings.Contains(err.Error(), "app2it login <your platform domain>") {
		t.Fatalf("err = %v", err)
	}
}

func TestLogoutRevokesTheTokenAndKeepsTheInstance(t *testing.T) {
	isolatedHome(t)
	revoked := ""
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/tokens", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"id":"tok_1","prefix":"app2it_good"},{"id":"tok_2","prefix":"app2it_other"}]`))
	})
	mux.HandleFunc("DELETE /api/tokens/{id}", func(w http.ResponseWriter, r *http.Request) {
		revoked = r.PathValue("id")
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	if _, err := client.SaveLogin(srv.URL, "app2it_goodtoken"); err != nil {
		t.Fatal(err)
	}
	if out, err := runCLI(t, "logout"); err != nil {
		t.Fatalf("logout: %v\n%s", err, out)
	}
	if revoked != "tok_1" {
		t.Fatalf("revoked %q, want tok_1", revoked)
	}
	c, err := client.Resolve("")
	if err != nil || c.BaseURL != srv.URL || c.Token != "" {
		t.Fatalf("after logout: %+v, %v", c, err)
	}
}

func TestLogoutWithoutALogin(t *testing.T) {
	isolatedHome(t)
	if _, err := runCLI(t, "logout"); err != nil {
		t.Fatal(err)
	}
}

func gitRepoWithRemote(t *testing.T, remote string) {
	t.Helper()
	t.Chdir(t.TempDir())
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "app2it", remote}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

func TestCommandsUseTheProjectsInstance(t *testing.T) {
	isolatedHome(t)
	if _, err := client.SaveLogin("https://api.one.example.com", "app2it_one"); err != nil {
		t.Fatal(err)
	}
	gitRepoWithRemote(t, "https://api.two.example.com/git/shop.git")
	_, err := runCLI(t, "deployments")
	if err == nil || !strings.Contains(err.Error(), "on https://api.two.example.com") {
		t.Fatalf("want a wrong-instance error, got %v", err)
	}
}

func TestGitCredentialAnswersOnlyForItsInstance(t *testing.T) {
	isolatedHome(t)
	if _, err := client.SaveLogin("https://api.one.example.com", "app2it_one"); err != nil {
		t.Fatal(err)
	}
	for host, want := range map[string]string{"api.one.example.com": "password=app2it_one", "api.two.example.com": ""} {
		root := newRootCmd()
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetArgs([]string{"git-credential", "get"})
		r, w, _ := os.Pipe()
		_, _ = w.WriteString("protocol=https\nhost=" + host + "\n\n")
		w.Close()
		old, oldOut := os.Stdin, os.Stdout
		os.Stdin = r
		pr, pw, _ := os.Pipe()
		os.Stdout = pw
		err := root.Execute()
		pw.Close()
		os.Stdin, os.Stdout = old, oldOut
		var got bytes.Buffer
		_, _ = got.ReadFrom(pr)
		if err != nil {
			t.Fatalf("%s: %v", host, err)
		}
		if (want == "") != !strings.Contains(got.String(), "password=") || (want != "" && !strings.Contains(got.String(), want)) {
			t.Errorf("%s: got %q, want %q", host, got.String(), want)
		}
	}
}
