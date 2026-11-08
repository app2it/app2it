package client

import (
	"errors"
	"os"
	"strings"
	"testing"
)

// memoryStore stands in for the Keychain or Secret Service.
type memoryStore struct {
	tokens         map[string]string
	setErr, getErr error
}

func (m *memoryStore) Name() string { return "test store" }
func (m *memoryStore) Get(account string) (string, error) {
	if m.getErr != nil {
		return "", m.getErr
	}
	t, ok := m.tokens[account]
	if !ok {
		return "", errors.New("not found")
	}
	return t, nil
}
func (m *memoryStore) Set(account, token string) error {
	if m.setErr != nil {
		return m.setErr
	}
	m.tokens[account] = token
	return nil
}
func (m *memoryStore) Delete(account string) error { delete(m.tokens, account); return nil }

func withStore(t *testing.T, store *memoryStore) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	for _, k := range []string{"APP2IT_API_URL", "APP2IT_TOKEN", "APPIT_API_URL", "APPIT_TOKEN", "APP2IT_TOKEN_STORE", "APPIT_TOKEN_STORE"} {
		t.Setenv(k, "")
	}
	old := systemTokenStore
	systemTokenStore = func() TokenStore {
		if Getenv("APP2IT_TOKEN_STORE") == "file" || store == nil {
			return nil
		}
		return store
	}
	oldByName := tokenStoreByName
	tokenStoreByName = func(name string) TokenStore {
		if store != nil && name == store.Name() {
			return store
		}
		return nil
	}
	t.Cleanup(func() { systemTokenStore, tokenStoreByName = old, oldByName })
}

func savedFile(t *testing.T) string {
	t.Helper()
	path, _ := DefaultCredentialsPath()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestLoginGoesToTheSystemStore(t *testing.T) {
	store := &memoryStore{tokens: map[string]string{}}
	withStore(t, store)
	where, err := SaveLogin("https://api.apps.example.com", "app2it_secret")
	if err != nil || where != "test store" {
		t.Fatalf("SaveLogin = %q, %v", where, err)
	}
	if strings.Contains(savedFile(t), "app2it_secret") {
		t.Fatal("the token was written to the file as well")
	}
	c, err := Resolve("")
	if err != nil || c.BaseURL != "https://api.apps.example.com" || c.Token != "app2it_secret" {
		t.Fatalf("Resolve = %+v, %v", c, err)
	}
}

func TestLoginFallsBackToTheFile(t *testing.T) {
	store := &memoryStore{tokens: map[string]string{}, setErr: errors.New("keychain locked")}
	withStore(t, store)
	where, err := SaveLogin("https://api.apps.example.com", "app2it_secret")
	if err != nil || where != "file" {
		t.Fatalf("SaveLogin = %q, %v", where, err)
	}
	if c, err := Resolve(""); err != nil || c.Token != "app2it_secret" {
		t.Fatalf("Resolve = %+v, %v", c, err)
	}
}

func TestFileStoreCanBeForced(t *testing.T) {
	store := &memoryStore{tokens: map[string]string{}}
	withStore(t, store)
	t.Setenv("APP2IT_TOKEN_STORE", "file")
	if where, _ := SaveLogin("https://api.apps.example.com", "app2it_secret"); where != "file" || len(store.tokens) != 0 {
		t.Fatalf("forced file: saved to %q, store %v", where, store.tokens)
	}
	// A file login isn't moved while the file is forced.
	if _, err := Resolve(""); err != nil || len(store.tokens) != 0 {
		t.Fatalf("moved a forced file login: %v %v", err, store.tokens)
	}
}

func TestAFileLoginMovesToTheStore(t *testing.T) {
	store := &memoryStore{tokens: map[string]string{}}
	withStore(t, store)
	path, _ := DefaultCredentialsPath()
	if err := SaveCredentials(path, Credentials{APIURL: "https://api.apps.example.com", Token: "app2it_old"}); err != nil {
		t.Fatal(err)
	}
	c, err := Resolve("")
	if err != nil || c.Token != "app2it_old" {
		t.Fatalf("Resolve = %+v, %v", c, err)
	}
	if store.tokens["https://api.apps.example.com"] != "app2it_old" || strings.Contains(savedFile(t), "app2it_old") {
		t.Fatalf("not moved: store %v, file %s", store.tokens, savedFile(t))
	}
}

func TestAnUnreadableStoreSaysToLogInAgain(t *testing.T) {
	store := &memoryStore{tokens: map[string]string{}}
	withStore(t, store)
	if _, err := SaveLogin("https://api.apps.example.com", "app2it_secret"); err != nil {
		t.Fatal(err)
	}
	store.getErr = errors.New("user denied access")
	if _, err := Resolve(""); err == nil || !strings.Contains(err.Error(), "app2it login") {
		t.Fatalf("Resolve = %v", err)
	}
	// An environment token doesn't need the store at all.
	t.Setenv("APP2IT_TOKEN", "app2it_env")
	if c, err := Resolve(""); err != nil || c.Token != "app2it_env" {
		t.Fatalf("env token: %+v, %v", c, err)
	}
}

func TestForgetLoginKeepsTheInstance(t *testing.T) {
	store := &memoryStore{tokens: map[string]string{}}
	withStore(t, store)
	if _, err := SaveLogin("https://api.apps.example.com", "app2it_secret"); err != nil {
		t.Fatal(err)
	}
	if err := ForgetLogin(); err != nil {
		t.Fatal(err)
	}
	if len(store.tokens) != 0 {
		t.Fatal("token left in the store")
	}
	c, err := Resolve("")
	if err != nil || c.BaseURL != "https://api.apps.example.com" || c.Token != "" {
		t.Fatalf("after logout: %+v, %v", c, err)
	}
}

func TestKeychainInputRejectsUnsafeValues(t *testing.T) {
	if _, err := keychainAddCommand("https://api.apps.example.com", "app2it_ok"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][2]string{{"https://api\"x", "t"}, {"a", "tok\nen"}, {"a", `t"x`}, {"a", `t\x`}} {
		if _, err := keychainAddCommand(bad[0], bad[1]); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestResolveInstanceUsesTheProjectsInstance(t *testing.T) {
	store := &memoryStore{tokens: map[string]string{}}
	withStore(t, store)
	if _, err := SaveLogin("https://api.one.example.com", "app2it_one"); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveLogin("https://api.two.example.com", "app2it_two"); err != nil {
		t.Fatal(err)
	}
	// The saved login is now instance two, but the store still has instance one's token.
	c, err := ResolveInstance("https://api.one.example.com")
	if err != nil || c.BaseURL != "https://api.one.example.com" || c.Token != "app2it_one" {
		t.Fatalf("other instance from the store: %+v, %v", c, err)
	}
	if c, err := ResolveInstance("https://api.two.example.com"); err != nil || c.Token != "app2it_two" {
		t.Fatalf("saved instance: %+v, %v", c, err)
	}
	_, err = ResolveInstance("https://api.three.example.com")
	if err == nil || !strings.Contains(err.Error(), "app2it login api.three.example.com") {
		t.Fatalf("unknown instance: %v", err)
	}
	// APP2IT_API_URL wins over the project.
	t.Setenv("APP2IT_API_URL", "https://api.two.example.com")
	if c, err := ResolveInstance("https://api.one.example.com"); err != nil || c.BaseURL != "https://api.two.example.com" {
		t.Fatalf("env override: %+v, %v", c, err)
	}
}

func TestResolveInstanceWithAFileLoginRefusesAnotherInstance(t *testing.T) {
	withStore(t, nil)
	if _, err := SaveLogin("https://api.one.example.com", "app2it_one"); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveInstance("https://api.two.example.com"); err == nil || !strings.Contains(err.Error(), "you're logged in to https://api.one.example.com") {
		t.Fatalf("err = %v", err)
	}
}
