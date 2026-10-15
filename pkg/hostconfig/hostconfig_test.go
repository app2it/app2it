package hostconfig

import (
	"net/url"
	"strings"
	"testing"

	"github.com/appit-platform/appit/internal/config"
)

const terraformEnv = `DEPLOYER=lambdaweb
ARTIFACT_STORE=s3
AWS_REGION=us-east-1
AWS_ARTIFACT_BUCKET=example-dev-artifacts
AWS_EXECUTION_ROLE_ARN=arn:aws:iam::123456789012:role/example-dev-execution
SECRETS_KMS_KEY_ID=arn:aws:kms:us-east-1:123456789012:key/abc
TENANT_DB_HOST=example-dev-aurora.cluster-x.us-east-1.rds.amazonaws.com
AURORA_MASTER_SECRET_ARN=arn:aws:secretsmanager:us-east-1:123456789012:secret:rds!cluster-x
TENANT_DB_SSLMODE=require
LAMBDA_NETWORK_CONNECTOR_ARN=arn:aws:lambda:us-east-1:123456789012:network-connector:example-dev-web:1
CLOUDFRONT_DISTRIBUTION_ARN=arn:aws:cloudfront::123456789012:distribution/E1
CLOUDFRONT_KEY_VALUE_STORE_ARN=arn:aws:cloudfront::123456789012:key-value-store/k
CLOUDFRONT_WILDCARD_DOMAIN=example.net
LOG_FORWARDER_ARN=arn:aws:lambda:us-east-1:123456789012:function:example-dev-log-forwarder
LOG_OWNER_ACCOUNT=123456789012
GIT_BACKUP_BUCKET=example-dev-repos-1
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
	if u.User.Username() != MetadataRole || len(pw) < 32 || u.Path != "/"+MetadataDatabase || u.Query().Get("sslmode") != "require" ||
		u.Host != "example-dev-aurora.cluster-x.us-east-1.rds.amazonaws.com:5432" {
		t.Errorf("DATABASE_URL user=%s host=%s path=%s query=%s", u.User.Username(), u.Host, u.Path, u.RawQuery)
	}
	if git["GIT_BACKUP_BUCKET"] != "example-dev-repos-1" || cp["GIT_BACKUP_BUCKET"] != "" {
		t.Error("backup bucket not given to the git server only")
	}
	if git["APPIT_INTERNAL_TOKEN"] != cp["APPIT_INTERNAL_TOKEN"] || len(git["APPIT_INTERNAL_TOKEN"]) < 32 {
		t.Error("daemons do not share a strong internal token")
	}
	for k := range git {
		if k == "DATABASE_URL" || strings.Contains(k, "BOOTSTRAP") || k == "AURORA_MASTER_SECRET_ARN" {
			t.Errorf("git server receives control-plane credential %s", k)
		}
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
	for _, k := range []string{"DATABASE_URL", "APPIT_INTERNAL_TOKEN", "APPIT_BOOTSTRAP_ADMIN_TOKEN"} {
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
	for _, k := range []string{"DATABASE_URL", "APPIT_INTERNAL_TOKEN", "APPIT_BOOTSTRAP_ADMIN_TOKEN"} {
		if rotated[ControlPlane][k] == first[ControlPlane][k] {
			t.Errorf("%s kept despite Rotate", k)
		}
	}
	if rotated[GitServer]["APPIT_INTERNAL_TOKEN"] != rotated[ControlPlane]["APPIT_INTERNAL_TOKEN"] {
		t.Error("rotated daemons do not share the internal token")
	}

	other, _ := Build(parse(t), nil, opts)
	if other[ControlPlane]["APPIT_INTERNAL_TOKEN"] == first[ControlPlane]["APPIT_INTERNAL_TOKEN"] {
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
	delete(tf, "AURORA_MASTER_SECRET_ARN")
	if _, err := Build(tf, nil, opts); err == nil {
		t.Error("accepted Terraform environment without databases")
	}
}
