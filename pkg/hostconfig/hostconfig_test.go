package hostconfig

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/internal/config"

	"github.com/app2it/app2it/pkg/github"
)

const terraformEnv = `DEPLOYER=lambdaweb
ARTIFACT_STORE=s3
AWS_REGION=us-east-1
AWS_ARTIFACT_BUCKET=app2it-dev-artifacts
AWS_EXECUTION_ROLE_ARN=arn:aws:iam::123456789012:role/app2it-dev-execution
SECRETS_KMS_KEY_ID=arn:aws:kms:us-east-1:123456789012:key/abc
AWS_APPS_KMS_KEY_ARN=arn:aws:kms:us-east-1:123456789012:key/apps
TENANT_DB_HOST=app2it-dev-aurora.cluster-x.us-east-1.rds.amazonaws.com
TENANT_DB_SECRET_ARN=arn:aws:secretsmanager:us-east-1:123456789012:secret:rds!cluster-x
TENANT_DB_SSLMODE=require
LAMBDA_NETWORK_CONNECTOR_ARN=arn:aws:lambda:us-east-1:123456789012:network-connector:app2it-dev-web:1
CLOUDFRONT_DISTRIBUTION_ARN=arn:aws:cloudfront::123456789012:distribution/E1
CLOUDFRONT_KEY_VALUE_STORE_ARN=arn:aws:cloudfront::123456789012:key-value-store/k
CLOUDFRONT_WILDCARD_DOMAIN=example.net
LOG_FORWARDER_ARN=arn:aws:lambda:us-east-1:123456789012:function:app2it-dev-log-forwarder
LOG_OWNER_ACCOUNT=123456789012
GIT_BACKUP_BUCKET=app2it-dev-repos-1
AUDIT_LOG_GROUP=/app2it-dev/audit
`

func parse(t *testing.T) map[string]string {
	t.Helper()
	tf, err := ParseEnv(strings.NewReader(terraformEnv))
	if err != nil {
		t.Fatal(err)
	}
	return tf
}

var opts = Options{PublicURL: "https://api.example.net", AdminEmail: "ops@example.net", LogIngestToken: strings.Repeat("l", 40)}

// loadsAs applies an environment map and validates it like the daemon does.
func loadsAs(t *testing.T, env map[string]string) *config.Config {
	t.Helper()
	for k, v := range env {
		t.Setenv(k, v)
	}
	cfg := config.Load()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("hosted control plane would refuse to start: %v", err)
	}
	return cfg
}

func TestBuildProducesValidProductionConfig(t *testing.T) {
	c, err := Build(parse(t), nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	cp, git := c[ControlPlane], c[GitServer]
	cfg := loadsAs(t, cp)
	if cfg.AppEnv != "production" || cfg.BuildConcurrency != 1 || cfg.GitPublicURL != "https://api.example.net" || cfg.LogIngestToken == "" {
		t.Errorf("config = %+v", cfg)
	}
	u, err := url.Parse(cp["DATABASE_URL"])
	if err != nil {
		t.Fatal(err)
	}
	pw, _ := u.User.Password()
	if u.User.Username() != "app2it_metadata" || len(pw) < 32 || u.Path != "/app2it_control_plane" || u.Query().Get("sslmode") != "require" ||
		u.Host != "app2it-dev-aurora.cluster-x.us-east-1.rds.amazonaws.com:5432" {
		t.Errorf("DATABASE_URL user=%s host=%s path=%s query=%s", u.User.Username(), u.Host, u.Path, u.RawQuery)
	}
	if git["GIT_BACKUP_BUCKET"] != "app2it-dev-repos-1" || cp["GIT_BACKUP_BUCKET"] != "" {
		t.Error("backup bucket not given to the git server only")
	}
	if git["APP2IT_INTERNAL_TOKEN"] != cp["APP2IT_INTERNAL_TOKEN"] || len(git["APP2IT_INTERNAL_TOKEN"]) < 32 {
		t.Error("daemons do not share a strong internal token")
	}
	for k := range git {
		if k == "DATABASE_URL" || strings.Contains(k, "BOOTSTRAP") || k == "TENANT_DB_SECRET_ARN" {
			t.Errorf("git server receives control-plane credential %s", k)
		}
	}
}

// configure.sh reruns host-config without --admin-email; the saved one is kept.
func TestBuildKeepsTheSavedAdminEmail(t *testing.T) {
	first, err := Build(parse(t), nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Build(parse(t), first, Options{PublicURL: "https://api.example.net"})
	if err != nil {
		t.Fatal(err)
	}
	if got := again[ControlPlane]["APP2IT_BOOTSTRAP_ADMIN_EMAIL"]; got != "ops@example.net" {
		t.Fatalf("admin email = %q", got)
	}
	if _, err := Build(parse(t), nil, Options{PublicURL: "https://api.example.net"}); err == nil {
		t.Fatal("a first install without an admin email was accepted")
	}
}

func TestBuildPreservesGeneratedCredentials(t *testing.T) {
	first, err := Build(parse(t), nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Build(parse(t), first, Options{PublicURL: "https://api.example.net/", AdminEmail: "ops@example.net"})
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"DATABASE_URL", "APP2IT_INTERNAL_TOKEN", "APP2IT_BOOTSTRAP_ADMIN_TOKEN"} {
		if again[ControlPlane][k] != first[ControlPlane][k] {
			t.Errorf("%s changed on regeneration", k)
		}
	}
	// Without an ingest token, log ingestion is off rather than half-configured.
	if _, ok := again[ControlPlane]["LOG_OWNER_ACCOUNT"]; ok {
		t.Error("LOG_OWNER_ACCOUNT kept without LOG_INGEST_TOKEN")
	}
	loadsAs(t, again[ControlPlane])

	rotateOpts := opts
	rotateOpts.Rotate = true
	rotated, err := Build(parse(t), first, rotateOpts)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"DATABASE_URL", "APP2IT_INTERNAL_TOKEN", "APP2IT_BOOTSTRAP_ADMIN_TOKEN"} {
		if rotated[ControlPlane][k] == first[ControlPlane][k] {
			t.Errorf("%s kept despite Rotate", k)
		}
	}
	if rotated[GitServer]["APP2IT_INTERNAL_TOKEN"] != rotated[ControlPlane]["APP2IT_INTERNAL_TOKEN"] {
		t.Error("rotated daemons do not share the internal token")
	}

	other, _ := Build(parse(t), nil, opts)
	if other[ControlPlane]["APP2IT_INTERNAL_TOKEN"] == first[ControlPlane]["APP2IT_INTERNAL_TOKEN"] {
		t.Error("fresh configurations share a token")
	}
}

func TestBuildRejectsUnsafeInputs(t *testing.T) {
	if _, err := ParseEnv(strings.NewReader("APP_ENV=development\n")); err == nil {
		t.Error("Terraform environment overrode a fixed setting")
	}
	tf := parse(t)
	for name, o := range map[string]Options{
		"http":        {PublicURL: "http://api.example.net", AdminEmail: "ops@example.net"},
		"path":        {PublicURL: "https://api.example.net/x", AdminEmail: "ops@example.net"},
		"no email":    {PublicURL: "https://api.example.net"},
		"short token": {PublicURL: "https://api.example.net", AdminEmail: "ops@example.net", LogIngestToken: "short"},
	} {
		if _, err := Build(tf, nil, o); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	delete(tf, "TENANT_DB_SECRET_ARN")
	if _, err := Build(tf, nil, opts); err == nil {
		t.Error("accepted Terraform environment without databases")
	}
}

func TestRetiredBootstrapAdminStaysRetired(t *testing.T) {
	first, err := Build(parse(t), nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	if !HasBootstrapAdmin(first) {
		t.Fatal("a fresh configuration has no bootstrap admin")
	}
	retired := Retire(first)
	if HasBootstrapAdmin(retired) || !HasBootstrapAdmin(first) {
		t.Fatal("Retire did not remove the bootstrap admin from a copy")
	}
	if retired[ControlPlane]["APP2IT_INTERNAL_TOKEN"] != first[ControlPlane]["APP2IT_INTERNAL_TOKEN"] {
		t.Error("Retire changed other settings")
	}
	loadsAs(t, retired[ControlPlane])

	// Regenerating, even with Rotate and without an admin email, never
	// brings back a bootstrap token once the first admin has taken over.
	for _, rotate := range []bool{false, true} {
		again, err := Build(parse(t), retired, Options{PublicURL: opts.PublicURL, Rotate: rotate})
		if err != nil {
			t.Fatalf("rotate=%v: %v", rotate, err)
		}
		if HasBootstrapAdmin(again) {
			t.Errorf("rotate=%v: bootstrap admin regenerated after retirement", rotate)
		}
		if _, ok := again[ControlPlane]["APP2IT_BOOTSTRAP_ADMIN_EMAIL"]; ok {
			t.Errorf("rotate=%v: bootstrap email regenerated after retirement", rotate)
		}
	}
}

func TestSSOSettings(t *testing.T) {
	sso := opts
	sso.OIDCIssuerURL, sso.OIDCClientID, sso.OIDCClientSecret = "https://example.okta.com", "app2it", "client-secret"
	sso.SSOBrowserIdleTimeout, sso.SSOBrowserMaxLifetime = "30m", "12h"
	first, err := Build(parse(t), nil, sso)
	if err != nil {
		t.Fatal(err)
	}
	cp := first[ControlPlane]
	if cp["OIDC_ISSUER_URL"] != "https://example.okta.com" || cp["OIDC_CLIENT_SECRET"] != "client-secret" || cp["APP2IT_PUBLIC_URL"] != "https://api.example.net" {
		t.Fatalf("control plane = %v", cp)
	}
	if _, ok := first[GitServer]["OIDC_CLIENT_SECRET"]; ok {
		t.Error("the git server received the OIDC client secret")
	}
	cfg := loadsAs(t, cp)
	if cfg.OIDCIssuerURL == "" || cfg.PublicURL != "https://api.example.net" {
		t.Errorf("loaded config = %+v", cfg)
	}
	if cfg.SSOBrowserIdleTimeout != 30*time.Minute || cfg.SSOBrowserMaxLifetime != 12*time.Hour {
		t.Fatal("browser session policy was not loaded")
	}

	// Regenerating without SSO flags keeps the settings; --disable-sso drops them.
	again, err := Build(parse(t), first, opts)
	if err != nil || again[ControlPlane]["OIDC_CLIENT_SECRET"] != "client-secret" {
		t.Fatalf("regenerated: %v, %v", again[ControlPlane], err)
	}
	if again[ControlPlane]["SSO_BROWSER_IDLE_TIMEOUT"] != "30m" || again[ControlPlane]["SSO_BROWSER_MAX_LIFETIME"] != "12h" {
		t.Fatal("regeneration lost browser session policy")
	}
	off := opts
	off.DisableSSO = true
	// This first install started with sign-in blocking, so turning single
	// sign-on off must also stop that check from blocking.
	off.CheckSignIn = "report"
	disabled, err := Build(parse(t), first, off)
	if err != nil || disabled[ControlPlane]["OIDC_ISSUER_URL"] != "" {
		t.Fatalf("disabled: %v, %v", disabled[ControlPlane], err)
	}

	for name, bad := range map[string]Options{
		"http issuer":  {OIDCIssuerURL: "http://idp.example", OIDCClientID: "a", OIDCClientSecret: "s"},
		"no secret":    {OIDCIssuerURL: "https://idp.example", OIDCClientID: "a"},
		"no client id": {OIDCIssuerURL: "https://idp.example", OIDCClientSecret: "s"},
	} {
		bad.PublicURL, bad.AdminEmail = opts.PublicURL, opts.AdminEmail
		if _, err := Build(parse(t), nil, bad); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestAuditExportSettingReachesTheControlPlane(t *testing.T) {
	c, err := Build(parse(t), nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	if c[ControlPlane]["AUDIT_LOG_GROUP"] != "/app2it-dev/audit" {
		t.Fatalf("control plane = %v", c[ControlPlane])
	}
	if cfg := loadsAs(t, c[ControlPlane]); cfg.AuditLogGroup != "/app2it-dev/audit" {
		t.Errorf("loaded AuditLogGroup = %q", cfg.AuditLogGroup)
	}
}

func TestEC2BuildConfiguration(t *testing.T) {
	tf := parse(t)
	for key, value := range map[string]string{
		"BUILD_EXECUTOR": "ec2", "BUILD_EC2_INSTALLATION": "app2it-test", "BUILD_EC2_AMI": "ami-1234", "BUILD_EC2_INSTANCE_TYPE": "m7g.large", "BUILD_EC2_SUBNET_ID": "subnet-build", "BUILD_EC2_SECURITY_GROUP_ID": "sg-build", "BUILD_EC2_DISK_GIB": "24", "BUILD_EC2_PROXY_URL": "http://10.0.1.5:3128",
	} {
		tf[key] = value
	}
	c, err := Build(tf, nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	cfg := loadsAs(t, c[ControlPlane])
	if cfg.BuildExecutor != "ec2" || cfg.BuildEC2.AMI != "ami-1234" {
		t.Fatal("EC2 settings lost")
	}
	for key := range tf {
		if strings.HasPrefix(key, "BUILD_EC2_") && c[GitServer][key] != "" {
			t.Fatal("VM settings sent to git server")
		}
	}
	delete(tf, "BUILD_EC2_PROXY_URL")
	if _, err := Build(tf, nil, opts); err == nil {
		t.Fatal("accepted incomplete EC2 config")
	}
}

func TestProjectRoleSettingsSurviveHostConfiguration(t *testing.T) {
	tf := parse(t)
	delete(tf, "AWS_EXECUTION_ROLE_ARN")
	if _, err := Build(tf, nil, opts); err == nil {
		t.Fatal("accepted a configuration without any role for apps")
	}
	tf["PROJECT_EXECUTION_ROLE_PREFIX"] = "app2it-test-runtime-"
	tf["PROJECT_EXECUTION_BOUNDARY_ARN"] = "arn:aws:iam::123456789012:policy/runtime-boundary"
	c, err := Build(tf, nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	cfg := loadsAs(t, c[ControlPlane])
	if c[ControlPlane]["AWS_EXECUTION_ROLE_ARN"] != "" || cfg.ProjectRolePrefix != tf["PROJECT_EXECUTION_ROLE_PREFIX"] || cfg.ProjectRoleBoundaryARN != tf["PROJECT_EXECUTION_BOUNDARY_ARN"] {
		t.Fatal("project role settings lost")
	}
	if c[GitServer]["PROJECT_EXECUTION_BOUNDARY_ARN"] != "" {
		t.Fatal("IAM management settings sent to git server")
	}
}

func TestGitHubSettings(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	gh := opts
	gh.GitHubAppID, gh.GitHubAppPrivateKey, gh.GitHubWebhookSecret = "123", pemKey, "a-webhook-secret-of-enough-length"
	first, err := Build(parse(t), nil, gh)
	if err != nil {
		t.Fatal(err)
	}
	cp := first[ControlPlane]
	if cp["GITHUB_APP_ID"] != "123" || strings.ContainsAny(cp["GITHUB_APP_PRIVATE_KEY"], "\r\n") || cp["GITHUB_WEBHOOK_SECRET"] == "" {
		t.Fatalf("control plane = %v", cp)
	}
	if _, ok := first[GitServer]["GITHUB_APP_PRIVATE_KEY"]; ok {
		t.Error("the git server received the GitHub App key")
	}
	cfg := loadsAs(t, cp)
	if err := cfg.Validate(); err != nil || cfg.GitHubAppID != 123 {
		t.Fatalf("loaded config: %v %+v", err, cfg.GitHubAppID)
	}
	if _, err := github.NewApp(cfg.GitHubAppID, []byte(cfg.GitHubAppPrivateKey), ""); err != nil {
		t.Fatalf("the stored key does not load: %v", err)
	}

	again, err := Build(parse(t), first, opts)
	if err != nil || again[ControlPlane]["GITHUB_APP_PRIVATE_KEY"] != cp["GITHUB_APP_PRIVATE_KEY"] {
		t.Fatalf("regenerated without flags lost the App: %v", err)
	}
	off := opts
	off.DisableGitHub = true
	if disabled, err := Build(parse(t), first, off); err != nil || disabled[ControlPlane]["GITHUB_APP_ID"] != "" {
		t.Fatalf("disabled: %v", err)
	}
	for name, bad := range map[string]Options{
		"short secret": {GitHubAppID: "1", GitHubAppPrivateKey: pemKey, GitHubWebhookSecret: "short"},
		"no key":       {GitHubAppID: "1", GitHubWebhookSecret: "a-webhook-secret-of-enough-length"},
		"bad id":       {GitHubAppID: "x", GitHubAppPrivateKey: pemKey, GitHubWebhookSecret: "a-webhook-secret-of-enough-length"},
		"http api":     {GitHubAppID: "1", GitHubAppPrivateKey: pemKey, GitHubWebhookSecret: "a-webhook-secret-of-enough-length", GitHubAPIURL: "http://ghes/api/v3"},
	} {
		bad.PublicURL, bad.AdminEmail = opts.PublicURL, opts.AdminEmail
		if _, err := Build(parse(t), nil, bad); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestBrowserPolicyWithoutSSO(t *testing.T) {
	policy := opts
	policy.SSOBrowserIdleTimeout, policy.SSOBrowserMaxLifetime = "30m", "12h"
	first, err := Build(parse(t), nil, policy)
	if err != nil {
		t.Fatal(err)
	}
	off := opts
	off.DisableSSO = true
	preserved, err := Build(parse(t), first, off)
	if err != nil || preserved[ControlPlane]["SSO_BROWSER_IDLE_TIMEOUT"] != "30m" || preserved[ControlPlane]["SSO_BROWSER_MAX_LIFETIME"] != "12h" {
		t.Fatalf("policy lost: %v %v", preserved, err)
	}
	for _, invalid := range []string{"invalid", "0s", "-1h", "25h"} {
		policy.SSOBrowserIdleTimeout = invalid
		if _, err := Build(parse(t), nil, policy); err == nil {
			t.Errorf("invalid idle %q accepted", invalid)
		}
	}
}

func TestDeployCheckSettings(t *testing.T) {
	opts := Options{PublicURL: "https://api.example.net", AdminEmail: "ops@example.com"}
	first, err := Build(parse(t), nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	cp := first[ControlPlane]
	if cp["APP2IT_CHECK_SECRETS"] != "block" || cp["APP2IT_CHECK_DEPENDENCIES"] != "block" || cp["APP2IT_CHECK_OWNER"] != "block" {
		t.Errorf("first install = %v, %v, %v", cp["APP2IT_CHECK_SECRETS"], cp["APP2IT_CHECK_DEPENDENCIES"], cp["APP2IT_CHECK_OWNER"])
	}
	if cp["APP2IT_CHECK_SIGNIN"] != "report" {
		t.Errorf("sign-in without SSO = %q, want report", cp["APP2IT_CHECK_SIGNIN"])
	}

	// A rerun keeps what an admin chose.
	first[ControlPlane]["APP2IT_CHECK_SECRETS"] = "off"
	again, err := Build(parse(t), first, opts)
	if err != nil {
		t.Fatal(err)
	}
	if got := again[ControlPlane]["APP2IT_CHECK_SECRETS"]; got != "off" {
		t.Errorf("rerun = %q, want off", got)
	}

	// An existing installation with no setting stays in report mode.
	for _, k := range []string{"APP2IT_CHECK_SECRETS", "APP2IT_CHECK_DEPENDENCIES", "APP2IT_CHECK_SIGNIN", "APP2IT_CHECK_OWNER"} {
		delete(first[ControlPlane], k)
	}
	upgraded, err := Build(parse(t), first, opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"APP2IT_CHECK_SECRETS", "APP2IT_CHECK_DEPENDENCIES", "APP2IT_CHECK_SIGNIN", "APP2IT_CHECK_OWNER"} {
		if v, ok := upgraded[ControlPlane][k]; ok {
			t.Errorf("upgrade set %s = %q", k, v)
		}
	}
}

func TestRetiredSettingNamesAreNotRead(t *testing.T) {
	opts := Options{PublicURL: "https://api.example.net", AdminEmail: "ops@example.com"}
	first, err := Build(parse(t), nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	stored := Config{ControlPlane: {"APPIT_BOOTSTRAP_ADMIN_TOKEN": first[ControlPlane]["APP2IT_BOOTSTRAP_ADMIN_TOKEN"]}}
	if HasBootstrapAdmin(stored) {
		t.Error("read a bootstrap admin stored under the retired name")
	}
}

// An installation created before the rename keeps its database names through
// database_name_prefix; the metadata password survives the rerun.
func TestBuildKeepsTheInstallationsDatabasePrefix(t *testing.T) {
	tf := parse(t)
	tf["APP2IT_DATABASE_PREFIX"] = "early"
	first, err := Build(tf, nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(first[ControlPlane]["DATABASE_URL"])
	if u.User.Username() != "early_metadata" || u.Path != "/early_control_plane" || first[ControlPlane]["APP2IT_DATABASE_PREFIX"] != "early" {
		t.Fatalf("DATABASE_URL = %s, prefix %q", u.Redacted(), first[ControlPlane]["APP2IT_DATABASE_PREFIX"])
	}
	again, err := Build(tf, first, opts)
	if err != nil {
		t.Fatal(err)
	}
	if again[ControlPlane]["DATABASE_URL"] != first[ControlPlane]["DATABASE_URL"] {
		t.Error("a rerun changed the metadata credentials")
	}
	for _, bad := range []string{"App2it", "1abc", "a-b", "abcdefghijklmnopq"} {
		tf["APP2IT_DATABASE_PREFIX"] = bad
		if _, err := Build(tf, nil, opts); err == nil {
			t.Errorf("prefix %q accepted", bad)
		}
	}
}

// The build memory limit comes from Terraform, so a smaller host can run
// smaller builds; a malformed value is refused.
func TestBuildMemoryFromTerraform(t *testing.T) {
	tf := parse(t)
	tf["BUILD_MEMORY"] = "2G"
	tf["TENANT_DB_CONNECTION_LIMIT"] = "10"
	out, err := Build(tf, nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	if out[ControlPlane]["BUILD_MEMORY"] != "2G" {
		t.Fatalf("BUILD_MEMORY = %q", out[ControlPlane]["BUILD_MEMORY"])
	}
	if got := out[ControlPlane]["TENANT_DB_CONNECTION_LIMIT"]; got != "10" {
		t.Fatalf("TENANT_DB_CONNECTION_LIMIT = %q", got)
	}
	for _, bad := range []string{"2GB", "0G", "2", "-1G", "2 G"} {
		tf["BUILD_MEMORY"] = bad
		if _, err := Build(tf, nil, opts); err == nil {
			t.Errorf("BUILD_MEMORY %q accepted", bad)
		}
	}
}

func TestCodeBuildSettings(t *testing.T) {
	opts := Options{PublicURL: "https://api.example.net", AdminEmail: "ops@example.com"}
	tf := parse(t)
	for k, v := range map[string]string{
		"BUILD_EXECUTOR": "codebuild", "BUILD_CODEBUILD_PROJECT": "app2it-test-builds", "BUILD_CODEBUILD_BUCKET": "app2it-test-builds-1",
		"BUILD_CODEBUILD_TRANSFER_ROLE_ARN": "arn:aws:iam::123456789012:role/app2it-test-build-transfer",
	} {
		if _, err := ParseEnv(strings.NewReader(k + "=" + v)); err != nil {
			t.Fatal(err)
		}
		tf[k] = v
	}
	c, err := Build(tf, nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	cp := c[ControlPlane]
	if cp["BUILD_EXECUTOR"] != "codebuild" || cp["BUILD_CONCURRENCY"] != "4" || cp["BUILD_CODEBUILD_PROJECT"] != "app2it-test-builds" {
		t.Errorf("control plane = %v", cp)
	}
	if c[GitServer]["BUILD_CODEBUILD_BUCKET"] != "" {
		t.Error("the git server got build settings")
	}
	// Going back to containers restores one build at a time.
	back, err := Build(parse(t), c, opts)
	if err != nil {
		t.Fatal(err)
	}
	if cp := back[ControlPlane]; cp["BUILD_EXECUTOR"] != "container" || cp["BUILD_CONCURRENCY"] != "1" || cp["BUILD_CODEBUILD_PROJECT"] != "" {
		t.Errorf("after turning CodeBuild off: %v", cp)
	}
	for _, key := range []string{"BUILD_CODEBUILD_PROJECT", "BUILD_CODEBUILD_BUCKET", "BUILD_CODEBUILD_TRANSFER_ROLE_ARN"} {
		old := tf[key]
		tf[key] = ""
		if _, err := Build(tf, nil, opts); err == nil {
			t.Errorf("missing %s accepted", key)
		}
		tf[key] = old
	}
	tf["BUILD_EXECUTOR"] = "local"
	if _, err := Build(tf, nil, opts); err == nil {
		t.Error("local builds accepted on a host")
	}
}
