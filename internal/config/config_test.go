package config

import (
	"github.com/app2it/app2it/pkg/codebuild"
	"strings"
	"testing"
	"time"
)

func TestValidateStoreDriver(t *testing.T) {
	tests := []struct {
		name    string
		cfg     Config
		wantErr bool
	}{
		{"memory in development", dev(), false},
		{"memory in production", with(dev(), func(c *Config) { c.AppEnv = "production"; c.ArtifactStore = "s3" }), true},
		{"postgres in production", prod(), false},
		{"postgres without url", with(dev(), func(c *Config) { c.StoreDriver = "postgres" }), true},
		{"unknown driver", with(dev(), func(c *Config) { c.StoreDriver = "sqlite" }), true},
		{"local artifacts in production", with(dev(), func(c *Config) {
			c.AppEnv, c.StoreDriver, c.DatabaseURL = "production", "postgres", "postgres://x"
		}), true},
		{"pages without routing", with(dev(), func(c *Config) { c.AWSPagesBucket = "pages" }), true},
		{"s3 without bucket", with(dev(), func(c *Config) { c.ArtifactStore, c.AWSArtifactBucket = "s3", "" }), true},
		{"unknown artifact store", with(dev(), func(c *Config) { c.ArtifactStore = "gcs" }), true},
		{"zero concurrency", with(dev(), func(c *Config) { c.BuildConcurrency = 0 }), true},
		{"local executor in production", with(dev(), func(c *Config) {
			c.AppEnv, c.StoreDriver, c.DatabaseURL, c.ArtifactStore, c.BuildExecutor = "production", "postgres", "postgres://x", "s3", "local"
		}), true},
		{"unknown executor", with(dev(), func(c *Config) { c.BuildExecutor = "vm" }), true},
		{"production without the apps key", with(prod(), func(c *Config) { c.AppsKMSKeyARN = "" }), true},
		{"no deployer in production", with(prod(), func(c *Config) { c.Deployer = "none" }), true},
		{"sso configured", with(prod(), func(c *Config) {
			c.OIDCIssuerURL, c.OIDCClientID, c.OIDCClientSecret, c.PublicURL, c.SSOCLITokenTTL = "https://idp.example/oauth2", "app2it", "s", "https://api.example", 12*time.Hour
		}), false},
		{"sso without client secret", with(prod(), func(c *Config) {
			c.OIDCIssuerURL, c.OIDCClientID, c.PublicURL, c.SSOCLITokenTTL = "https://idp.example", "app2it", "https://api.example", time.Hour
		}), true},
		{"sso over http in production", with(prod(), func(c *Config) {
			c.OIDCIssuerURL, c.OIDCClientID, c.OIDCClientSecret, c.PublicURL, c.SSOCLITokenTTL = "http://idp.example", "app2it", "s", "https://api.example", time.Hour
		}), true},
		{"sso token lifetime too long", with(prod(), func(c *Config) {
			c.OIDCIssuerURL, c.OIDCClientID, c.OIDCClientSecret, c.PublicURL, c.SSOCLITokenTTL = "https://idp.example", "app2it", "s", "https://api.example", 30*24*time.Hour
		}), true},
		{"lambdaweb in production", prod(), false},
		{"lambdaweb without s3", with(prod(), func(c *Config) { c.AppEnv, c.ArtifactStore = "development", "local" }), true},
		{"lambdaweb without role", with(prod(), func(c *Config) { c.AWSExecutionRoleARN = "" }), true},
		{"lambdaweb timeout too long", with(prod(), func(c *Config) { c.LambdaTimeoutSeconds = 901 }), true},
		{"lambdaweb concurrency too high", with(prod(), func(c *Config) { c.LambdaMaxConcurrency = 129 }), true},
		{"unknown deployer", with(dev(), func(c *Config) { c.Deployer = "ecs" }), true},
		{"production without KMS", with(prod(), func(c *Config) { c.SecretsKMSKeyID = "" }), true},
		{"production without internal token", with(prod(), func(c *Config) { c.InternalAPIToken = "" }), true},
		{"production with short internal token", with(prod(), func(c *Config) { c.InternalAPIToken = "short" }), true},
		{"production with shared build cache", with(prod(), func(c *Config) { c.BuildCacheDir = "/var/cache/app2it" }), true},
		{"tenant db admin url in dev", with(dev(), func(c *Config) { c.TenantDBAdminURL = "postgres://x" }), false},
		{"tenant db admin url in production", with(prod(), func(c *Config) { c.TenantDBAdminURL = "postgres://x" }), true},
		{"aurora secret in production", with(prod(), func(c *Config) { c.TenantDBSecretARN, c.TenantDBHost = "arn:secret", "cluster.example" }), false},
		{"aurora secret without host", with(prod(), func(c *Config) { c.TenantDBSecretARN = "arn:secret" }), true},
		{"both admin sources", with(dev(), func(c *Config) {
			c.TenantDBAdminURL, c.TenantDBSecretARN, c.TenantDBHost = "postgres://x", "arn", "h"
		}), true},
		{"sslmode disable in production", with(prod(), func(c *Config) { c.TenantDBSSLMode = "disable" }), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.cfg.Validate(); (err != nil) != tt.wantErr {
				t.Errorf("Validate() = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

// dev returns a valid development configuration.
func dev() Config {
	return Config{AppEnv: "development", StoreDriver: "memory", ArtifactStore: "local", BuildExecutor: "container", Deployer: "none", TenantDBConnectionLimit: 20,
		AWSArtifactBucket: "app2it-bundles", BuildConcurrency: 2, BuildTimeout: time.Minute}
}

// prod returns a valid production configuration.
func prod() Config {
	return with(dev(), func(c *Config) {
		c.AppEnv, c.StoreDriver, c.DatabaseURL, c.ArtifactStore = "production", "postgres", "postgres://x", "s3"
		c.Deployer, c.AWSExecutionRoleARN, c.LambdaTimeoutSeconds, c.LambdaMaxConcurrency = "lambdaweb", "arn:aws:iam::1:role/r", 30, 64
		c.SecretsKMSKeyID, c.AppsKMSKeyARN = "alias/app2it-secrets", "arn:aws:kms:us-east-1:1:key/apps"
		c.InternalAPIToken = strings.Repeat("t", 32)
	})
}

func with(c Config, f func(*Config)) Config {
	f(&c)
	return c
}

func TestLoadDefaultsToMemoryStore(t *testing.T) {
	t.Setenv("STORE_DRIVER", "")
	if got := Load().StoreDriver; got != "memory" {
		t.Errorf("StoreDriver = %q, want memory", got)
	}
}

func TestBuildMaxWorkspaceBytes(t *testing.T) {
	for in, want := range map[string]int64{"10G": 10 << 30, "512m": 512 << 20, "1024": 1024, "0": 0, " 2T ": 2 << 40, "": 10 << 30} {
		c := Config{BuildMaxWorkspace: in}
		if got, err := c.BuildMaxWorkspaceBytes(); err != nil || got != want {
			t.Errorf("%q = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"lots", "-1G", "1.5G", "99999999999T"} {
		c := Config{BuildMaxWorkspace: in}
		if _, err := c.BuildMaxWorkspaceBytes(); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
	bad := with(dev(), func(c *Config) { c.BuildMaxWorkspace = "lots" })
	if err := bad.Validate(); err == nil {
		t.Error("Validate accepted an invalid BUILD_MAX_WORKSPACE")
	}
}

func TestEC2BuildConfigValidation(t *testing.T) {
	for key, value := range map[string]string{"BUILD_EXECUTOR": "ec2", "BUILD_EC2_INSTALLATION": "app2it-test", "BUILD_EC2_AMI": "ami-1234", "BUILD_EC2_SUBNET_ID": "subnet-build", "BUILD_EC2_SECURITY_GROUP_ID": "sg-build", "BUILD_EC2_PROXY_URL": "http://10.0.1.5:3128"} {
		t.Setenv(key, value)
	}
	cfg := Load()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	cfg.BuildTimeout = 2 * time.Hour
	if err := cfg.Validate(); err == nil {
		t.Fatal("accepted excessive timeout")
	}
	cfg.BuildTimeout = time.Minute
	cfg.BuildMaxWorkspace = "0"
	if err := cfg.Validate(); err == nil {
		t.Fatal("accepted unbounded workspace")
	}
}

func TestProjectRoleConfiguration(t *testing.T) {
	cfg := prod()
	cfg.AWSRegion = "us-east-1"
	cfg.AWSExecutionRoleARN = "" // not needed when each app has its own
	cfg.ProjectRolePrefix = "app2it-test-runtime-"
	if cfg.Validate() == nil {
		t.Fatal("accepted missing role boundary")
	}
	cfg.ProjectRoleBoundaryARN = "arn:aws:iam::123456789012:policy/runtime-boundary"
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	cfg.ProjectRolePrefix = "unsafe/*"
	if cfg.Validate() == nil {
		t.Fatal("accepted unsafe role prefix")
	}
}

func TestGitHubAppConfiguration(t *testing.T) {
	cfg := Load()
	if err := cfg.Validate(); err != nil || cfg.GitHubAppID != 0 {
		t.Fatalf("GitHub must be off by default: %v", err)
	}
	t.Setenv("GITHUB_APP_ID", "123")
	t.Setenv("GITHUB_APP_PRIVATE_KEY", "-----BEGIN PRIVATE KEY-----")
	t.Setenv("GITHUB_WEBHOOK_SECRET", "short")
	if err := Load().Validate(); err == nil {
		t.Fatal("accepted a short webhook secret")
	}
	t.Setenv("GITHUB_WEBHOOK_SECRET", "a-webhook-secret-of-enough-length")
	cfg = Load()
	if err := cfg.Validate(); err != nil || cfg.GitHubAppID != 123 || cfg.GitHubAPIURL != "https://api.github.com" {
		t.Fatalf("valid GitHub config: %v %+v", err, cfg.GitHubAPIURL)
	}
	t.Setenv("GITHUB_API_URL", "http://ghes.internal/api/v3")
	if err := Load().Validate(); err == nil {
		t.Fatal("accepted a plain-HTTP GitHub API")
	}
	t.Setenv("GITHUB_API_URL", "https://api.github.com")
	t.Setenv("GITHUB_APP_ID", "")
	if err := Load().Validate(); err == nil {
		t.Fatal("accepted a key without an App ID")
	}
}

func TestBrowserPolicyEnvironment(t *testing.T) {
	for _, tc := range []struct {
		idle, maximum string
		valid         bool
	}{
		{"", "", true}, {"30m", "12h", true}, {"1s", "1s", true},
		{"invalid", "24h", false}, {"1h", "invalid", false},
		{"0s", "24h", false}, {"-1h", "24h", false},
		{"25h", "24h", false}, {"1h", "169h", false}, {"1ns", "24h", false},
	} {
		t.Run(tc.idle+"/"+tc.maximum, func(t *testing.T) {
			t.Setenv("SSO_BROWSER_IDLE_TIMEOUT", tc.idle)
			t.Setenv("SSO_BROWSER_MAX_LIFETIME", tc.maximum)
			loaded := Load()
			c := dev()
			c.SSOBrowserIdleTimeout, c.SSOBrowserMaxLifetime = loaded.SSOBrowserIdleTimeout, loaded.SSOBrowserMaxLifetime
			if err := c.Validate(); (err == nil) != tc.valid {
				t.Fatalf("valid=%v error=%v", tc.valid, err)
			}
		})
	}
}

func TestValidateDeployChecks(t *testing.T) {
	tests := []struct {
		name    string
		cfg     Config
		wantErr bool
	}{
		{"unset", dev(), false},
		{"all block without sign-in", with(dev(), func(c *Config) { c.CheckSecrets, c.CheckOwner = "block", "block" }), false},
		{"unknown mode", with(dev(), func(c *Config) { c.CheckSecrets = "Block" }), true},
		{"sign-in block without SSO", with(dev(), func(c *Config) { c.CheckSignIn = "block" }), true},
		{"preview runtimes allowed", with(dev(), func(c *Config) { c.PreviewRuntimes = "allow" }), false},
		{"unknown preview runtimes", with(dev(), func(c *Config) { c.PreviewRuntimes = "yes" }), true},
		{"sign-in report without SSO", with(dev(), func(c *Config) { c.CheckSignIn = "report" }), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.cfg.Validate(); (err != nil) != tt.wantErr {
				t.Errorf("Validate() = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestSettingsIgnoreTheRetiredNames(t *testing.T) {
	t.Setenv("APP2IT_CHECK_SECRETS", "")
	t.Setenv("APPIT_CHECK_SECRETS", "block")
	if got := lookupEnv("APP2IT_CHECK_SECRETS"); got != "" {
		t.Errorf("APPIT_CHECK_SECRETS was read: %q", got)
	}
}

func TestFunctionPrefixIgnoresTheRetiredSettings(t *testing.T) {
	t.Setenv("APP2IT_FUNCTION_PREFIX", "")
	t.Setenv("APPIT_INTERNAL_TOKEN", "stored-before-the-rename")
	if got := Load().FunctionPrefix; got != "app2it-" {
		t.Errorf("function prefix = %q, want app2it-", got)
	}
}

func TestAppLogRetentionDays(t *testing.T) {
	t.Setenv("APP2IT_APP_LOG_RETENTION_DAYS", "")
	t.Setenv("APPIT_APP_LOG_RETENTION_DAYS", "")
	if got := Load().AppLogRetentionDays; got != 90 {
		t.Errorf("default = %d, want 90", got)
	}
	for value, ok := range map[string]bool{"0": true, "30": true, "3653": true, "45": false, "-1": false} {
		t.Setenv("APP2IT_APP_LOG_RETENTION_DAYS", value)
		err := validRetention(Load().AppLogRetentionDays)
		if (err == nil) != ok {
			t.Errorf("%s: err = %v", value, err)
		}
	}
}

func TestCodeBuildSettings(t *testing.T) {
	good := func() Config {
		c := dev()
		c.BuildExecutor, c.BuildMaxWorkspace = "codebuild", "10G"
		c.BuildCodeBuild = codebuild.Config{Project: "app2it-builds", Bucket: "app2it-build-transfer",
			TransferRoleARN: "arn:aws:iam::111122223333:role/app2it-build-transfer", AgentPath: "/opt/app2it/build-agent"}
		return c
	}
	c := good()
	if err := c.Validate(); err != nil || c.BuildCodeBuild.WorkspaceLimit != 10<<30 {
		t.Errorf("valid settings: %v, limit %d", err, c.BuildCodeBuild.WorkspaceLimit)
	}
	for name, change := range map[string]func(*Config){
		"no project":   func(c *Config) { c.BuildCodeBuild.Project = "" },
		"bad role":     func(c *Config) { c.BuildCodeBuild.TransferRoleARN = "transfer" },
		"no limit":     func(c *Config) { c.BuildMaxWorkspace = "0" },
		"long timeout": func(c *Config) { c.BuildTimeout = 51 * time.Minute },
		"shared cache": func(c *Config) { c.BuildCacheDir = "/cache" },
	} {
		c := good()
		change(&c)
		if err := c.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
