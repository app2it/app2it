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
	"strconv"
	"strings"
	"time"

	"github.com/app2it/app2it/pkg/auth"
	"github.com/app2it/app2it/pkg/buildvm"
	"github.com/app2it/app2it/pkg/codebuild"
)

// Daemon environment maps, keyed by daemon name as the installer expects.
type Config map[string]map[string]string

const (
	ControlPlane = "control-plane"
	GitServer    = "git-server"

	// DefaultDatabasePrefix names the databases and roles of a new
	// installation. An existing installation keeps its own through the
	// database_name_prefix Terraform variable.
	DefaultDatabasePrefix = "app2it"
)

// MetadataRole owns the control plane's metadata database (dbprov.EnsureMetadata).
func MetadataRole(prefix string) string { return prefix + "_metadata" }

// MetadataDatabase is the control plane's metadata database.
func MetadataDatabase(prefix string) string { return prefix + "_control_plane" }

var databasePrefixPattern = regexp.MustCompile(`^[a-z][a-z0-9]{0,15}$`)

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
	// Single sign-on. Empty values keep the current
	// settings; DisableSSO removes them.
	OIDCIssuerURL         string
	OIDCClientID          string
	OIDCClientSecret      string
	DisableSSO            bool
	SSOBrowserIdleTimeout string
	SSOBrowserMaxLifetime string
	// GitHub App. Empty values keep the current settings;
	// DisableGitHub removes them. The private key is stored base64-encoded
	// (systemd environment files cannot hold PEM line breaks).
	GitHubAppID         string
	GitHubAppPrivateKey []byte
	GitHubWebhookSecret string
	GitHubAPIURL        string
	GitHubWebURL        string
	DisableGitHub       bool
	// Deploy check modes: off, report or block. Empty keeps the current mode,
	// or the default on a first install.
	CheckSecrets      string
	CheckDependencies string
	CheckSignIn       string
	CheckOwner        string
	// PreviewRuntimes is allow or refuse. Empty keeps the current setting, or
	// refuse on a first install.
	PreviewRuntimes string
	// TokenMaxLifetime is the longest a new API token may last, such as 720h,
	// or none to remove the maximum. Empty keeps the current setting.
	TokenMaxLifetime string
}

// terraformKeys are the control_plane_env output entries the host accepts;
// anything else is refused so a mistaken file cannot override fixed settings.
var terraformKeys = map[string]bool{
	"DEPLOYER": true, "ARTIFACT_STORE": true, "AWS_REGION": true, "AWS_ARTIFACT_BUCKET": true, "AWS_PAGES_BUCKET": true,
	"AWS_EXECUTION_ROLE_ARN": true, "SECRETS_KMS_KEY_ID": true, "AWS_APPS_KMS_KEY_ARN": true, "TENANT_DB_HOST": true,
	"TENANT_DB_SECRET_ARN": true, "TENANT_DB_SSLMODE": true, "TENANT_DB_CONNECTION_LIMIT": true, "LAMBDA_NETWORK_CONNECTOR_ARN": true,
	"CLOUDFRONT_DISTRIBUTION_ARN": true, "CLOUDFRONT_KEY_VALUE_STORE_ARN": true,
	"CLOUDFRONT_WILDCARD_DOMAIN": true, "LOG_FORWARDER_ARN": true, "LOG_OWNER_ACCOUNT": true,
	"GIT_BACKUP_BUCKET": true, "AUDIT_LOG_GROUP": true,
	"BUILD_EXECUTOR": true, "BUILD_EC2_INSTALLATION": true, "BUILD_EC2_AMI": true,
	"BUILD_EC2_INSTANCE_TYPE": true, "BUILD_EC2_SUBNET_ID": true,
	"BUILD_EC2_SECURITY_GROUP_ID": true, "BUILD_EC2_DISK_GIB": true, "BUILD_EC2_PROXY_URL": true,
	"BUILD_CODEBUILD_PROJECT": true, "BUILD_CODEBUILD_BUCKET": true, "BUILD_CODEBUILD_TRANSFER_ROLE_ARN": true,
	"PROJECT_EXECUTION_ROLE_PREFIX": true, "PROJECT_EXECUTION_BOUNDARY_ARN": true,
	"APP2IT_FUNCTION_PREFIX": true, "APP2IT_APP_LOG_RETENTION_DAYS": true, "APP2IT_DATABASE_PREFIX": true,
	"BUILD_MEMORY": true,
}

// codeBuildConcurrency is how many builds run at once on CodeBuild. Containers
// run one at a time because they share the host's CPU and memory.
const codeBuildConcurrency = "4"

var buildMemoryPattern = regexp.MustCompile(`^[1-9][0-9]*[MG]$`)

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
	for _, key := range []string{"AWS_ARTIFACT_BUCKET", "SECRETS_KMS_KEY_ID", "AWS_APPS_KMS_KEY_ARN", "TENANT_DB_HOST", "TENANT_DB_SECRET_ARN", "LAMBDA_NETWORK_CONNECTOR_ARN", "GIT_BACKUP_BUCKET"} {
		if tf[key] == "" {
			return nil, fmt.Errorf("terraform environment lacks %s (enable databases, hosting and the operator policy)", key)
		}
	}
	if tf["PROJECT_EXECUTION_ROLE_PREFIX"] == "" && tf["AWS_EXECUTION_ROLE_ARN"] == "" {
		return nil, errors.New("terraform environment has no role for apps (enable hosting)")
	}
	public, err := url.Parse(opts.PublicURL)
	if err != nil || public.Scheme != "https" || public.Host == "" || (public.Path != "" && public.Path != "/") {
		return nil, errors.New("public URL must be an https origin such as https://api.example.com")
	}
	// Once the first admin has taken over (Retire), the configuration never
	// gets a bootstrap admin again, so no email is needed.
	retired := existing != nil && !HasBootstrapAdmin(existing)
	if opts.AdminEmail == "" && existing != nil {
		// A rerun, such as configure.sh after an apply, keeps the saved email.
		opts.AdminEmail = existing[ControlPlane]["APP2IT_BOOTSTRAP_ADMIN_EMAIL"]
	}
	if !retired && !emailPattern.MatchString(opts.AdminEmail) {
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
	internal := keep(old["APP2IT_INTERNAL_TOKEN"], 32, randomSecret)
	adminToken := old["APP2IT_BOOTSTRAP_ADMIN_TOKEN"]
	if !retired && auth.ValidateToken(adminToken) != nil {
		adminToken = auth.NewToken()
	}
	prefix := tf["APP2IT_DATABASE_PREFIX"]
	if prefix == "" {
		prefix = DefaultDatabasePrefix
	}
	if !databasePrefixPattern.MatchString(prefix) {
		return nil, errors.New("database prefix must be a lowercase letter followed by up to 15 lowercase letters or digits")
	}
	password := ""
	if u, err := url.Parse(old["DATABASE_URL"]); err == nil && u.User != nil && u.User.Username() == MetadataRole(prefix) {
		password, _ = u.User.Password()
	}
	password = keep(password, 32, randomSecret)
	dsn := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(MetadataRole(prefix), password),
		Host:     tf["TENANT_DB_HOST"] + ":5432",
		Path:     "/" + MetadataDatabase(prefix),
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
		"APP_ENV":                      "production",
		"STORE_DRIVER":                 "postgres",
		"BUILD_EXECUTOR":               "container",
		"DEPLOYER":                     "lambdaweb",
		"ARTIFACT_STORE":               "s3",
		"BUILD_CONCURRENCY":            "1",
		"BUILD_WORK_DIR":               "/var/lib/app2it/builds",
		"HTTP_PORT":                    "4000",
		"GIT_SERVER_URL":               "http://127.0.0.1:8080",
		"GIT_PUBLIC_URL":               origin,
		"TENANT_DB_SSLMODE":            "require",
		"DATABASE_URL":                 dsn.String(),
		"APP2IT_DATABASE_PREFIX":       prefix,
		"APP2IT_INTERNAL_TOKEN":        internal,
		"APP2IT_BOOTSTRAP_ADMIN_EMAIL": opts.AdminEmail,
		"APP2IT_BOOTSTRAP_ADMIN_TOKEN": adminToken,
	} {
		cp[k] = v
	}
	if retired {
		delete(cp, "APP2IT_BOOTSTRAP_ADMIN_EMAIL")
		delete(cp, "APP2IT_BOOTSTRAP_ADMIN_TOKEN")
	}
	if m := tf["BUILD_MEMORY"]; m != "" && !buildMemoryPattern.MatchString(m) {
		return nil, errors.New("BUILD_MEMORY must be a whole number of megabytes or gigabytes, such as 2G")
	}
	switch tf["BUILD_EXECUTOR"] {
	case "", "container":
	case "codebuild":
		vm := codebuild.Config{Project: tf["BUILD_CODEBUILD_PROJECT"], Bucket: tf["BUILD_CODEBUILD_BUCKET"], TransferRoleARN: tf["BUILD_CODEBUILD_TRANSFER_ROLE_ARN"],
			AgentPath: "build-agent", WorkspaceLimit: buildvm.DefaultWorkspaceLimit} // the agent ships beside the control plane
		if err := vm.Validate(); err != nil {
			return nil, err
		}
		cp["BUILD_EXECUTOR"] = "codebuild"
		cp["BUILD_CONCURRENCY"] = codeBuildConcurrency
	case "ec2":
		// Validate the same configuration as the daemon before writing the secret.
		var disk int
		if _, err := fmt.Sscan(tf["BUILD_EC2_DISK_GIB"], &disk); err != nil {
			return nil, errors.New("invalid EC2 build disk")
		}
		vm := buildvm.Config{Installation: tf["BUILD_EC2_INSTALLATION"], AMI: tf["BUILD_EC2_AMI"], InstanceType: tf["BUILD_EC2_INSTANCE_TYPE"], SubnetID: tf["BUILD_EC2_SUBNET_ID"], SecurityGroupID: tf["BUILD_EC2_SECURITY_GROUP_ID"], DiskGiB: int32(disk), WorkspaceLimit: buildvm.DefaultWorkspaceLimit, ProxyURL: tf["BUILD_EC2_PROXY_URL"]}
		if err := vm.Validate(); err != nil {
			return nil, err
		}
		cp["BUILD_EXECUTOR"] = "ec2"
	default:
		return nil, errors.New("hosted builds must use container, codebuild or ec2")
	}
	cp["APP2IT_PUBLIC_URL"] = origin
	if err := setGitHub(cp, existing[ControlPlane], opts); err != nil {
		return nil, err
	}
	if err := setSSO(cp, existing[ControlPlane], opts); err != nil {
		return nil, err
	}
	if err := setPreviewRuntimes(cp, existing, opts); err != nil {
		return nil, err
	}
	if err := setTokenLifetime(cp, existing, opts); err != nil {
		return nil, err
	}
	if err := setChecks(cp, existing, opts); err != nil {
		return nil, err
	}
	if opts.LogIngestToken != "" {
		cp["LOG_INGEST_TOKEN"] = opts.LogIngestToken
	} else {
		delete(cp, "LOG_OWNER_ACCOUNT")
	}
	return Config{
		ControlPlane: cp,
		GitServer: {
			"APP_ENV":               "production",
			"GIT_HTTP_PORT":         "8080",
			"GIT_REPOS_ROOT":        "/var/lib/app2it-git/repos",
			"CONTROL_PLANE_URL":     "http://127.0.0.1:4000",
			"APP2IT_INTERNAL_TOKEN": internal,
			"AWS_REGION":            tf["AWS_REGION"],
			"GIT_BACKUP_BUCKET":     tf["GIT_BACKUP_BUCKET"],
		},
	}, nil
}

// setSSO writes the single sign-on settings into cp: the options, falling
// back to the previous configuration old, unless disabled.
func setSSO(cp, old map[string]string, opts Options) error {
	if err := setBrowserPolicy(cp, old, opts); err != nil {
		return err
	}
	if opts.DisableSSO {
		return nil
	}
	pick := func(key, v string) string {
		if v != "" {
			return v
		}
		return old[key]
	}
	issuer := pick("OIDC_ISSUER_URL", opts.OIDCIssuerURL)
	id := pick("OIDC_CLIENT_ID", opts.OIDCClientID)
	secret := pick("OIDC_CLIENT_SECRET", opts.OIDCClientSecret)
	if issuer == "" && id == "" && secret == "" {
		return nil
	}
	u, err := url.Parse(issuer)
	if err != nil || u.Scheme != "https" || u.Host == "" || id == "" || secret == "" {
		return errors.New("single sign-on needs an https issuer URL, a client ID and a client secret")
	}
	cp["OIDC_ISSUER_URL"], cp["OIDC_CLIENT_ID"], cp["OIDC_CLIENT_SECRET"] = issuer, id, secret

	return nil
}

// setGitHub writes the GitHub App settings into cp: the options, falling back
// to the previous configuration old, unless disabled.
func setGitHub(cp, old map[string]string, opts Options) error {
	if opts.DisableGitHub {
		return nil
	}
	pick := func(key, v string) string {
		if v != "" {
			return v
		}
		return old[key]
	}
	key := old["GITHUB_APP_PRIVATE_KEY"]
	if len(opts.GitHubAppPrivateKey) > 0 {
		key = base64.StdEncoding.EncodeToString(opts.GitHubAppPrivateKey)
	}
	id, secret := pick("GITHUB_APP_ID", opts.GitHubAppID), pick("GITHUB_WEBHOOK_SECRET", opts.GitHubWebhookSecret)
	if id == "" && key == "" && secret == "" {
		return nil
	}
	if n, err := strconv.ParseInt(id, 10, 64); err != nil || n <= 0 || key == "" || len(secret) < 20 {
		return errors.New("the GitHub App needs an App ID, its private key file and a webhook secret of at least 20 characters")
	}
	cp["GITHUB_APP_ID"], cp["GITHUB_APP_PRIVATE_KEY"], cp["GITHUB_WEBHOOK_SECRET"] = id, key, secret
	for env, v := range map[string]string{"GITHUB_API_URL": pick("GITHUB_API_URL", opts.GitHubAPIURL), "GITHUB_WEB_URL": pick("GITHUB_WEB_URL", opts.GitHubWebURL)} {
		if v == "" {
			continue
		}
		if u, err := url.Parse(v); err != nil || u.Scheme != "https" || u.Host == "" {
			return fmt.Errorf("%s must be an https URL", env)
		}
		cp[env] = v
	}
	return nil
}

// HasBootstrapAdmin reports whether c still carries the bootstrap admin
// token, which the control plane uses to create the first admin.
func HasBootstrapAdmin(c Config) bool {
	return c[ControlPlane]["APP2IT_BOOTSTRAP_ADMIN_TOKEN"] != ""
}

// Retire returns a copy of c without the bootstrap admin email and token.
// Run it after the first admin has a token of their own and the bootstrap
// token is revoked; later Builds keep it retired.
func Retire(c Config) Config {
	out := Config{}
	for daemon, env := range c {
		copied := map[string]string{}
		for k, v := range env {
			copied[k] = v
		}
		out[daemon] = copied
	}
	delete(out[ControlPlane], "APP2IT_BOOTSTRAP_ADMIN_EMAIL")
	delete(out[ControlPlane], "APP2IT_BOOTSTRAP_ADMIN_TOKEN")
	return out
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

// Browser policy survives SSO disable/re-enable and may be prepared before SSO.
func setBrowserPolicy(cp, old map[string]string, opts Options) error {
	pick := func(key, value string) string {
		if value != "" {
			return value
		}
		return old[key]
	}
	idleSetting := pick("SSO_BROWSER_IDLE_TIMEOUT", opts.SSOBrowserIdleTimeout)
	maximumSetting := pick("SSO_BROWSER_MAX_LIFETIME", opts.SSOBrowserMaxLifetime)
	idle, maximum := time.Hour, 24*time.Hour
	var err error
	if idleSetting != "" {
		idle, err = time.ParseDuration(idleSetting)
		if err != nil {
			return fmt.Errorf("browser idle timeout: %w", err)
		}
		cp["SSO_BROWSER_IDLE_TIMEOUT"] = idleSetting
	}
	if maximumSetting != "" {
		maximum, err = time.ParseDuration(maximumSetting)
		if err != nil {
			return fmt.Errorf("browser maximum lifetime: %w", err)
		}
		cp["SSO_BROWSER_MAX_LIFETIME"] = maximumSetting
	}
	if idle < time.Second || idle > maximum || maximum > 7*24*time.Hour {
		return errors.New("browser sessions require 1s <= idle <= maximum <= 168h")
	}
	return nil
}

// setPreviewRuntimes sets whether apps may use Lambda runtimes AWS still calls
// a preview.
func setPreviewRuntimes(cp map[string]string, existing Config, opts Options) error {
	const key = "APP2IT_PREVIEW_RUNTIMES"
	switch v := opts.PreviewRuntimes; v {
	case "":
		if have := existing[ControlPlane][key]; have != "" {
			cp[key] = have
		}
	case "allow", "refuse":
		cp[key] = v
	default:
		return fmt.Errorf("preview runtimes %q: use allow or refuse", v)
	}
	return nil
}

// setTokenLifetime sets the longest a new API token may last.
func setTokenLifetime(cp map[string]string, existing Config, opts Options) error {
	const key = "APP2IT_TOKEN_MAX_LIFETIME"
	switch v := opts.TokenMaxLifetime; v {
	case "":
		if have := existing[ControlPlane][key]; have != "" {
			cp[key] = have
		}
	case "none":
	default:
		if d, err := time.ParseDuration(v); err != nil || d < 24*time.Hour || d > 366*24*time.Hour {
			return fmt.Errorf("token maximum lifetime %q: use a duration from 24h to 8784h, or none", v)
		}
		cp[key] = v
	}
	return nil
}

// setChecks sets an installation's deploy check modes. A first install starts
// blocking; an existing one keeps what it has, and with no setting stays in
// report mode, so an upgrade never starts blocking deploys. Options set
// a mode explicitly. Sign-in can only block with single sign-on, because the
// control plane refuses to start otherwise.
func setChecks(cp map[string]string, existing Config, opts Options) error {
	keys := []string{"APP2IT_CHECK_SECRETS", "APP2IT_CHECK_DEPENDENCIES", "APP2IT_CHECK_SIGNIN", "APP2IT_CHECK_OWNER"}
	if existing != nil {
		for _, k := range keys {
			if v := existing[ControlPlane][k]; v != "" {
				cp[k] = v
			}
		}
	} else {
		cp["APP2IT_CHECK_SECRETS"] = "block"
		cp["APP2IT_CHECK_DEPENDENCIES"] = "block"
		cp["APP2IT_CHECK_OWNER"] = "block"
		if cp["OIDC_ISSUER_URL"] != "" { // sign-in protection depends on single sign-on
			cp["APP2IT_CHECK_SIGNIN"] = "block"
		} else {
			cp["APP2IT_CHECK_SIGNIN"] = "report"
		}
	}
	for key, mode := range map[string]string{"APP2IT_CHECK_SECRETS": opts.CheckSecrets, "APP2IT_CHECK_DEPENDENCIES": opts.CheckDependencies, "APP2IT_CHECK_SIGNIN": opts.CheckSignIn, "APP2IT_CHECK_OWNER": opts.CheckOwner} {
		if mode == "" {
			continue
		}
		if mode != "off" && mode != "report" && mode != "block" {
			return fmt.Errorf("deploy check mode %q: use off, report or block", mode)
		}
		cp[key] = mode
	}
	if cp["APP2IT_CHECK_SIGNIN"] == "block" && cp["OIDC_ISSUER_URL"] == "" {
		return errors.New("the sign-in check can only block with single sign-on configured: set it up, or use --check-signin report")
	}
	return nil
}
