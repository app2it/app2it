package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// DefaultAPIURL is used when no API URL is configured anywhere.
const DefaultAPIURL = "http://localhost:4000"

// Credentials are what `app2it login` saves.
type Credentials struct {
	APIURL string `json:"api_url"`
	Token  string `json:"token"`
}

// DefaultCredentialsPath returns <user config dir>/app2it/credentials.json. A
// login saved under the product's earlier name stays in use at that path.
func DefaultCredentialsPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("find config directory: %w", err)
	}
	path := filepath.Join(dir, "app2it", "credentials.json")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		earlier := filepath.Join(dir, "app2it", "credentials.json")
		if _, err := os.Stat(earlier); err == nil {
			return earlier, nil
		}
	}
	return path, nil
}

// LoadCredentials reads path. A missing file yields empty credentials.
func LoadCredentials(path string) (Credentials, error) {
	var c Credentials
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, fmt.Errorf("read credentials: %w", err)
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return c, fmt.Errorf("parse %s: %w", path, err)
	}
	return c, nil
}

// SaveCredentials writes c to path, readable only by the current user.
func SaveCredentials(path string, c Credentials) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("write credentials: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("write credentials: %w", err)
	}
	return nil
}

// Resolve builds a Client from, in order of precedence: apiURL (a flag),
// the APP2IT_API_URL and APP2IT_TOKEN environment variables, the saved
// credentials file, and DefaultAPIURL.
func Resolve(apiURL string) (*Client, error) {
	path, err := DefaultCredentialsPath()
	if err != nil {
		return nil, err
	}
	saved, err := LoadCredentials(path)
	if err != nil {
		return nil, err
	}
	c := &Client{BaseURL: firstNonEmpty(apiURL, Getenv("APP2IT_API_URL"), saved.APIURL, DefaultAPIURL)}
	c.Token = firstNonEmpty(Getenv("APP2IT_TOKEN"), saved.Token)
	return c, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// Getenv reads a CLI setting. APP2IT_X falls back to the earlier APPIT_X, so
// existing scripts keep working.
func Getenv(key string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	if rest, ok := strings.CutPrefix(key, "APP2IT_"); ok {
		return os.Getenv("APPIT_" + rest)
	}
	return ""
}
