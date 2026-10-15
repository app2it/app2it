// Package hostconfig generates the daemon environment maps stored in the
// hosted control plane's Secrets Manager configuration secret. The host
// installer (scripts/install-control-plane.sh) turns each map into a
// root-only systemd EnvironmentFile. Generated credentials are preserved
// across regenerations so reruns never lock out the metadata role or the
// bootstrap admin.
package hostconfig

import (
	"bufio"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"

	"github.com/appit-platform/appit/pkg/auth"
)

// Daemon environment maps, keyed by daemon name as the installer expects.
type Config map[string]map[string]string

const (
	ControlPlane = "control-plane"
	GitServer    = "git-server"

	// MetadataRole owns the appit_control_plane database (dbprov.EnsureMetadata).
	MetadataRole     = "appit_metadata"
	MetadataDatabase = "appit_control_plane"
)

// Options are the operator inputs besides the Terraform environment.
type Options struct {
	// PublicURL is the HTTPS origin of the load balancer (control_plane_public_url).
	PublicURL string
	// AdminEmail seeds the bootstrap admin on the first start.
	AdminEmail string
	// LogIngestToken, when set, enables POST /internal/logs; it must match
	// the log forwarder's secret.
	LogIngestToken string
	// Rotate discards the existing generated credentials (internal token,
	// metadata password, bootstrap admin token) and generates new ones.
	Rotate bool
}

// terraformKeys are the control_plane_env output entries the host accepts;
// anything else is refused so a mistaken file cannot override fixed settings.
var terraformKeys = map[string]bool{
	"DEPLOYER": true, "ARTIFACT_STORE": true, "AWS_REGION": true, "AWS_ARTIFACT_BUCKET": true,
	"AWS_EXECUTION_ROLE_ARN": true, "SECRETS_KMS_KEY_ID": true, "TENANT_DB_HOST": true,
	"AURORA_MASTER_SECRET_ARN": true, "TENANT_DB_SSLMODE": true, "LAMBDA_NETWORK_CONNECTOR_ARN": true,
	"CLOUDFRONT_DISTRIBUTION_ARN": true, "CLOUDFRONT_KEY_VALUE_STORE_ARN": true,
	"CLOUDFRONT_WILDCARD_DOMAIN": true, "LOG_FORWARDER_ARN": true, "LOG_OWNER_ACCOUNT": true,
	"GIT_BACKUP_BUCKET": true,
}

// ParseEnv reads KEY=VALUE lines (terraform output -raw control_plane_env).
func ParseEnv(r io.Reader) (map[string]string, error) {
	env := map[string]string{}
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || !terraformKeys[key] {
			return nil, fmt.Errorf("unexpected Terraform environment entry %q", key)
		}
		env[key] = value
	}
	return env, scanner.Err()
}

var emailPattern = regexp.MustCompile(`^[^@\s]+@[^@\s]+$`)

// Build returns the hosted configuration: fixed production settings, the
// Terraform environment, and credentials from existing (a previous
// configuration, possibly nil) or newly generated ones.
func Build(tf map[string]string, existing Config, opts Options) (Config, error) {
	for _, key := range []string{"AWS_ARTIFACT_BUCKET", "AWS_EXECUTION_ROLE_ARN", "SECRETS_KMS_KEY_ID", "TENANT_DB_HOST", "AURORA_MASTER_SECRET_ARN", "LAMBDA_NETWORK_CONNECTOR_ARN", "GIT_BACKUP_BUCKET"} {
		if tf[key] == "" {
			return nil, fmt.Errorf("terraform environment lacks %s (enable databases, hosting and the operator policy)", key)
		}
	}
	public, err := url.Parse(opts.PublicURL)
	if err != nil || public.Scheme != "https" || public.Host == "" || (public.Path != "" && public.Path != "/") {
		return nil, errors.New("public URL must be an https origin such as https://api.example.com")
	}
	if !emailPattern.MatchString(opts.AdminEmail) {
		return nil, errors.New("a bootstrap admin email is required")
	}
	if opts.LogIngestToken != "" && len(opts.LogIngestToken) < 32 {
		return nil, errors.New("log ingest token must contain at least 32 characters")
	}
	if opts.LogIngestToken != "" && tf["LOG_OWNER_ACCOUNT"] == "" {
		return nil, errors.New("log ingestion requires LOG_OWNER_ACCOUNT from an enabled log forwarder")
	}

	old := existing[ControlPlane]
	if opts.Rotate {
		old = nil
	}
	internal := keep(old["APPIT_INTERNAL_TOKEN"], 32, randomSecret)
	adminToken := old["APPIT_BOOTSTRAP_ADMIN_TOKEN"]
	if auth.ValidateToken(adminToken) != nil {
		adminToken = auth.NewToken()
	}
	password := ""
	if u, err := url.Parse(old["DATABASE_URL"]); err == nil && u.User != nil && u.User.Username() == MetadataRole {
		password, _ = u.User.Password()
	}
	password = keep(password, 32, randomSecret)
	dsn := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(MetadataRole, password),
		Host:     tf["TENANT_DB_HOST"] + ":5432",
		Path:     "/" + MetadataDatabase,
		RawQuery: "sslmode=require",
	}
	origin := public.Scheme + "://" + public.Host

	cp := map[string]string{}
	for k, v := range tf {
		if k != "GIT_BACKUP_BUCKET" {
			cp[k] = v
		}
	}
	for k, v := range map[string]string{
		"APP_ENV":                     "production",
		"STORE_DRIVER":                "postgres",
		"BUILD_EXECUTOR":              "container",
		"DEPLOYER":                    "lambdaweb",
		"ARTIFACT_STORE":              "s3",
		"BUILD_CONCURRENCY":           "1",
		"BUILD_WORK_DIR":              "/var/lib/appit/builds",
		"HTTP_PORT":                   "4000",
		"GIT_SERVER_URL":              "http://127.0.0.1:8080",
		"GIT_PUBLIC_URL":              origin,
		"TENANT_DB_SSLMODE":           "require",
		"DATABASE_URL":                dsn.String(),
		"APPIT_INTERNAL_TOKEN":        internal,
		"APPIT_BOOTSTRAP_ADMIN_EMAIL": opts.AdminEmail,
		"APPIT_BOOTSTRAP_ADMIN_TOKEN": adminToken,
	} {
		cp[k] = v
	}
	if opts.LogIngestToken != "" {
		cp["LOG_INGEST_TOKEN"] = opts.LogIngestToken
	} else {
		delete(cp, "LOG_OWNER_ACCOUNT")
	}
	return Config{
		ControlPlane: cp,
		GitServer: {
			"APP_ENV":              "production",
			"GIT_HTTP_PORT":        "8080",
			"GIT_REPOS_ROOT":       "/var/lib/appit-git/repos",
			"CONTROL_PLANE_URL":    "http://127.0.0.1:4000",
			"APPIT_INTERNAL_TOKEN": internal,
			"AWS_REGION":           tf["AWS_REGION"],
			"GIT_BACKUP_BUCKET":    tf["GIT_BACKUP_BUCKET"],
		},
	}, nil
}

func keep(value string, minLen int, generate func() string) string {
	if len(value) >= minLen {
		return value
	}
	return generate()
}

// NewToken returns a random credential suitable for LOG_INGEST_TOKEN.
func NewToken() string { return randomSecret() }

// randomSecret is 32 random bytes, URL-safe base64 (43 characters).
func randomSecret() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
