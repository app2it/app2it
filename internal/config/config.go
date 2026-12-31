package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/app2it/app2it/pkg/buildvm"
	"github.com/app2it/app2it/pkg/codebuild"
	"github.com/app2it/app2it/pkg/deployer"
)

// Config holds all runtime configurations for the app2it platform.
type Config struct {
	LogForwarderARN string
	// AppLogRetentionDays is how long CloudWatch keeps each app's logs. Zero
	// keeps them indefinitely.
	AppLogRetentionDays int
	LogIngestToken      string
	LogOwnerAccount     string
	// Control Plane HTTP server settings
	HTTPPort int
	AppEnv   string // "development", "test", "production"

	// Git Server settings
	GitHTTPPort  int
	GitReposRoot string
	// Repository backups (git server): S3 bucket in production, or a local
	// directory in development. Empty disables backups.
	GitBackupBucket string
	GitBackupDir    string
	ControlPlaneURL string // Where the git server sends push events
	GitServerURL    string // Where the control plane resolves commits
	GitPublicURL    string // Git server origin builders push to, used in remote URLs

	// Shared secret for internal service-to-service calls (empty disables the check)
	InternalAPIToken string

	// Secret encryption at rest: KMS in production, a local key otherwise
	SecretsKMSKeyID string
	SecretsKey      string // base64 32-byte key
	SecretsKeyFile  string // created if missing and no other key is configured
	// AppsKMSKeyARN encrypts apps' settings where AWS holds them: in Lambda, and
	// in the build transfer bucket. See docs/design/app-secrets.md.
	AppsKMSKeyARN string

	// First admin, created on startup only when no users exist
	BootstrapAdminEmail string
	BootstrapAdminToken string

	// Single sign-on: off unless OIDCIssuerURL is set.
	OIDCIssuerURL    string
	OIDCClientID     string
	OIDCClientSecret string
	// PublicURL is the control plane's public origin (sign-in callbacks and
	// device-flow links); it defaults to GitPublicURL, the same origin.
	PublicURL             string
	SSOCLITokenTTL        time.Duration
	SSOBrowserIdleTimeout time.Duration
	SSOBrowserMaxLifetime time.Duration

	// GitHub App: off unless GitHubAppID is set. The key
	// is the App's PEM private key; GitHubAPIURL and GitHubWebURL default to
	// github.com (set both for GitHub Enterprise Server).
	GitHubAppID         int64
	GitHubAppPrivateKey string
	GitHubWebhookSecret string
	GitHubAPIURL        string
	GitHubWebURL        string

	// AuditLogGroup is the CloudWatch Logs group the audit log is exported
	// to; empty disables the export.
	AuditLogGroup string

	// State Database (for app2it control plane metadata)
	StoreDriver string // "memory" or "postgres"
	DatabaseURL string

	// Builder (Phase 3)
	BuildConcurrency int
	BuildTimeout     time.Duration
	BuildExecutor    string // "container", "codebuild", "ec2" or "local"
	BuildEC2         buildvm.Config
	BuildCodeBuild   codebuild.Config
	BuildImage       string // container executor image
	BuildCPUs        string
	BuildMemory      string
	// BuildMaxWorkspace caps a build's disk use (source, dependencies and
	// output), e.g. "10G". "0" disables the cap.
	BuildMaxWorkspace string
	BuildWorkDir      string // temporary build directories; empty = OS temp dir

	// TokenMaxLifetime is the longest a new API token may last; 0 means the
	// installation sets no maximum.
	TokenMaxLifetime time.Duration

	// Deploy checks: off, report or block for the installation. Unset
	// means report, so an upgrade never starts blocking deploys.
	CheckSecrets      string
	CheckDependencies string
	CheckSignIn       string
	CheckOwner        string
	// PreviewRuntimes is "allow" to run apps on Lambda runtimes AWS still calls
	// a preview (Python). Unset or "refuse" stops their builds.
	PreviewRuntimes string
	GitleaksPath    string // the scanner; empty uses gitleaks from PATH
	PgDumpPath      string // for database exports; empty uses pg_dump from PATH
	OSVScannerPath  string // the dependency scanner; empty uses osv-scanner from PATH
	// VulnerabilityDir holds the downloaded vulnerability data. Empty uses the
	// user's cache directory.
	VulnerabilityDir string

	// FunctionPrefix starts project Web Function names (APP2IT_FUNCTION_PREFIX,
	// default "app2it-"; Terraform's function_prefix sets it).
	FunctionPrefix string
	// DatabasePrefix starts the names of tenant databases and roles
	// (APP2IT_DATABASE_PREFIX, default "app2it"): "<prefix>_<project ID>".
	DatabasePrefix string
	BuildCacheDir  string // npm cache shared by builds; empty = no shared cache
	ArtifactStore  string // "local" or "s3"
	ArtifactDir    string // where the local artifact store writes bundles

	// Deployer (Phase 4)
	Deployer             string // "none" or "lambdaweb"
	DeployTimeout        time.Duration
	LambdaWebEndpointURL string // optional emulator endpoint for lambdaweb
	NetworkConnectorARN  string // optional VPC access for Web Functions
	LambdaTimeoutSeconds int
	LambdaMaxConcurrency int

	// AWS Infrastructure
	AWSRegion                  string
	AWSEndpointURL             string // Optional: for Floci / LocalStack testing
	AWSArtifactBucket          string
	AWSPagesBucket             string // single pages; empty turns publishing them off
	AWSExecutionRoleARN        string
	ProjectRolePrefix          string
	ProjectRoleBoundaryARN     string
	AWSAppSubnetIDs            []string
	AWSLambdaSecurityGroupID   string
	CloudFrontDistributionARN  string
	CloudFrontKeyValueStoreARN string
	CloudFrontDistributionID   string
	CloudFrontWildcardDomain   string

	// Tenant databases on the shared Aurora cluster. Configure
	// TenantDBAdminURL (development) or TenantDBSecretARN (production).
	TenantDBAdminURL        string
	TenantDBSecretARN       string
	TenantDBHost            string // cluster endpoint apps connect to
	TenantDBPort            int
	TenantDBSSLMode         string // default: require in production, disable otherwise
	TenantDBConnectionLimit int
}

// Load loads configuration from environment variables with fallback defaults.
func Load() *Config {
	return &Config{
		LogForwarderARN:       getEnv("LOG_FORWARDER_ARN", ""),
		AppLogRetentionDays:   getEnvInt("APP2IT_APP_LOG_RETENTION_DAYS", 90),
		LogIngestToken:        getEnv("LOG_INGEST_TOKEN", ""),
		LogOwnerAccount:       getEnv("LOG_OWNER_ACCOUNT", ""),
		HTTPPort:              getEnvInt("HTTP_PORT", 4000),
		AppEnv:                getEnv("APP_ENV", "development"),
		GitHTTPPort:           getEnvInt("GIT_HTTP_PORT", 8080),
		GitReposRoot:          getEnv("GIT_REPOS_ROOT", "./data/repos"),
		GitBackupBucket:       getEnv("GIT_BACKUP_BUCKET", ""),
		GitBackupDir:          getEnv("GIT_BACKUP_DIR", ""),
		ControlPlaneURL:       getEnv("CONTROL_PLANE_URL", "http://localhost:4000"),
		GitPublicURL:          getEnv("GIT_PUBLIC_URL", "http://localhost:8080"),
		GitServerURL:          getEnv("GIT_SERVER_URL", "http://localhost:8080"),
		SecretsKMSKeyID:       getEnv("SECRETS_KMS_KEY_ID", ""),
		AppsKMSKeyARN:         getEnv("AWS_APPS_KMS_KEY_ARN", ""),
		SecretsKey:            getEnv("SECRETS_KEY", ""),
		SecretsKeyFile:        getEnv("SECRETS_KEY_FILE", "./data/secrets.key"),
		BootstrapAdminEmail:   getEnv("APP2IT_BOOTSTRAP_ADMIN_EMAIL", ""),
		BootstrapAdminToken:   getEnv("APP2IT_BOOTSTRAP_ADMIN_TOKEN", ""),
		OIDCIssuerURL:         getEnv("OIDC_ISSUER_URL", ""),
		OIDCClientID:          getEnv("OIDC_CLIENT_ID", ""),
		OIDCClientSecret:      getEnv("OIDC_CLIENT_SECRET", ""),
		PublicURL:             getEnv("APP2IT_PUBLIC_URL", getEnv("GIT_PUBLIC_URL", "http://localhost:4000")),
		SSOCLITokenTTL:        getEnvDuration("SSO_CLI_TOKEN_TTL", 12*time.Hour),
		SSOBrowserIdleTimeout: getEnvBrowserDuration("SSO_BROWSER_IDLE_TIMEOUT", time.Hour),
		SSOBrowserMaxLifetime: getEnvBrowserDuration("SSO_BROWSER_MAX_LIFETIME", 24*time.Hour),
		TokenMaxLifetime:      getEnvBrowserDuration("APP2IT_TOKEN_MAX_LIFETIME", 0),
		AuditLogGroup:         getEnv("AUDIT_LOG_GROUP", ""),
		GitHubAppID:           int64(getEnvInt("GITHUB_APP_ID", 0)),
		GitHubAppPrivateKey:   getEnv("GITHUB_APP_PRIVATE_KEY", ""),
		GitHubWebhookSecret:   getEnv("GITHUB_WEBHOOK_SECRET", ""),
		GitHubAPIURL:          getEnv("GITHUB_API_URL", "https://api.github.com"),
		GitHubWebURL:          getEnv("GITHUB_WEB_URL", "https://github.com"),
		InternalAPIToken:      getEnv("APP2IT_INTERNAL_TOKEN", ""),
		StoreDriver:           getEnv("STORE_DRIVER", "memory"),
		DatabaseURL:           getEnv("DATABASE_URL", "postgres://postgres:postgres@localhost:5432/app2it_control_plane?sslmode=disable"),
		CheckSecrets:          getEnv("APP2IT_CHECK_SECRETS", ""),
		CheckDependencies:     getEnv("APP2IT_CHECK_DEPENDENCIES", ""),
		CheckSignIn:           getEnv("APP2IT_CHECK_SIGNIN", ""),
		CheckOwner:            getEnv("APP2IT_CHECK_OWNER", ""),
		PreviewRuntimes:       getEnv("APP2IT_PREVIEW_RUNTIMES", ""),
		GitleaksPath:          getEnv("APP2IT_GITLEAKS_PATH", ""),
		PgDumpPath:            getEnv("APP2IT_PG_DUMP_PATH", ""),
		OSVScannerPath:        getEnv("APP2IT_OSV_SCANNER_PATH", ""),
		VulnerabilityDir:      getEnv("APP2IT_VULNERABILITY_DIR", ""),
		FunctionPrefix:        getEnv("APP2IT_FUNCTION_PREFIX", "app2it-"),
		DatabasePrefix:        getEnv("APP2IT_DATABASE_PREFIX", "app2it"),
		BuildConcurrency:      getEnvInt("BUILD_CONCURRENCY", 2),
		BuildTimeout:          getEnvDuration("BUILD_TIMEOUT", 15*time.Minute),
		BuildExecutor:         getEnv("BUILD_EXECUTOR", "container"),
		BuildEC2: buildvm.Config{
			Installation:    getEnv("BUILD_EC2_INSTALLATION", ""),
			AMI:             getEnv("BUILD_EC2_AMI", ""),
			InstanceType:    getEnv("BUILD_EC2_INSTANCE_TYPE", "m7g.large"),
			SubnetID:        getEnv("BUILD_EC2_SUBNET_ID", ""),
			SecurityGroupID: getEnv("BUILD_EC2_SECURITY_GROUP_ID", ""),
			DiskGiB:         int32(getEnvInt("BUILD_EC2_DISK_GIB", 24)),
			ProxyURL:        getEnv("BUILD_EC2_PROXY_URL", ""),
		},
		BuildCodeBuild: codebuild.Config{
			Project:         getEnv("BUILD_CODEBUILD_PROJECT", ""),
			Bucket:          getEnv("BUILD_CODEBUILD_BUCKET", ""),
			TransferRoleARN: getEnv("BUILD_CODEBUILD_TRANSFER_ROLE_ARN", ""),
			AgentPath:       getEnv("BUILD_CODEBUILD_AGENT", besideExecutable("build-agent")),
		},
		BuildImage:                 getEnv("BUILD_IMAGE", "public.ecr.aws/lambda/nodejs:24"),
		BuildCPUs:                  getEnv("BUILD_CPUS", "2"),
		BuildMemory:                getEnv("BUILD_MEMORY", "4G"),
		BuildMaxWorkspace:          getEnv("BUILD_MAX_WORKSPACE", "10G"),
		BuildWorkDir:               getEnv("BUILD_WORK_DIR", ""),
		BuildCacheDir:              getEnv("BUILD_CACHE_DIR", ""),
		ArtifactStore:              getEnv("ARTIFACT_STORE", "local"),
		ArtifactDir:                getEnv("ARTIFACT_DIR", "./data/artifacts"),
		Deployer:                   getEnv("DEPLOYER", "none"),
		DeployTimeout:              getEnvDuration("DEPLOY_TIMEOUT", 10*time.Minute),
		LambdaWebEndpointURL:       getEnv("LAMBDAWEB_ENDPOINT_URL", ""),
		NetworkConnectorARN:        getEnv("LAMBDA_NETWORK_CONNECTOR_ARN", ""),
		LambdaTimeoutSeconds:       getEnvInt("LAMBDA_TIMEOUT_SECONDS", 30),
		LambdaMaxConcurrency:       getEnvInt("LAMBDA_MAX_CONCURRENCY", 64),
		AWSRegion:                  getEnv("AWS_REGION", "us-east-1"),
		AWSEndpointURL:             getEnv("AWS_ENDPOINT_URL", ""),
		AWSArtifactBucket:          getEnv("AWS_ARTIFACT_BUCKET", "app2it-bundles"),
		AWSExecutionRoleARN:        getEnv("AWS_EXECUTION_ROLE_ARN", ""),
		ProjectRolePrefix:          getEnv("PROJECT_EXECUTION_ROLE_PREFIX", ""),
		ProjectRoleBoundaryARN:     getEnv("PROJECT_EXECUTION_BOUNDARY_ARN", ""),
		AWSAppSubnetIDs:            getEnvSlice("AWS_APP_SUBNET_IDS", []string{"subnet-0123456789abcdef0", "subnet-0123456789abcdef1"}),
		AWSLambdaSecurityGroupID:   getEnv("AWS_LAMBDA_SECURITY_GROUP_ID", "sg-0123456789abcdef0"),
		CloudFrontDistributionARN:  getEnv("CLOUDFRONT_DISTRIBUTION_ARN", ""),
		CloudFrontKeyValueStoreARN: getEnv("CLOUDFRONT_KEY_VALUE_STORE_ARN", ""),
		CloudFrontDistributionID:   getEnv("CLOUDFRONT_DISTRIBUTION_ID", ""),
		AWSPagesBucket:             getEnv("AWS_PAGES_BUCKET", ""),
		CloudFrontWildcardDomain:   getEnv("CLOUDFRONT_WILDCARD_DOMAIN", ""),
		TenantDBAdminURL:           getEnv("TENANT_DB_ADMIN_URL", ""),
		TenantDBSecretARN:          getEnv("TENANT_DB_SECRET_ARN", ""),
		TenantDBHost:               getEnv("TENANT_DB_HOST", ""),
		TenantDBPort:               getEnvInt("TENANT_DB_PORT", 5432),
		TenantDBSSLMode:            getEnv("TENANT_DB_SSLMODE", ""),
		TenantDBConnectionLimit:    getEnvInt("TENANT_DB_CONNECTION_LIMIT", 20),
	}
}

// Validate rejects configurations that are unsafe or unusable.
func (c *Config) Validate() error {
	if err := validRetention(c.AppLogRetentionDays); err != nil {
		return err
	}
	idle, maximum := c.SSOBrowserIdleTimeout, c.SSOBrowserMaxLifetime
	if idle == 0 {
		idle = time.Hour
	}
	if maximum == 0 {
		maximum = 24 * time.Hour
	}
	if idle < time.Second || idle > maximum || maximum > 7*24*time.Hour {
		return errors.New("SSO_BROWSER_IDLE_TIMEOUT and SSO_BROWSER_MAX_LIFETIME require valid durations with 1s <= idle <= maximum <= 168h")
	}

	if d := c.TokenMaxLifetime; d != 0 && (d < 24*time.Hour || d > 366*24*time.Hour) {
		return errors.New("APP2IT_TOKEN_MAX_LIFETIME must be a duration from 24h to 8784h")
	}
	if _, err := c.BuildMaxWorkspaceBytes(); err != nil {
		return err
	}
	for name, value := range map[string]string{"APP2IT_CHECK_SECRETS": c.CheckSecrets, "APP2IT_CHECK_DEPENDENCIES": c.CheckDependencies, "APP2IT_CHECK_SIGNIN": c.CheckSignIn, "APP2IT_CHECK_OWNER": c.CheckOwner} {
		if value != "" && value != "off" && value != "report" && value != "block" {
			return fmt.Errorf("%s must be off, report or block", name)
		}
	}
	if v := c.PreviewRuntimes; v != "" && v != "allow" && v != "refuse" {
		return errors.New("APP2IT_PREVIEW_RUNTIMES must be allow or refuse")
	}
	if c.CheckSignIn == "block" && c.OIDCIssuerURL == "" {
		return errors.New("APP2IT_CHECK_SIGNIN=block needs single sign-on: app sign-in depends on it. Configure OIDC, or use report")
	}
	if c.AppEnv == "production" {
		// /internal/ endpoints are unauthenticated without the shared token.
		if len(c.InternalAPIToken) < 32 {
			return errors.New("APP2IT_INTERNAL_TOKEN of at least 32 characters is required when APP_ENV=production")
		}
		// One npm cache mounted into every tenant's builds lets a build
		// poison packages that other projects then install.
		if c.BuildCacheDir != "" {
			return errors.New("BUILD_CACHE_DIR shares a package cache between tenants and is not allowed when APP_ENV=production")
		}
	}
	if c.OIDCIssuerURL != "" {
		if c.OIDCClientID == "" || c.OIDCClientSecret == "" {
			return errors.New("single sign-on (OIDC_ISSUER_URL) requires OIDC_CLIENT_ID and OIDC_CLIENT_SECRET")
		}
		if c.AppEnv == "production" && (!strings.HasPrefix(c.OIDCIssuerURL, "https://") || !strings.HasPrefix(c.PublicURL, "https://")) {
			return errors.New("single sign-on requires https issuer and public URLs when APP_ENV=production")
		}
		if c.SSOCLITokenTTL <= 0 || c.SSOCLITokenTTL > 7*24*time.Hour {
			return errors.New("SSO_CLI_TOKEN_TTL must be between 1s and 168h")
		}
	}
	if c.GitHubAppID != 0 || c.GitHubAppPrivateKey != "" || c.GitHubWebhookSecret != "" {
		if c.GitHubAppID <= 0 || c.GitHubAppPrivateKey == "" || len(c.GitHubWebhookSecret) < 20 {
			return errors.New("the GitHub App needs GITHUB_APP_ID, GITHUB_APP_PRIVATE_KEY and a GITHUB_WEBHOOK_SECRET of at least 20 characters")
		}
		if !strings.HasPrefix(c.GitHubAPIURL, "https://") || !strings.HasPrefix(c.GitHubWebURL, "https://") {
			return errors.New("GITHUB_API_URL and GITHUB_WEB_URL must use https")
		}
	}
	if (c.LogIngestToken != "") != (c.LogOwnerAccount != "") {
		return errors.New("log ingestion requires LOG_INGEST_TOKEN and LOG_OWNER_ACCOUNT")
	}
	if c.LogIngestToken != "" && len(c.LogIngestToken) < 32 {
		return errors.New("LOG_INGEST_TOKEN must contain at least 32 characters")
	}
	if c.CloudFrontDistributionARN != "" || c.CloudFrontKeyValueStoreARN != "" {
		if c.CloudFrontDistributionARN == "" || c.CloudFrontKeyValueStoreARN == "" || c.CloudFrontWildcardDomain == "" || c.Deployer != "lambdaweb" {
			return errors.New("routing requires Lambda Web Functions, distribution ARN, KeyValueStore ARN and platform domain")
		}
	}
	if c.AWSPagesBucket != "" && c.CloudFrontDistributionARN == "" {
		return errors.New("AWS_PAGES_BUCKET requires routing, because CloudFront serves the pages")
	}
	switch c.StoreDriver {
	case "memory":
		if c.AppEnv == "production" {
			return errors.New("STORE_DRIVER=memory loses all state on restart and is not allowed when APP_ENV=production")
		}
	case "postgres":
		if c.DatabaseURL == "" {
			return errors.New("STORE_DRIVER=postgres requires DATABASE_URL")
		}
	default:
		return fmt.Errorf("unknown STORE_DRIVER %q (want memory or postgres)", c.StoreDriver)
	}

	if c.AppEnv == "production" && c.Deployer == "lambdaweb" && c.AppsKMSKeyARN == "" {
		return errors.New("AWS_APPS_KMS_KEY_ARN is required when APP_ENV=production: without it, people who can read a function in AWS can read its app's secrets")
	}
	if c.AppEnv == "production" && c.SecretsKMSKeyID == "" {
		return errors.New("SECRETS_KMS_KEY_ID is required when APP_ENV=production (local secret keys are for development)")
	}

	switch c.ArtifactStore {
	case "local":
		if c.AppEnv == "production" {
			return errors.New("ARTIFACT_STORE=local is for development; use s3 when APP_ENV=production")
		}
	case "s3":
		if c.AWSArtifactBucket == "" {
			return errors.New("ARTIFACT_STORE=s3 requires AWS_ARTIFACT_BUCKET")
		}
	default:
		return fmt.Errorf("unknown ARTIFACT_STORE %q (want local or s3)", c.ArtifactStore)
	}
	switch c.BuildExecutor {
	case "ec2":
		c.BuildEC2.WorkspaceLimit, _ = c.BuildMaxWorkspaceBytes()
		if err := c.BuildEC2.Validate(); err != nil {
			return err
		}
		if c.BuildTimeout <= 0 || c.BuildTimeout > time.Hour {
			return errors.New("EC2 builds require BUILD_TIMEOUT greater than zero and at most 1h")
		}
		if c.BuildCacheDir != "" {
			return errors.New("EC2 builds do not support shared BUILD_CACHE_DIR")
		}
	case "codebuild":
		c.BuildCodeBuild.WorkspaceLimit, _ = c.BuildMaxWorkspaceBytes()
		if err := c.BuildCodeBuild.Validate(); err != nil {
			return err
		}
		if c.BuildTimeout > codebuild.MaxTimeout {
			return fmt.Errorf("CodeBuild builds require BUILD_TIMEOUT of at most %s", codebuild.MaxTimeout)
		}
		if c.BuildCacheDir != "" {
			return errors.New("CodeBuild builds do not support shared BUILD_CACHE_DIR")
		}
	case "container":
	case "local":
		if c.AppEnv == "production" {
			return errors.New("BUILD_EXECUTOR=local runs builds unsandboxed and is not allowed when APP_ENV=production")
		}
	default:
		return fmt.Errorf("unknown BUILD_EXECUTOR %q (want container, codebuild, ec2 or local)", c.BuildExecutor)
	}
	if c.TenantDBAdminURL != "" && c.TenantDBSecretARN != "" {
		return errors.New("set either TENANT_DB_ADMIN_URL or TENANT_DB_SECRET_ARN, not both")
	}
	if c.TenantDBSecretARN != "" && c.TenantDBHost == "" {
		return errors.New("TENANT_DB_SECRET_ARN requires TENANT_DB_HOST (the cluster endpoint)")
	}
	if c.AppEnv == "production" && c.TenantDBAdminURL != "" {
		return errors.New("TENANT_DB_ADMIN_URL is for development; use TENANT_DB_SECRET_ARN when APP_ENV=production")
	}
	if c.AppEnv == "production" && c.TenantDBSSLMode == "disable" {
		return errors.New("TENANT_DB_SSLMODE=disable is not allowed when APP_ENV=production")
	}
	if c.TenantDBConnectionLimit < 1 {
		return errors.New("TENANT_DB_CONNECTION_LIMIT must be at least 1")
	}

	switch c.Deployer {
	case "none":
		if c.AppEnv == "production" {
			return errors.New("DEPLOYER=none only builds; set DEPLOYER=lambdaweb when APP_ENV=production")
		}
	case "lambdaweb":
		if c.ArtifactStore != "s3" {
			return errors.New("DEPLOYER=lambdaweb loads code from S3; set ARTIFACT_STORE=s3 with a versioned bucket")
		}
		if c.AWSExecutionRoleARN == "" && c.ProjectRolePrefix == "" {
			return errors.New("DEPLOYER=lambdaweb requires a role for apps: PROJECT_EXECUTION_ROLE_PREFIX and PROJECT_EXECUTION_BOUNDARY_ARN for one each, or AWS_EXECUTION_ROLE_ARN for one they share")
		}
		if c.LambdaTimeoutSeconds < 3 || c.LambdaTimeoutSeconds > 900 {
			return errors.New("LAMBDA_TIMEOUT_SECONDS must be between 3 and 900")
		}
		if c.LambdaMaxConcurrency < 1 || c.LambdaMaxConcurrency > 128 {
			return errors.New("LAMBDA_MAX_CONCURRENCY must be between 1 and 128")
		}
	default:
		return fmt.Errorf("unknown DEPLOYER %q (want none or lambdaweb)", c.Deployer)
	}
	if c.ProjectRolePrefix != "" || c.ProjectRoleBoundaryARN != "" {
		if c.Deployer != "lambdaweb" {
			return errors.New("project execution roles require DEPLOYER=lambdaweb")
		}
		if err := (deployer.RoleSettings{Prefix: c.ProjectRolePrefix, BoundaryARN: c.ProjectRoleBoundaryARN, Region: c.AWSRegion}).Validate(); err != nil {
			return err
		}
	}
	if c.BuildConcurrency < 1 {
		return errors.New("BUILD_CONCURRENCY must be at least 1")
	}
	if c.BuildTimeout <= 0 {
		return errors.New("BUILD_TIMEOUT must be positive")
	}
	return nil
}

// BuildMaxWorkspaceBytes parses BUILD_MAX_WORKSPACE: a whole number of bytes
// with an optional K, M, G or T suffix (powers of 1024). 0 disables the cap;
// unset means 10G.
func (c *Config) BuildMaxWorkspaceBytes() (int64, error) {
	v := strings.ToUpper(strings.TrimSpace(c.BuildMaxWorkspace))
	if v == "" {
		return 10 << 30, nil // default
	}
	shift := 0
	if n := len(v); n > 0 {
		switch v[n-1] {
		case 'K':
			shift = 10
		case 'M':
			shift = 20
		case 'G':
			shift = 30
		case 'T':
			shift = 40
		}
		if shift > 0 {
			v = v[:n-1]
		}
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 || n > (1<<62)>>shift {
		return 0, fmt.Errorf("BUILD_MAX_WORKSPACE %q must be a size such as 10G (or 0 to disable)", c.BuildMaxWorkspace)
	}
	return n << shift, nil
}

// TenantDBEnabled reports whether tenant database provisioning is configured.
func (c *Config) TenantDBEnabled() bool {
	return c.TenantDBAdminURL != "" || c.TenantDBSecretARN != ""
}

// TenantSSLMode is the sslmode put in tenant DATABASE_URLs.
func (c *Config) TenantSSLMode() string {
	switch {
	case c.TenantDBSSLMode != "":
		return c.TenantDBSSLMode
	case c.AppEnv == "production":
		return "require"
	default:
		return "disable"
	}
}

// lookupEnv reads a setting from the environment.
func lookupEnv(key string) string {
	return os.Getenv(key)
}

func getEnv(key, defaultVal string) string {
	if val := lookupEnv(key); val != "" {
		return val
	}
	return defaultVal
}

func getEnvInt(key string, defaultVal int) int {
	if val := lookupEnv(key); val != "" {
		if i, err := strconv.Atoi(val); err == nil {
			return i
		}
	}
	return defaultVal
}

func getEnvDuration(key string, defaultVal time.Duration) time.Duration {
	if val := lookupEnv(key); val != "" {
		if d, err := time.ParseDuration(val); err == nil {
			return d
		}
	}
	return defaultVal
}

func getEnvSlice(key string, defaultVal []string) []string {
	if val := lookupEnv(key); val != "" {
		parts := strings.Split(val, ",")
		var cleaned []string
		for _, p := range parts {
			if s := strings.TrimSpace(p); s != "" {
				cleaned = append(cleaned, s)
			}
		}
		if len(cleaned) > 0 {
			return cleaned
		}
	}
	return defaultVal
}

// Invalid explicit browser policy fails validation instead of silently weakening it.
func getEnvBrowserDuration(key string, defaultVal time.Duration) time.Duration {
	value := lookupEnv(key)
	if value == "" {
		return defaultVal
	}
	d, err := time.ParseDuration(value)
	if err != nil || d <= 0 {
		return -1
	}
	return d
}

// validRetention accepts 0, which keeps logs indefinitely, or a retention
// CloudWatch Logs supports.
func validRetention(days int) error {
	switch days {
	case 0, 1, 3, 5, 7, 14, 30, 60, 90, 120, 150, 180, 365, 400, 545, 731, 1096, 1827, 2192, 2557, 2922, 3288, 3653:
		return nil
	}
	return fmt.Errorf("APP2IT_APP_LOG_RETENTION_DAYS=%d isn't a CloudWatch Logs retention: use 0 (keep forever) or 1, 3, 5, 7, 14, 30, 60, 90, 120, 150, 180, 365, 400, 545, 731, 1096, 1827, 2192, 2557, 2922, 3288 or 3653", days)
}

// besideExecutable is the path of a file installed next to this program.
func besideExecutable(name string) string {
	self, err := os.Executable()
	if err != nil {
		return name
	}
	return filepath.Join(filepath.Dir(self), name)
}
