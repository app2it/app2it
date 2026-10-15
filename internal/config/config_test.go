package config

import (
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
		{"s3 without bucket", with(dev(), func(c *Config) { c.ArtifactStore, c.AWSArtifactBucket = "s3", "" }), true},
		{"unknown artifact store", with(dev(), func(c *Config) { c.ArtifactStore = "gcs" }), true},
		{"zero concurrency", with(dev(), func(c *Config) { c.BuildConcurrency = 0 }), true},
		{"local executor in production", with(dev(), func(c *Config) {
			c.AppEnv, c.StoreDriver, c.DatabaseURL, c.ArtifactStore, c.BuildExecutor = "production", "postgres", "postgres://x", "s3", "local"
		}), true},
		{"unknown executor", with(dev(), func(c *Config) { c.BuildExecutor = "vm" }), true},
		{"no deployer in production", with(prod(), func(c *Config) { c.Deployer = "none" }), true},
		{"lambdaweb in production", prod(), false},
		{"lambdaweb without s3", with(prod(), func(c *Config) { c.AppEnv, c.ArtifactStore = "development", "local" }), true},
		{"lambdaweb without role", with(prod(), func(c *Config) { c.AWSExecutionRoleARN = "" }), true},
		{"lambdaweb timeout too long", with(prod(), func(c *Config) { c.LambdaTimeoutSeconds = 901 }), true},
		{"lambdaweb concurrency too high", with(prod(), func(c *Config) { c.LambdaMaxConcurrency = 129 }), true},
		{"unknown deployer", with(dev(), func(c *Config) { c.Deployer = "ecs" }), true},
		{"production without KMS", with(prod(), func(c *Config) { c.SecretsKMSKeyID = "" }), true},
		{"production without internal token", with(prod(), func(c *Config) { c.InternalAPIToken = "" }), true},
		{"production with short internal token", with(prod(), func(c *Config) { c.InternalAPIToken = "short" }), true},
		{"production with shared build cache", with(prod(), func(c *Config) { c.BuildCacheDir = "/var/cache/appit" }), true},
		{"tenant db admin url in dev", with(dev(), func(c *Config) { c.TenantDBAdminURL = "postgres://x" }), false},
		{"tenant db admin url in production", with(prod(), func(c *Config) { c.TenantDBAdminURL = "postgres://x" }), true},
		{"aurora secret in production", with(prod(), func(c *Config) { c.AuroraMasterSecretARN, c.TenantDBHost = "arn:secret", "cluster.example" }), false},
		{"aurora secret without host", with(prod(), func(c *Config) { c.AuroraMasterSecretARN = "arn:secret" }), true},
		{"both admin sources", with(dev(), func(c *Config) {
			c.TenantDBAdminURL, c.AuroraMasterSecretARN, c.TenantDBHost = "postgres://x", "arn", "h"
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
		AWSArtifactBucket: "appit-bundles", BuildConcurrency: 2, BuildTimeout: time.Minute}
}

// prod returns a valid production configuration.
func prod() Config {
	return with(dev(), func(c *Config) {
		c.AppEnv, c.StoreDriver, c.DatabaseURL, c.ArtifactStore = "production", "postgres", "postgres://x", "s3"
		c.Deployer, c.AWSExecutionRoleARN, c.LambdaTimeoutSeconds, c.LambdaMaxConcurrency = "lambdaweb", "arn:aws:iam::1:role/r", 30, 64
		c.SecretsKMSKeyID = "alias/appit-secrets"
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
