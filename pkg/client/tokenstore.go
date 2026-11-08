package client

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// TokenStore keeps a token outside credentials.json: the macOS Keychain or
// the Linux Secret Service. Tokens are keyed by the instance's API address.
type TokenStore interface {
	Name() string
	Get(account string) (string, error)
	Set(account, token string) error
	Delete(account string) error
}

const keychainService = "app2it"

// systemTokenStore returns this machine's credential store, or nil when there
// is none or APP2IT_TOKEN_STORE=file. Tests replace it.
var systemTokenStore = func() TokenStore {
	if Getenv("APP2IT_TOKEN_STORE") == "file" {
		return nil
	}
	switch runtime.GOOS {
	case "darwin":
		if path, err := exec.LookPath("security"); err == nil {
			return keychain{path: path}
		}
	case "linux":
		if path, err := exec.LookPath("secret-tool"); err == nil && os.Getenv("DBUS_SESSION_BUS_ADDRESS") != "" {
			return secretService{path: path}
		}
	}
	return nil
}

// tokenStoreByName finds the store a saved login names, even when a different
// one would be chosen today. Tests replace it.
var tokenStoreByName = func(name string) TokenStore {
	switch name {
	case keychain{}.Name():
		if path, err := exec.LookPath("security"); err == nil {
			return keychain{path: path}
		}
	case secretService{}.Name():
		if path, err := exec.LookPath("secret-tool"); err == nil {
			return secretService{path: path}
		}
	}
	return nil
}

// SaveLogin saves the instance and its token, the token in the system's
// credential store when there is one, and returns where the token went:
// the store's name, or "file".
func SaveLogin(apiURL, token string) (string, error) {
	path, err := DefaultCredentialsPath()
	if err != nil {
		return "", err
	}
	if store := systemTokenStore(); store != nil {
		if err := store.Set(apiURL, token); err == nil {
			return store.Name(), SaveCredentials(path, Credentials{APIURL: apiURL, TokenStore: store.Name()})
		}
	}
	return "file", SaveCredentials(path, Credentials{APIURL: apiURL, Token: token})
}

// ForgetLogin removes the saved token, from the store and the file, and keeps
// the instance's address so `app2it login` can sign in to it again.
func ForgetLogin() error {
	path, err := DefaultCredentialsPath()
	if err != nil {
		return err
	}
	saved, err := LoadCredentials(path)
	if err != nil {
		return err
	}
	if saved.TokenStore != "" {
		if store := tokenStoreByName(saved.TokenStore); store != nil {
			if err := store.Delete(saved.APIURL); err != nil {
				return fmt.Errorf("remove the token from %s: %w", saved.TokenStore, err)
			}
		}
	}
	if saved.APIURL == "" {
		return os.Remove(path)
	}
	return SaveCredentials(path, Credentials{APIURL: saved.APIURL})
}

// savedToken reads the token for a saved login, moving a token kept in the
// file into the system's store when one is available.
func savedToken(path string, saved Credentials) (string, error) {
	if saved.TokenStore != "" {
		store := tokenStoreByName(saved.TokenStore)
		if store == nil {
			return "", fmt.Errorf("your token is saved in %s, which isn't available here; run `app2it login` again", saved.TokenStore)
		}
		token, err := store.Get(saved.APIURL)
		if err != nil || token == "" {
			return "", fmt.Errorf("couldn't read your token from %s (%v); run `app2it login` again", saved.TokenStore, err)
		}
		return token, nil
	}
	if saved.Token != "" && saved.APIURL != "" {
		if store := systemTokenStore(); store != nil && store.Set(saved.APIURL, saved.Token) == nil {
			if SaveCredentials(path, Credentials{APIURL: saved.APIURL, TokenStore: store.Name()}) == nil {
				fmt.Fprintf(os.Stderr, "Moved your saved token into %s.\n", store.Name())
			}
		}
	}
	return saved.Token, nil
}

// keychain uses the macOS `security` tool. The token goes in on stdin, through
// `security -i`, so it never appears in the process list.
type keychain struct{ path string }

func (keychain) Name() string { return "the macOS Keychain" }

func keychainAddCommand(account, token string) (string, error) {
	for _, v := range []string{account, token} {
		if v == "" || strings.ContainsAny(v, "\"\\\n\r") {
			return "", errors.New("value not safe to pass to the Keychain")
		}
	}
	return fmt.Sprintf("add-generic-password -U -s %s -a \"%s\" -w \"%s\"\n", keychainService, account, token), nil
}

func (k keychain) Set(account, token string) error {
	input, err := keychainAddCommand(account, token)
	if err != nil {
		return err
	}
	cmd := exec.Command(k.path, "-i")
	cmd.Stdin = strings.NewReader(input)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (k keychain) Get(account string) (string, error) {
	out, err := exec.Command(k.path, "find-generic-password", "-s", keychainService, "-a", account, "-w").Output()
	return strings.TrimSpace(string(out)), err
}

func (k keychain) Delete(account string) error {
	out, err := exec.Command(k.path, "delete-generic-password", "-s", keychainService, "-a", account).CombinedOutput()
	if err != nil && !bytes.Contains(out, []byte("could not be found")) {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// secretService uses `secret-tool` from libsecret. The token goes in on stdin.
type secretService struct{ path string }

func (secretService) Name() string { return "the Secret Service" }

func (s secretService) Set(account, token string) error {
	cmd := exec.Command(s.path, "store", "--label=app2it ("+account+")", "service", keychainService, "account", account)
	cmd.Stdin = strings.NewReader(token)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (s secretService) Get(account string) (string, error) {
	out, err := exec.Command(s.path, "lookup", "service", keychainService, "account", account).Output()
	return strings.TrimSpace(string(out)), err
}

func (s secretService) Delete(account string) error {
	return exec.Command(s.path, "clear", "service", keychainService, "account", account).Run()
}

// ResolveInstance builds a Client for a project's instance, such as the one in
// its Git remote. APP2IT_API_URL still wins. Otherwise the token comes from the
// saved login if it's for that instance, or from the system's store, which
// keeps a token for each instance logged in to. It never sends one instance's
// token to another.
func ResolveInstance(instance string) (*Client, error) {
	if Getenv("APP2IT_API_URL") != "" {
		return Resolve("")
	}
	path, err := DefaultCredentialsPath()
	if err != nil {
		return nil, err
	}
	saved, err := LoadCredentials(path)
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(saved.APIURL, instance) {
		return Resolve("")
	}
	if store := systemTokenStore(); store != nil {
		if token, err := store.Get(instance); err == nil && token != "" {
			return &Client{BaseURL: instance, Token: token}, nil
		}
	}
	host := strings.TrimPrefix(strings.TrimPrefix(instance, "https://"), "http://")
	if saved.APIURL == "" {
		return nil, fmt.Errorf("this project is on %s, and you're not logged in to it; run `app2it login %s`", instance, host)
	}
	return nil, fmt.Errorf("this project is on %s, but you're logged in to %s; run `app2it login %s`", instance, saved.APIURL, host)
}
