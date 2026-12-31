package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	awscodebuild "github.com/aws/aws-sdk-go-v2/service/codebuild"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/app2it/app2it/internal/config"
	"github.com/app2it/app2it/internal/container"
	"github.com/app2it/app2it/internal/version"
	"github.com/app2it/app2it/pkg/api"
	"github.com/app2it/app2it/pkg/appauth"
	"github.com/app2it/app2it/pkg/auditexport"
	"github.com/app2it/app2it/pkg/auth"
	"github.com/app2it/app2it/pkg/builder"
	"github.com/app2it/app2it/pkg/buildvm"
	"github.com/app2it/app2it/pkg/checks"
	"github.com/app2it/app2it/pkg/codebuild"
	"github.com/app2it/app2it/pkg/dbprov"
	"github.com/app2it/app2it/pkg/deployer"
	"github.com/app2it/app2it/pkg/gitengine"
	"github.com/app2it/app2it/pkg/github"
	"github.com/app2it/app2it/pkg/health"
	"github.com/app2it/app2it/pkg/jobs"
	"github.com/app2it/app2it/pkg/livecheck"
	"github.com/app2it/app2it/pkg/logger"
	"github.com/app2it/app2it/pkg/pages"
	"github.com/app2it/app2it/pkg/previews"
	"github.com/app2it/app2it/pkg/router"
	"github.com/app2it/app2it/pkg/secrets"
	"github.com/app2it/app2it/pkg/sso"
	"github.com/app2it/app2it/pkg/store"
	"github.com/app2it/app2it/pkg/teardown"
	"github.com/app2it/app2it/pkg/usage"
	"github.com/app2it/app2it/web"
)

func main() {
	cfg := config.Load()

	log.Printf("[app2it-control-plane] app2it %s initializing in %s mode on port %d...", version.String(), cfg.AppEnv, cfg.HTTPPort)

	if err := cfg.Validate(); err != nil {
		log.Fatalf("[app2it-control-plane] Invalid configuration: %v", err)
	}
	if len(os.Args) > 1 && os.Args[1] == "init-metadata" {
		if err := initMetadata(cfg); err != nil {
			log.Fatalf("[app2it-control-plane] Initialize metadata database: %v", err)
		}
		log.Printf("[app2it-control-plane] Metadata database initialized and migrated")
		return
	}

	// Initialize State Store
	openCtx, cancelOpen := context.WithTimeout(context.Background(), 30*time.Second)
	st, err := store.Open(openCtx, cfg.StoreDriver, cfg.DatabaseURL)
	cancelOpen()
	if err != nil {
		log.Fatalf("[app2it-control-plane] Failed to open %s store: %v", cfg.StoreDriver, err)
	}
	defer st.Close()
	log.Printf("[app2it-control-plane] Using %s store", cfg.StoreDriver)

	// Encrypt secrets at rest.
	var keys secrets.KeyWrapper
	if cfg.SecretsKMSKeyID != "" {
		keys, err = secrets.NewKMSKey(context.Background(), cfg.AWSRegion, cfg.AWSEndpointURL, cfg.SecretsKMSKeyID)
		if err != nil {
			log.Fatalf("[app2it-control-plane] Secrets KMS key: %v", err)
		}
		log.Printf("[app2it-control-plane] Secrets encrypted with KMS key %s", cfg.SecretsKMSKeyID)
	} else {
		local, created, err := secrets.LoadLocalKey(cfg.SecretsKey, cfg.SecretsKeyFile)
		if err != nil {
			log.Fatalf("[app2it-control-plane] Secrets key: %v", err)
		}
		if created {
			log.Printf("[app2it-control-plane] Created secrets key %s; keep it, or encrypted values become unreadable", cfg.SecretsKeyFile)
		}
		keys = local
		log.Printf("[app2it-control-plane] Secrets encrypted with a local key (development only)")
	}
	encrypted := store.NewEncrypted(st, secrets.New(keys))
	migCtx, cancelMig := context.WithTimeout(context.Background(), time.Minute)
	if n, err := encrypted.ReencryptPlaintext(migCtx); err != nil {
		log.Fatalf("[app2it-control-plane] Encrypt existing secrets: %v", err)
	} else if n > 0 {
		log.Printf("[app2it-control-plane] Encrypted %d existing plaintext value(s)", n)
	}
	cancelMig()
	// From here on, everything uses the encrypting store. (The deferred Close
	// above already captured the underlying store.)
	st = encrypted
	if cfg.StoreDriver == "memory" {
		log.Printf("[app2it-control-plane] WARNING: memory store loses all state on restart")
	}

	bootCtx, cancelBoot := context.WithTimeout(context.Background(), 10*time.Second)
	created, err := auth.Bootstrap(bootCtx, st, cfg.BootstrapAdminEmail, cfg.BootstrapAdminToken)
	cancelBoot()
	switch {
	case err != nil:
		log.Fatalf("[app2it-control-plane] Bootstrap admin: %v", err)
	case created:
		log.Printf("[app2it-control-plane] Created bootstrap admin %s", cfg.BootstrapAdminEmail)
	case cfg.BootstrapAdminEmail != "":
		log.Printf("[app2it-control-plane] Users already exist; ignoring APP2IT_BOOTSTRAP_ADMIN_* settings")
	}

	artifacts, err := builder.OpenArtifactStore(context.Background(), cfg.ArtifactStore, cfg.ArtifactDir,
		cfg.AWSRegion, cfg.AWSEndpointURL, cfg.AWSArtifactBucket)
	if err != nil {
		log.Fatalf("[app2it-control-plane] Artifact store: %v", err)
	}
	var executor builder.Executor
	var vmExecutor *buildvm.Executor
	switch cfg.BuildExecutor {
	case "ec2":
		awsCfg, err := awsconfig.LoadDefaultConfig(context.Background(), awsconfig.WithRegion(cfg.AWSRegion))
		if err != nil {
			log.Fatalf("[app2it-control-plane] EC2 builder: %v", err)
		}
		vmExecutor = &buildvm.Executor{API: ec2.NewFromConfig(awsCfg), Config: cfg.BuildEC2}
		executor = vmExecutor
		log.Printf("[app2it-control-plane] Builds run on disposable EC2 instances (%s)", cfg.BuildEC2.InstanceType)
	case "codebuild":
		awsCfg, err := awsconfig.LoadDefaultConfig(context.Background(), awsconfig.WithRegion(cfg.AWSRegion))
		if err != nil {
			log.Fatalf("[app2it-control-plane] CodeBuild builder: %v", err)
		}
		if _, err := os.Stat(cfg.BuildCodeBuild.AgentPath); err != nil {
			log.Fatalf("[app2it-control-plane] CodeBuild builder: build agent: %v", err)
		}
		executor = &codebuild.Executor{API: awscodebuild.NewFromConfig(awsCfg), Logs: cloudwatchlogs.NewFromConfig(awsCfg), Config: cfg.BuildCodeBuild,
			Transfer: &codebuild.S3Transfer{STS: sts.NewFromConfig(awsCfg), RoleARN: cfg.BuildCodeBuild.TransferRoleARN, Bucket: cfg.BuildCodeBuild.Bucket, KeyARN: cfg.AppsKMSKeyARN, Region: cfg.AWSRegion}}
		log.Printf("[app2it-control-plane] Builds run on CodeBuild (project %s)", cfg.BuildCodeBuild.Project)
	case "container":
		rt := container.Detect()
		if rt == "" {
			log.Fatalf("[app2it-control-plane] BUILD_EXECUTOR=container but no container runtime was found (install Apple container on macOS or Docker elsewhere, or set BUILD_EXECUTOR=local)")
		}
		executor = &builder.ContainerExecutor{Runtime: rt, Image: cfg.BuildImage, CPUs: cfg.BuildCPUs, Memory: cfg.BuildMemory, CacheDir: cfg.BuildCacheDir}
		log.Printf("[app2it-control-plane] Builds run in containers via %q (%s, %s)", rt, cfg.BuildImage, builder.DefaultBuildPlatform)
	case "local":
		executor = &builder.LocalExecutor{CacheDir: cfg.BuildCacheDir}
		log.Printf("[app2it-control-plane] WARNING: builds run unsandboxed on this machine (BUILD_EXECUTOR=local); do not build untrusted code, and native modules will not match Lambda")
	}
	gitServer := &gitengine.Client{BaseURL: cfg.GitServerURL, Token: cfg.InternalAPIToken}
	logs := logger.NewBroker(256, 1<<20, 128)
	defer logs.Close()
	pool := &builder.Pool{
		LogOutput: func(projectID, deploymentID string, fragment []byte) {
			logs.Publish(projectID+"/"+deploymentID, "build", string(fragment))
		},
		Store:       st,
		Source:      gitServer,
		Executor:    executor,
		Artifacts:   artifacts,
		Concurrency: cfg.BuildConcurrency,
		Timeout:     cfg.BuildTimeout,
		WorkDir:     cfg.BuildWorkDir,
	}
	pool.MaxWorkspaceBytes, _ = cfg.BuildMaxWorkspaceBytes() // checked by Validate
	pool.AllowPreviewRuntimes = cfg.PreviewRuntimes == "allow"
	deployer.SetFunctionPrefix(cfg.FunctionPrefix)
	secretsMode, _ := checks.ParseMode(cfg.CheckSecrets) // checked by Validate
	signInMode, _ := checks.ParseMode(cfg.CheckSignIn)
	ownerMode, _ := checks.ParseMode(cfg.CheckOwner)
	dependenciesMode, _ := checks.ParseMode(cfg.CheckDependencies)
	checker := &checks.Checker{Policy: checks.Policy{Secrets: secretsMode, Dependencies: dependenciesMode, SignIn: signInMode, Owner: ownerMode},
		Scanner: &checks.Gitleaks{Path: scannerPath(cfg.GitleaksPath, "gitleaks")}, Store: st}
	pool.Checks = checker
	var vulnerabilities *checks.VulnerabilityDatabase // nil: no dependency check, so nothing to download
	if dependenciesMode != checks.Off {
		vulnerabilities = newVulnerabilityDatabase(cfg)
	}
	if vulnerabilities != nil {
		checker.Packages = checks.NewOSVScanner(scannerPath(cfg.OSVScannerPath, "osv-scanner"), vulnerabilities)
	}
	log.Printf("[app2it-control-plane] Deploy checks: secrets %s, dependencies %s, sign-in %s, owner %s", secretsMode, dependenciesMode, signInMode, ownerMode)
	log.Printf("[app2it-control-plane] Builder: %d worker(s), %s timeout, %s artifacts, %s workspace cap", cfg.BuildConcurrency, cfg.BuildTimeout, cfg.ArtifactStore, cfg.BuildMaxWorkspace)
	routeRunCtx, stopRouting := context.WithCancel(context.Background())
	defer stopRouting()
	var routeRunDone chan struct{}
	reaper := &previews.Reaper{Store: st}
	cleaner := &teardown.Cleaner{Store: st, Repos: gitServer}
	if b, ok := artifacts.(teardown.Bundles); ok {
		cleaner.Bundles = b
	}
	var links api.PreviewLinks
	var seals appauth.SealKeySource                                                              // nil: managed authentication answers 503 on app hosts
	var jobDirect func(ctx context.Context, projectID, endpoint string, req *http.Request) error // nil: jobs call the public URL
	var publisher *pages.Publisher                                                               // nil: publishing pages is refused
	var protection api.AppProtection                                                             // nil: turning on app2it sign-in is refused
	if cfg.Deployer == "lambdaweb" {
		d, err := deployer.New(context.Background(), cfg.AWSRegion, cfg.LambdaWebEndpointURL, deployer.Config{
			Bucket:                 cfg.AWSArtifactBucket,
			ExecutionRoleARN:       cfg.AWSExecutionRoleARN,
			ProjectRolePrefix:      cfg.ProjectRolePrefix,
			ProjectRoleBoundaryARN: cfg.ProjectRoleBoundaryARN,
			NetworkConnectorARN:    cfg.NetworkConnectorARN,
			AppsKMSKeyARN:          cfg.AppsKMSKeyARN,
			TimeoutSeconds:         int32(cfg.LambdaTimeoutSeconds),
			MaxConcurrency:         int32(cfg.LambdaMaxConcurrency),
			AppAuthIssuer:          strings.TrimSuffix(cfg.PublicURL, "/"),
		})
		if err != nil {
			log.Fatalf("[app2it-control-plane] Deployer: %v", err)
		}
		if cfg.CloudFrontDistributionARN != "" {
			routeCtx, cancelRoutes := context.WithTimeout(context.Background(), 5*time.Minute)
			routes, routeErr := router.New(routeCtx, cfg.AWSRegion, cfg.CloudFrontKeyValueStoreARN, cfg.CloudFrontDistributionARN, cfg.CloudFrontWildcardDomain)
			if routeErr == nil {
				routes.Protections = st
				routeErr = routes.Backfill(routeCtx, st)
			}
			cancelRoutes()
			if routeErr != nil {
				log.Fatalf("[app2it-control-plane] Routing: %v", routeErr)
			}
			if cfg.AWSPagesBucket != "" {
				client, err := builder.NewS3Client(context.Background(), cfg.AWSRegion, cfg.AWSEndpointURL)
				if err != nil {
					log.Fatalf("[app2it-control-plane] Pages: %v", err)
				}
				storage := &pages.S3{Client: client, Bucket: cfg.AWSPagesBucket}
				publisher = &pages.Publisher{Store: st, Storage: storage, Routes: routes, Checks: checker, WorkDir: cfg.BuildWorkDir}
				cleaner.Pages = storage
				log.Printf("[app2it-control-plane] Publishing pages to bucket %s", cfg.AWSPagesBucket)
			}
			d.Routes = routes
			reaper.Routes, links, cleaner.Routes = routes, routes, routes
			seals = routes
			jobDirect = routes.DirectRequest
			// The edge sends sign-in to api.<domain>; protection is
			// enforceable only when that is this control plane.
			if strings.TrimSuffix(cfg.PublicURL, "/") == "https://api."+cfg.CloudFrontWildcardDomain {
				protection = routes
			}
			routeRunDone = make(chan struct{})
			go func() { defer close(routeRunDone); routes.Run(routeRunCtx, st, 30*time.Second) }()
		}
		if cfg.LogForwarderARN != "" || cfg.AppLogRetentionDays > 0 {
			subscriptions, err := logger.NewSubscriptions(context.Background(), cfg.AWSRegion, cfg.LogForwarderARN, int32(cfg.AppLogRetentionDays))
			if err != nil {
				log.Fatalf("[app2it-control-plane] Log subscriptions: %v", err)
			}
			d.Logs = subscriptions
		}
		pool.Releaser = d
		reaper.Endpoints = d
		cleaner.Functions = d
		groups, err := logger.NewLogGroups(context.Background(), cfg.AWSRegion)
		if err != nil {
			log.Fatalf("[app2it-control-plane] Log groups: %v", err)
		}
		cleaner.LogGroups = groups
		pool.DeployTimeout = cfg.DeployTimeout
		log.Printf("[app2it-control-plane] Deploying to Lambda Web Functions in %s (bucket %s)", cfg.AWSRegion, cfg.AWSArtifactBucket)
		if !deployer.LaunchRegion(cfg.AWSRegion) {
			log.Printf("[app2it-control-plane] WARNING: %s is not one of the Lambda Web Functions launch regions (%s)", cfg.AWSRegion, strings.Join(deployer.LaunchRegions, ", "))
		}
	} else {
		log.Printf("[app2it-control-plane] No deployer configured (DEPLOYER=none): successful builds end as BUILT")
	}
	ingest := api.NewLogIngestionHandler(st, logs, cfg.LogIngestToken, cfg.LogOwnerAccount, cfg.AWSRegion)
	apiOpts := []api.Option{api.WithOnQueued(pool.Notify), api.WithLogs(logs), api.WithTrees(gitServer),
		api.WithIdentity(api.IdentityInfo{Issuer: cfg.OIDCIssuerURL, ClientID: cfg.OIDCClientID}),
		api.WithSignInRequired(signInMode == checks.Block)}
	if links != nil {
		apiOpts = append(apiOpts, api.WithPreviewLinks(links))
	}
	if protection != nil {
		apiOpts = append(apiOpts, api.WithAppProtection(protection))
	}
	if publisher != nil {
		apiOpts = append(apiOpts, api.WithPages(publisher))
		go func() {
			if err := publisher.Reconcile(routeRunCtx); err != nil {
				log.Printf("[pages] ERROR: %v", err)
			}
		}()
	}
	var hostURL func(string) string = func(label string) string { return label }
	if links != nil {
		hostURL = links.HostURL
	}
	if cfg.GitHubAppID != 0 {
		app, err := github.NewApp(cfg.GitHubAppID, []byte(cfg.GitHubAppPrivateKey), cfg.GitHubAPIURL)
		if err != nil {
			log.Fatalf("[app2it-control-plane] GitHub App: %v", err)
		}
		apiOpts = append(apiOpts, api.WithGitHub(api.GitHubSettings{App: app, Mirror: gitServer,
			WebhookSecret: []byte(cfg.GitHubWebhookSecret), WebURL: cfg.GitHubWebURL}))
		pool.Events = (&github.Notifier{App: app, Store: st, HostURL: hostURL}).Deployment
		log.Printf("[app2it-control-plane] GitHub App %d enabled (%s)", cfg.GitHubAppID, cfg.GitHubWebURL)
	}
	jobKeys := &jobs.Keys{Store: st}
	pool.JobKeys = jobKeys
	pool.Tasks = &jobs.Tasks{Store: st, Keys: jobKeys, Direct: jobDirect}
	scheduler := &jobs.Scheduler{Store: st, Keys: jobKeys, Direct: jobDirect}
	apiOpts = append(apiOpts, api.WithJobs(scheduler))
	jobsDone := make(chan struct{})
	go func() { defer close(jobsDone); scheduler.Run(routeRunCtx) }()
	previewsDone := make(chan struct{})
	go func() { defer close(previewsDone); reaper.Run(routeRunCtx) }()
	teardownDone := make(chan struct{})
	go func() { defer close(teardownDone); cleaner.Run(routeRunCtx) }()
	var history *logger.History
	var usageMetrics usage.Metrics
	if cfg.Deployer == "lambdaweb" {
		usageCfg, err := awsconfig.LoadDefaultConfig(context.Background(), awsconfig.WithRegion(cfg.AWSRegion))
		if err != nil {
			log.Fatalf("[app2it-control-plane] Usage analytics: load AWS config: %v", err)
		}
		usageMetrics = usage.CloudWatch{API: cloudwatch.NewFromConfig(usageCfg)}
		h, err := logger.NewHistory(context.Background(), cfg.AWSRegion, cfg.LogOwnerAccount)
		if err != nil {
			log.Fatalf("[app2it-control-plane] Log history: %v", err)
		}
		history = h
		apiOpts = append(apiOpts, api.WithLogHistory(history))
	}
	if cfg.TenantDBEnabled() {
		prov, err := newProvisioner(cfg)
		if err != nil {
			log.Fatalf("[app2it-control-plane] Tenant databases: %v", err)
		}
		pool.Databases = prov
		if cfg.TenantDBSecretARN != "" {
			// Let tenant clients verify Aurora's certificate.
			pool.DatabaseCA = dbprov.RDSCABundle
		}
		apiOpts = append(apiOpts, api.WithDatabases(prov), api.WithDatabaseDumper(&dbprov.Dumper{Path: cfg.PgDumpPath}))
		log.Printf("[app2it-control-plane] Tenant databases on %s:%d (sslmode=%s, %d connections per project)", prov.Host, prov.Port, prov.SSLMode, prov.ConnectionLimit)
	} else {
		log.Printf("[app2it-control-plane] Tenant databases disabled (set TENANT_DB_ADMIN_URL or TENANT_DB_SECRET_ARN)")
	}
	started := time.Now()
	checks := []health.Check{
		health.API{Started: started},
		health.Database{DB: st},
		// Client nil: the check does not follow redirects; the monitor bounds it to 5s.
		health.Git{BaseURL: cfg.GitServerURL, Client: nil},
	}
	builds := health.Builds{DB: st, Activity: pool, ExecutorName: cfg.BuildExecutor, IdleLimit: pool.IdleLimit(), Started: started}
	if r, ok := executor.(health.Readiness); ok {
		builds.Executor = r
	}
	checks = append(checks, builds)
	if history != nil {
		checks = append(checks, health.Logs{DB: st, History: history, LastBatch: ingest.LastBatch})
	}
	if vulnerabilities != nil {
		checks = append(checks, health.Vulnerabilities{Data: vulnerabilities})
		go vulnerabilities.Run(routeRunCtx)
	}
	liveChecksDone := make(chan struct{})
	if vulnerabilities != nil {
		apiOpts = append(apiOpts, api.WithLiveChecks())
		watcher := &livecheck.Watcher{Store: st, Checker: checker, Source: gitServer, WorkDir: cfg.BuildWorkDir, Changed: vulnerabilities.Changed}
		go func() { defer close(liveChecksDone); watcher.Run(routeRunCtx) }()
	} else {
		close(liveChecksDone)
	}
	monitor := health.NewMonitor(checks)
	apiOpts = append(apiOpts, api.WithHealth(monitor))
	healthDone := make(chan struct{})
	go func() { defer close(healthDone); monitor.Run(routeRunCtx) }()
	apiOpts = append(apiOpts, api.WithUsage(&usage.Service{Metrics: usageMetrics, Store: st}))
	pruneDone := make(chan struct{})
	go func() { defer close(pruneDone); (&usage.Pruner{Store: st}).Run(routeRunCtx) }()
	if usageMetrics != nil {
		log.Printf("[app2it-control-plane] Usage analytics: CloudWatch metrics")
	} else {
		log.Printf("[app2it-control-plane] Usage analytics: metrics not configured")
	}
	log.Printf("[app2it-control-plane] Health: %d checks (executor %s reports readiness: %t)", len(checks), cfg.BuildExecutor, builds.Executor != nil)
	auditCtx, stopAudit := context.WithCancel(context.Background())
	defer stopAudit()
	if cfg.AuditLogGroup != "" {
		awsCfg, err := awsconfig.LoadDefaultConfig(context.Background(), awsconfig.WithRegion(cfg.AWSRegion))
		if err != nil {
			log.Fatalf("[app2it-control-plane] audit export: load AWS config: %v", err)
		}
		exporter := &auditexport.Exporter{Store: st, Sink: &auditexport.CloudWatch{
			API: cloudwatchlogs.NewFromConfig(awsCfg), Group: cfg.AuditLogGroup}}
		go exporter.Run(auditCtx)
		log.Printf("[app2it-control-plane] Exporting the audit log to CloudWatch Logs group %s", cfg.AuditLogGroup)
	}
	poolCtx, stopPool := context.WithCancel(context.Background())
	poolDone := make(chan struct{})
	vmReaperDone := make(chan struct{})
	if vmExecutor != nil {
		go func() { defer close(vmReaperDone); vmExecutor.RunReaper(poolCtx) }()
	} else {
		close(vmReaperDone)
	}
	go func() {
		pool.Run(poolCtx)
		close(poolDone)
	}()

	mux := http.NewServeMux()
	console, err := web.NewHandler()
	if err != nil {
		log.Fatalf("[app2it-control-plane] Console bundle: %v", err)
	}
	mux.Handle("/console", console)
	mux.Handle("/console/", console)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		fmt.Fprintf(w, `{"status":"ok","time":"%s"}`+"\n", time.Now().UTC().Format(time.RFC3339))
	})
	if cfg.InternalAPIToken == "" {
		log.Printf("[app2it-control-plane] WARNING: APP2IT_INTERNAL_TOKEN is not set; /internal/ endpoints are unauthenticated")
	}
	mux.Handle("GET /readyz", api.NewReadyzHandler(monitor))
	mux.Handle("POST /internal/logs", ingest)
	mux.Handle("/internal/", api.NewInternalHandler(st, cfg.InternalAPIToken, apiOpts...))
	mux.Handle("POST /webhooks/github", api.NewGitHubWebhookHandler(st, apiOpts...))
	var provider api.SSOProvider // nil: single sign-on is off
	if cfg.OIDCIssuerURL != "" {
		provider = sso.NewLazy(sso.Config{IssuerURL: cfg.OIDCIssuerURL, ClientID: cfg.OIDCClientID,
			ClientSecret: cfg.OIDCClientSecret, RedirectURL: strings.TrimSuffix(cfg.PublicURL, "/") + "/auth/callback"})
		log.Printf("[app2it-control-plane] Single sign-on through %s", cfg.OIDCIssuerURL)
	}
	browserSessions, err := api.NewBrowserSessions(st, api.BrowserOptions{
		Enabled: provider != nil, PublicURL: cfg.PublicURL,
		IdleTimeout: cfg.SSOBrowserIdleTimeout, MaxLifetime: cfg.SSOBrowserMaxLifetime,
	})
	if err != nil {
		log.Fatalf("[app2it-control-plane] Browser session configuration: %v", err)
	}
	apiOpts = append(apiOpts, api.WithBrowserSessions(browserSessions),
		api.WithTokenPolicy(api.TokenPolicy{Max: cfg.TokenMaxLifetime, SSO: provider != nil}))
	mux.Handle("/api/", api.NewHandler(st, gitServer, cfg.GitPublicURL, apiOpts...))
	mux.Handle("/scim/v2/", api.NewSCIMHandler(st, cfg.PublicURL))
	mux.Handle("/auth/", api.NewSSOHandler(st, provider, api.SSOOptions{PublicURL: cfg.PublicURL, CLITokenTTL: cfg.SSOCLITokenTTL, Browser: browserSessions}))
	appKeys := appauth.NewKeyRing(st)
	if err := appKeys.Ensure(context.Background()); err != nil {
		log.Printf("[app2it-control-plane] WARNING: app auth signing key: %v", err)
	}
	appAuth := api.NewAppAuthHandler(st, api.AppAuthOptions{Domain: cfg.CloudFrontWildcardDomain, PublicURL: cfg.PublicURL,
		Seals: seals, Keys: appKeys, Browser: browserSessions, SSO: provider != nil})
	mux.Handle("/_app2it/", appAuth)
	mux.Handle("/auth/app/", appAuth)
	mux.Handle("GET /.well-known/app2it/jwks.json", appAuth)
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			if err := appKeys.Prune(context.Background()); err != nil {
				log.Printf("[app2it-control-plane] app auth key prune: %v", err)
			}
		}
	}()

	srv := &http.Server{
		Addr:         fmt.Sprintf(":%d", cfg.HTTPPort),
		Handler:      mux,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
	}

	go func() {
		log.Printf("[app2it-control-plane] Listening on http://localhost:%d", cfg.HTTPPort)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("[app2it-control-plane] HTTP server failed: %v", err)
		}
	}()

	// Graceful shutdown
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	stopRouting()
	if routeRunDone != nil {
		select {
		case <-routeRunDone:
		case <-time.After(5 * time.Second):
			log.Printf("[router] shutdown timed out")
		}
	}
	select {
	case <-teardownDone:
	case <-time.After(5 * time.Second):
		log.Printf("[teardown] shutdown timed out")
	}
	select {
	case <-jobsDone:
	case <-time.After(5 * time.Second):
		log.Printf("[jobs] shutdown timed out")
	}
	select {
	case <-previewsDone:
	case <-time.After(5 * time.Second):
		log.Printf("[previews] shutdown timed out")
	}
	select {
	case <-healthDone:
	case <-time.After(5 * time.Second):
		log.Printf("[health] shutdown timed out")
	}
	select {
	case <-liveChecksDone:
	case <-time.After(5 * time.Second):
		log.Printf("[livecheck] shutdown timed out")
	}
	select {
	case <-pruneDone:
	case <-time.After(5 * time.Second):
		log.Printf("[usage] shutdown timed out")
	}

	log.Println("[app2it-control-plane] Shutting down gracefully...")
	logs.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("[app2it-control-plane] Forced shutdown: %v", err)
	}
	// Running builds are cancelled and recorded as FAILED; they can be redeployed.
	stopPool()
	select {
	case <-poolDone:
	case <-time.After(70 * time.Second):
		log.Printf("[app2it-control-plane] Builder did not stop in time")
	}
	<-vmReaperDone
}

// initMetadata gives the metadata database in DATABASE_URL to its own
// least-privilege role using the cluster admin credentials, then applies
// migrations as that role. The host installer runs it before the daemon.
func initMetadata(cfg *config.Config) error {
	if cfg.StoreDriver != "postgres" {
		return fmt.Errorf("init-metadata requires STORE_DRIVER=postgres")
	}
	if cfg.TenantDBAdminURL == "" && cfg.TenantDBSecretARN == "" {
		return fmt.Errorf("init-metadata requires TENANT_DB_ADMIN_URL or TENANT_DB_SECRET_ARN")
	}
	prov, err := newProvisioner(cfg)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := dbprov.EnsureMetadata(ctx, prov.Admin, cfg.DatabaseURL, 0); err != nil {
		return err
	}
	st, err := store.Open(ctx, cfg.StoreDriver, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("open store as metadata role: %w", err)
	}
	st.Close()
	return nil
}

// newProvisioner builds the tenant database provisioner from configuration:
// a fixed admin URL in development, or the Aurora master secret in
// production.
func newProvisioner(cfg *config.Config) (*dbprov.Provisioner, error) {
	prov := &dbprov.Provisioner{
		Host:            cfg.TenantDBHost,
		Port:            cfg.TenantDBPort,
		SSLMode:         cfg.TenantSSLMode(),
		ConnectionLimit: cfg.TenantDBConnectionLimit,
		Prefix:          cfg.DatabasePrefix,
	}
	if cfg.TenantDBAdminURL != "" {
		u, err := url.Parse(cfg.TenantDBAdminURL)
		if err != nil {
			return nil, fmt.Errorf("parse TENANT_DB_ADMIN_URL: %w", err)
		}
		if prov.Host == "" {
			prov.Host = u.Hostname()
			if p, err := strconv.Atoi(u.Port()); err == nil {
				prov.Port = p
			}
		}
		prov.Admin = dbprov.StaticAdmin(cfg.TenantDBAdminURL)
		return prov, nil
	}
	admin, err := dbprov.NewSecretsManagerAdmin(context.Background(), cfg.AWSRegion, cfg.AWSEndpointURL, dbprov.SecretsManagerAdmin{
		SecretID: cfg.TenantDBSecretARN, Host: cfg.TenantDBHost, Port: cfg.TenantDBPort, SSLMode: cfg.TenantSSLMode(),
	})
	if err != nil {
		return nil, err
	}
	prov.Admin = admin
	return prov, nil
}

// newVulnerabilityDatabase is the local copy of the vulnerability data, or nil
// without a scanner to read it, as on most development computers.
func newVulnerabilityDatabase(cfg *config.Config) *checks.VulnerabilityDatabase {
	if _, err := exec.LookPath(scannerPath(cfg.OSVScannerPath, "osv-scanner")); err != nil {
		log.Printf("[app2it-control-plane] WARNING: no osv-scanner, so dependencies can't be checked")
		return nil
	}
	dir := cfg.VulnerabilityDir
	if dir == "" {
		cache, err := os.UserCacheDir()
		if err != nil {
			log.Fatalf("[app2it-control-plane] Set APP2IT_VULNERABILITY_DIR, the directory for vulnerability data: %v", err)
		}
		dir = filepath.Join(cache, "app2it", "vulnerabilities")
	}
	return &checks.VulnerabilityDatabase{Dir: dir}
}

// scannerPath picks a scanner: the configured path, the one shipped beside
// this binary in a release, or name from PATH.
func scannerPath(configured, name string) string {
	if configured != "" {
		return configured
	}
	if self, err := os.Executable(); err == nil {
		beside := filepath.Join(filepath.Dir(self), name)
		if _, err := os.Stat(beside); err == nil {
			return beside
		}
	}
	return name
}
