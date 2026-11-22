# `appit` Implementation Plan
## A Serverless PaaS Built on AWS Lambda Web Functions (Go Architecture)

`appit` is a high-performance, developer-first Platform-as-a-Service (PaaS) written in **Go**, designed to run and orchestrate full-stack web applications on top of **AWS Lambda Web Functions**. 

Developers push code via Git (`git push appit main`) or through the `appit` CLI. The platform automatically handles source control, dependency resolution, building, artifact packaging, serverless deployment, edge DNS routing, log streaming, and per-tenant PostgreSQL database provisioning.

---

> **Status (October 13, 2026):** Phases 1–4 are implemented. Where this plan and the code disagree, [`DECISIONS.md`](./DECISIONS.md) wins. Lambda Web Functions launched on October 12, 2026 with a different API from the one this plan originally assumed. Subsystems 2, 3, and 5 and Phases 3, 4, and 6 below have been updated. Background research is in [`docs/research/`](./docs/research/) and the Phase 6 routing design is in [`docs/design/phase6-routing.md`](./docs/design/phase6-routing.md).

## 1. Architectural Blueprint

```
                                    +-----------------------------------------------+
                                    |              Developer / Client               |
                                    +-----------------------------------------------+
                                            |                            ^
                                   git push |                            | appit logs -f (SSE)
                                            v                            |
                             +-----------------------------+             |
                             |       cmd/git-server        |             |
                             |  (Smart HTTP / SSH Daemon)  |             |
                             +-----------------------------+             |
                                            | post-receive event         |
                                            v                            |
+------------------------------------------------------------------------+-------------------+
|                                      cmd/control-plane                                     |
|                                                                                            |
|   Package: pkg/store                                                                       |
|   - State Storage: Amazon Aurora Serverless v2 (database: 'appit_control_plane')           |
|   - Models: Projects, Deployments, Databases, Domains, EnvVars                             |
|                                                                                            |
|   Package: pkg/pipeline (Orchestrator)                                                     |
|   - Coordinates Build -> S3 -> Lambda Web Functions -> Aurora DB -> DNS                   |
+--------------------------------------------------------------------------------------------+
       |                         |                           |                       |
       v                         v                           v                       v
+---------------+        +------------------+        +-----------------+     +---------------+
|  pkg/builder  |        |   pkg/deployer   |        |   pkg/router    |     |  pkg/dbprov   |
+---------------+        +------------------+        +-----------------+     +---------------+
| - Git checkout|        | - AWS SDK Go v2  |        | - Route 53 API  |     | - AWS Secrets |
| - Detect stack|        | - Lambda Web     |        | - CloudFront    |     |   Manager     |
| - Build bundle|        |   Function API   |        |   Wildcard CDN  |     | - pgxpool     |
| - archive/zip |        | - Attach VPC cfg |        | - ACM SSL certs |     | - CREATE USER |
| - Upload S3   |        | - Sync Env Vars  |        +-----------------+     | - CREATE DB   |
+---------------+        +------------------+                 |              | - Returns     |
       |                         |                            v              |   DATABASE_URL|
       v                         v                       [CloudFront]        +---------------+
[S3 Artifacts]       =============================            |                      |
                     =       AWS VPC BOUNDARY    =            v                      |
                     =                           =      [End User App]               |
                     =  [Lambda Web Function]    =                                   |
                     =          | (port 5432)    =                                   |
                     =          v                =                                   |
                     =  [Amazon RDS Proxy] <-----------------------------------------+
                     =          |                =   (Dynamic User / DB Provisioning)
                     =          v                =
                     = [Aurora Serverless v2 PG] =
                     =============================
                                 |
                                 v
                         [CloudWatch Logs]
                                 |
                                 v
                         +---------------+
                         |  pkg/logger   |  --> Long-lived HTTP SSE / WebSocket Stream
                         +---------------+
```

---

## 2. Go Project Structure

The project follows standard Go conventions for multi-binary systems:

```
appit/
├── cmd/
│   ├── appit/                 # Developer CLI binary (Cobra + Bubbletea)
│   ├── control-plane/         # Central orchestration API daemon
│   └── git-server/            # Git Smart HTTP & SSH daemon
├── pkg/
│   ├── models/                # Core domain entities & validation
│   ├── store/                 # State persistence (SQLite / PostgreSQL with sqlc or pgx)
│   ├── gitengine/             # Bare repository management & go-git integration
│   ├── builder/               # Build sandbox, stack detection, zip packaging, S3 upload
│   ├── deployer/              # AWS Lambda Web Functions lifecycle client (AWS SDK Go v2)
│   ├── dbprov/                # Dynamic PostgreSQL database & user provisioning (pgx/v5)
│   ├── router/                # CloudFront, Route 53, and ACM management
│   ├── logger/                # CloudWatch subscription ingestion & SSE log broker
│   └── api/                   # HTTP REST handlers & middleware (chi router)
├── internal/
│   ├── config/                # Environment variables & configuration parsing
│   └── testutil/              # Test helpers, mocks, and fixture loaders
├── go.mod
├── go.sum
├── Makefile
├── IMPLEMENTATION_PLAN.md
└── README.md
```

---

## 3. Core Domain Models (`pkg/models`)

```go
package models

import "time"

type DeploymentStatus string

const (
	StatusQueued    DeploymentStatus = "QUEUED"
	StatusBuilding  DeploymentStatus = "BUILDING"
	StatusDeploying DeploymentStatus = "DEPLOYING"
	StatusReady     DeploymentStatus = "READY"
	StatusFailed    DeploymentStatus = "FAILED"
)

// Project represents a user's registered application.
type Project struct {
	ID            string    `json:"id" db:"id"`
	Slug          string    `json:"slug" db:"slug"`
	Name          string    `json:"name" db:"name"`
	GitRepoPath   string    `json:"git_repo_path" db:"git_repo_path"`
	DefaultBranch string    `json:"default_branch" db:"default_branch"`
	CreatedAt     time.Time `json:"created_at" db:"created_at"`
	UpdatedAt     time.Time `json:"updated_at" db:"updated_at"`
}

// Deployment represents an immutable build & release record for a specific commit.
type Deployment struct {
	ID            string           `json:"id" db:"id"`
	ProjectID     string           `json:"project_id" db:"project_id"`
	CommitSHA     string           `json:"commit_sha" db:"commit_sha"`
	Branch        string           `json:"branch" db:"branch"`
	Status        DeploymentStatus `json:"status" db:"status"`
	BuildLog      string           `json:"build_log,omitempty" db:"build_log"`
	S3ArtifactKey string           `json:"s3_artifact_key,omitempty" db:"s3_artifact_key"`
	FunctionARN   string           `json:"function_arn,omitempty" db:"function_arn"`
	DeployedURL   string           `json:"deployed_url" db:"deployed_url"`
	ErrorMessage  string           `json:"error_message,omitempty" db:"error_message"`
	CreatedAt     time.Time        `json:"created_at" db:"created_at"`
	CompletedAt   *time.Time       `json:"completed_at,omitempty" db:"completed_at"`
}

// EnvVar holds encrypted or plaintext environment variables for a project.
type EnvVar struct {
	ID        string `json:"id" db:"id"`
	ProjectID string `json:"project_id" db:"project_id"`
	Key       string `json:"key" db:"key"`
	Value     string `json:"value" db:"value"`
	IsSecret  bool   `json:"is_secret" db:"is_secret"`
}

// DatabaseResource represents an isolated logical database allocated to a project.
type DatabaseResource struct {
	ID            string    `json:"id" db:"id"`
	ProjectID     string    `json:"project_id" db:"project_id"`
	Engine        string    `json:"engine" db:"engine"` // "POSTGRESQL"
	Host          string    `json:"host" db:"host"`
	Port          int       `json:"port" db:"port"`
	DBName        string    `json:"db_name" db:"db_name"`
	DBUser        string    `json:"db_user" db:"db_user"`
	ConnectionURL string    `json:"connection_url" db:"connection_url"`
	CreatedAt     time.Time `json:"created_at" db:"created_at"`
}
```

---

## 4. Subsystem Specifications & Go Library Stack

### Subsystem 1: Git Engine & Server (`pkg/gitengine` + `cmd/git-server`)
* **Core Responsibilities:**
  * Serve Git repositories via Smart HTTP (`/git/:slug.git`). (SSH dropped for V1, D23.)
  * Initialize bare repositories (`/var/appit/repos/:slug.git`).
  * Capture incoming packfiles, verify commits, and dispatch push events to the control plane.
* **Go Libraries:**
  * `github.com/go-git/go-git/v5`: Pure Go Git protocol handling and repository manipulation.
  * `golang.org/x/crypto/ssh`: Native Go SSH server for developer keys (`git push appit main`).
* **Mechanism:**
  * Standard Smart HTTP handler inspects `git-receive-pack` and executes an internal post-receive callback invoking the control plane deployment dispatcher:
    ```go
    type PushEvent struct {
        ProjectID string `json:"project_id"`
        CommitSHA string `json:"commit_sha"`
        Branch    string `json:"branch"`
        PushedBy  string `json:"pushed_by"`
    }
    ```

### Subsystem 2: Builder Engine (`pkg/builder`)
*Implemented in Phase 3, M5, and M6; see DECISIONS.md D4, D7, D8, D10, D11, D12.*
* **Core Responsibilities:**
  * Worker pool inside the control plane claims `QUEUED` deployments (one build per project; superseded pushes are skipped).
  * Fetch the commit as a tar from the git server's internal archive endpoint and extract it safely (`os.Root`) into an `os.MkdirTemp` directory.
  * Detect the build plan (`Detect`):
    * `package.json` plus the package manager (npm, or pnpm/yarn via corepack)
    * an optional `appit.toml` (`[build] command`, `[run] entry`)
    * the **entry file** the Web Functions runtime imports
    * a warning if `process.env.PORT` is never read
  * Run the steps through an `Executor`. The default `ContainerExecutor` uses `public.ecr.aws/lambda/nodejs:24` on **linux/arm64**, so native modules match production. `LocalExecutor` runs on the host for development only.
  * Check the entry file exists, write `.appit/build.json`, and stream a zip (modes and symlinks kept) to the artifact store: S3 multipart via `feature/s3/transfermanager`, recording the **object version**; or local disk in development.
  * Hand the artifact to the deployer, or finish as `BUILT` when none is configured.
* **Stream Packaging:** `io.Pipe` into `WriteZip` on one side and `ArtifactStore.Put` on the other, so bundles are never fully buffered (see `pkg/builder/pool.go`).

### Subsystem 3: Lambda Web Functions Deployer (`pkg/deployer`)
*Implemented in M8; see DECISIONS.md D9 and D14, and [`docs/research/lambda-web-functions.md`](./docs/research/lambda-web-functions.md).*
* **Core Responsibilities:**
  * Uses `aws-sdk-go-v2/service/lambdaweb`. Web Functions are a separate service, not `lambda:CreateFunction`.
  * One **Web Function per project** (`appit-<project id>`) with one `production` **endpoint**: `HomeRegion`, `AutoDeploymentMode: Disabled`, `ApplicationManaged` auth until Phase 6 switches it to `IamAuth` behind CloudFront.
  * Each deployment creates an immutable **revision**:
    * code from the versioned S3 object (`Bucket`, `Key`, `VersionId`)
    * runtime `nodejs24.x` (arm64)
    * the shared execution role
    * environment: project variables plus `NODE_ENV=production`, `PORT=3000`, and `AWS_LAMBDA_NODEJS_ENTRYPOINT=<entry>`
    * optional `EgressNetworkConnectorArn` for VPC access (Phase 5)
  * Wait for the revision to become `Active` (a `Failed` revision reports its errors and never receives traffic), set the endpoint weights to 100% for it, wait for the update, and record `READY` with `https://<endpoint domain>`.
  * Time the first request after the switch and log it as a cold-start baseline.
* **Go SDK Call Structure (simplified from `pkg/deployer/deployer.go`):**
  ```go
  _, err := api.GetWebFunction(ctx, &lambdaweb.GetWebFunctionInput{FunctionName: name})
  if isNotFound(err) {
      // The first deploy creates the function, its first revision, and the endpoint together.
      out, _ := api.CreateWebFunction(ctx, &lambdaweb.CreateWebFunctionInput{
          FunctionName:   name,
          RevisionConfig: revision, // BuildConfig{S3Object{Bucket, Key, VersionId}, Runtime: "nodejs24.x"}, ServiceConfig{...}
          EndpointConfig: &types.EndpointConfig{EndpointName: aws.String("production"),
              EndpointType: types.EndpointTypeHomeRegion, AuthType: types.AuthTypeApplicationManaged},
      })
      revisionID = out.Revision.RevisionId
  } else {
      out, _ := api.CreateWebFunctionRevision(ctx, revisionInput)
      revisionID = out.RevisionId
  }
  waitForRevisionActive(revisionID)
  api.UpdateWebFunctionEndpoint(ctx, &lambdaweb.UpdateWebFunctionEndpointInput{
      FunctionName: name, EndpointName: aws.String("production"),
      RevisionWeights: []types.RevisionWeight{{RevisionId: revisionID, Weight: aws.Int32(100)}},
  })
  ```

### Subsystem 4: AWS Aurora Serverless v2 & RDS Proxy Provisioner (`pkg/dbprov`)
* **AWS Aurora Topology:**
  * **Engine**: **Amazon Aurora PostgreSQL-Compatible (v16+) Serverless v2**.
  * **Scaling Configuration**: Configured with automatic scaling from **0.5 ACU** (baseline idle, 1 GB RAM) up to **16 ACUs** (32 GB RAM) based on instantaneous workload demand.
  * **Network Placement**: Aurora cluster resides across private database subnets in 3 Availability Zones.
  * **Connection Multiplexing with Amazon RDS Proxy**:
    * An Amazon RDS Proxy instance sits directly in front of the Aurora cluster in the VPC.
    * Serves as the connection pooling layer for all Lambda Web Functions, preventing connection exhaustion and reducing connection setup latency to under 3ms.
    * Master administrative credentials are securely managed and rotated in **AWS Secrets Manager**.
* **Dynamic Tenant Isolation Model:**
  * `appit` does not provision slow, expensive physical clusters per project. Instead, it utilizes **logical tenant isolation** within the managed Aurora Serverless v2 cluster.
  * When a new project is created, `pkg/dbprov` connects to Aurora using the master pool, creates a cryptographically secure role and database, and strictly restricts permissions:
    ```sql
    CREATE USER usr_<slug> WITH LOGIN PASSWORD '<random_secure_password>';
    CREATE DATABASE db_<slug> OWNER usr_<slug>;
    REVOKE ALL ON DATABASE db_<slug> FROM PUBLIC;
    GRANT ALL PRIVILEGES ON DATABASE db_<slug> TO usr_<slug>;
    ```
  * Constructs the application's `DATABASE_URL` targeting the **Amazon RDS Proxy** endpoint:
    `postgres://usr_<slug>:<password>@<rds-proxy-endpoint>.proxy-xxxx.<region>.rds.amazonaws.com:5432/db_<slug>?sslmode=require`
  * Automatically registers or updates the RDS Proxy target group user secrets in AWS Secrets Manager.
* **PaaS Control Plane State Storage:**
  * The `appit` control plane metadata itself resides in an isolated system database on the same Aurora cluster: `appit_control_plane`. This provides enterprise-grade durability, automated backups, and Point-In-Time Recovery (PITR) for all PaaS state.
* **Go Libraries:**
  * `github.com/jackc/pgx/v5`: Pure-Go PostgreSQL driver with connection pooling (`pgxpool`).
  * `github.com/aws/aws-sdk-go-v2/service/secretsmanager`: For retrieving cluster master credentials and managing RDS Proxy secrets.
  * `github.com/aws/aws-sdk-go-v2/service/rds`: For managing RDS Proxy target groups and cluster telemetry.
* **Implementation Logic:**
  ```go
  func (p *DBProvisioner) ProvisionProjectDB(ctx context.Context, projectID string) (*models.DatabaseResource, error) {
      cleanID := strings.ReplaceAll(projectID, "-", "_")
      dbName := fmt.Sprintf("db_%s", cleanID)
      dbUser := fmt.Sprintf("usr_%s", cleanID)
      password := generateSecureToken(32)

      conn, err := p.masterPool.Acquire(ctx)
      if err != nil {
          return nil, fmt.Errorf("failed acquiring master Aurora connection: %w", err)
      }
      defer conn.Release()

      // Create isolated role and database in Aurora
      queries := []string{
          fmt.Sprintf("CREATE USER %s WITH LOGIN PASSWORD '%s';", dbUser, password),
          fmt.Sprintf("CREATE DATABASE %s OWNER %s;", dbName, dbUser),
          fmt.Sprintf("REVOKE ALL ON DATABASE %s FROM PUBLIC;", dbName),
          fmt.Sprintf("GRANT ALL PRIVILEGES ON DATABASE %s TO %s;", dbName, dbUser),
      }
      for _, q := range queries {
          if _, err := conn.Exec(ctx, q); err != nil {
              return nil, fmt.Errorf("failed executing %q on Aurora: %w", q, err)
          }
      }

      // Point connection URL to the RDS Proxy endpoint for connection pooling
      connURL := fmt.Sprintf("postgres://%s:%s@%s:%d/%s?sslmode=require", 
          dbUser, password, p.rdsProxyEndpoint, p.port, dbName)

      return &models.DatabaseResource{
          ID:            uuid.NewString(),
          ProjectID:     projectID,
          Engine:        "AURORA_POSTGRESQL",
          Host:          p.rdsProxyEndpoint,
          Port:          p.port,
          DBName:        dbName,
          DBUser:        dbUser,
          ConnectionURL: connURL,
          CreatedAt:     time.Now().UTC(),
      }, nil
  }
  ```

### Subsystem 5: Edge Routing & DNS (`pkg/router`)
* **Core Responsibilities:**
  * Route requests to `https://<slug>.apps.example.com` to the corresponding Lambda Web Function. This is the only public address an app has: custom domains are out of scope (DECISIONS.md D15).
* **Go Libraries:**
  * `aws-sdk-go-v2/service/cloudfront`
  * `aws-sdk-go-v2/service/route53`
  * `aws-sdk-go-v2/service/acm`
* **Routing Strategy:** *superseded; see [`docs/design/phase6-routing.md`](./docs/design/phase6-routing.md).*
  * Each project's Web Function endpoint has its own `…lambda-web.<region>.on.aws` domain, so the wildcard distribution must pick a different OAC-signed origin per request.
  * Proposed: one `*.apps.example.com` distribution whose CloudFront Function looks up the slug in a KeyValueStore and switches the origin, with endpoints on `IamAuth`. Needs a prototype first.

### Subsystem 6: Real-Time Telemetry & Log Broker (`pkg/logger`)
* **Core Responsibilities:**
  * Ingest build logs during the compilation phase.
  * Ingest runtime logs from Amazon CloudWatch Logs via Subscription Filters.
  * Multiplex and stream logs in real-time to developers using Server-Sent Events (SSE) or WebSockets.
* **Go Concurrency Pattern:**
  * Central in-process pub/sub broker using Go channels (`chan []byte`).
  * When a client connects (`GET /api/projects/:id/logs?follow=true`), subscribe to the project channel and flush bytes down the HTTP connection using `http.Flusher`.

### Subsystem 7: Developer CLI (`cmd/appit`)
* **Core Responsibilities:**
  * Developer-facing static binary distributed via Homebrew, GitHub releases, or direct download.
* **Go Libraries:**
  * `github.com/spf13/cobra`: CLI argument parsing, subcommands, and flags.
  * `github.com/charmbracelet/bubbletea` + `lipgloss`: Terminal styling, status spinners, and clean log streaming.
* **CLI Commands:**
  * `appit init`: Registers project with control plane and configures Git remote `git remote add appit <url>`.
  * `appit deploy [ref]`: Deploys a pushed branch or commit (rollback = an older SHA). Push-to-deploy can be turned off per project (`manual_deploy`), in which case pushes only store code. Deploying unpushed local code is a later addition.
  * `appit logs [-f]`: Connects to SSE log endpoint and streams real-time logs.
  * `appit env set KEY=VAL` / `appit env list`: Manages environment variables.
  * `appit db info`: Outputs provisioned database connection string and stats.

---

## 5. Phased Implementation Roadmap

The named M1–M11 milestones are complete and mapped to evidence in
[`docs/design/milestone-completion.md`](./docs/design/milestone-completion.md).
Later phase work below remains outside those milestones.

### Phase 1: Project Scaffolding & State Store
* Initialize Go module: `go mod init github.com/appit-platform/appit`.
* Define core models in `pkg/models`.
* Implement persistence layer in `pkg/store` (Aurora Serverless v2 PostgreSQL database: `appit_control_plane`).
* Implement configuration management in `internal/config` using environment variables.

### Phase 2: Git Server Daemon (`cmd/git-server` & `pkg/gitengine`)
* Implement Smart HTTP Git service using `go-git`.
* ~~Add SSH Git server using `golang.org/x/crypto/ssh`.~~ *(Dropped for V1; Git is HTTPS-only. See DECISIONS.md D23.)*
* Implement post-receive hook handler to parse commits and dispatch webhook payloads to the control plane.
* Test with standard `git clone` and `git push` commands.

### Phase 3: Builder & Artifact Pipeline (`pkg/builder`): **DONE** (M4–M6)
* Worker pool with the build queue (one build per project, superseded pushes skipped) and stale-build recovery.
* Source tarball from the git server, extracted into an `os.MkdirTemp` directory.
* Detect a Node.js plan: npm, pnpm, or yarn; `appit.toml`; the entry file; a warning if `process.env.PORT` is never read.
* Build in a linux/arm64 container (Lambda Node 24 image).
* Streaming zip packager plus S3 multipart upload (versioned) or a local artifact store.

### Phase 4: Lambda Web Functions Deployer (`pkg/deployer`): **DONE** (M8; first and subsequent real-AWS releases verified)
* `service/lambdaweb` client, with an endpoint override for emulators.
* `CreateWebFunction` (function + first revision + `production` endpoint), then `CreateWebFunctionRevision` per deploy.
* Environment synchronization: project variables plus `PORT=3000`, `NODE_ENV`, and `AWS_LAMBDA_NODEJS_ENTRYPOINT` (`DATABASE_URL` arrives in Phase 5).
* Readiness: poll the revision until `Active`, switch the endpoint weights, poll the endpoint update, then probe the URL and log the cold start.
* Deferred to Phase 5: VPC access through a Lambda network connector (`EgressNetworkConnectorArn`) instead of `VpcConfig` and security groups; execution role automation. V1 uses one shared role.

### Phase 5: Aurora tenant databases (`pkg/dbprov`): **M9–M11 DONE; AWS infrastructure remains**
* Secret values and connection URLs are envelope-encrypted at rest (M9/D18).
* Opt-in persistent logical tenant databases, per-project roles with connection limits, SCRAM verifiers, and isolated access are tested against Postgres (M10/D17/D19).
* Admin credentials are supplied by a development URL or Secrets Manager; apps connect directly to Aurora (D17 supersedes the original RDS Proxy plan).
* API/CLI create/info/destroy and manifest provisioning are implemented and tested end to end. DATABASE_URL is injected into releases, never managed build environments (M11).
* **Remaining AWS infrastructure:** VPC/subnets/security groups, shared Aurora Serverless v2 cluster, and a version-qualified Lambda network connector; verify Aurora-specific privileges and VPC connectivity.
* Database destruction is explicit with slug confirmation. Project deletion is out of scope (D2).

### Phase 6: Edge Routing (`pkg/router`)
*Design: [`docs/design/phase6-routing.md`](./docs/design/phase6-routing.md). Start with its prototype plan.*
* Prototype: confirm OAC signing works for origins chosen per request by a CloudFront Function.
* Route 53 wildcard DNS, plus one CloudFront distribution with a wildcard ACM certificate.
* KeyValueStore of `slug → endpoint domain`, kept in sync on project creation, slug rename, and first deploy; a viewer-request function that sets the origin.
* Switch endpoints to `IamAuth`, with a resource policy per function allowing the distribution.

### Phase 7: Real-Time Logging Engine (`pkg/logger`)
* Implement in-memory / Redis channel pub/sub broker.
* Connect CloudWatch Logs subscription filter to a log ingestion HTTP endpoint.
* Implement Server-Sent Events (SSE) streaming handler in `pkg/api`.
* Add historical log buffer retrieval.

### Phase 8: Developer CLI (`cmd/appit`)
* Build Cobra CLI structure (`init`, `deploy`, `logs`, `env`, `db`).
* Add Bubbletea terminal UI for interactive progress and spinners during builds.
* Add SSE client in Go to consume real-time logs from the control plane and print to stdout.
* Create release build script producing cross-compiled static binaries (`darwin-arm64`, `darwin-amd64`, `linux-amd64`, `linux-arm64`).

---

## 6. Testing Strategy with Floci

To test the entire deployment lifecycle locally and in CI without incurring AWS costs or managing complex cloud infrastructure, `appit` uses **[Floci](https://floci.io/)** as a lightweight cloud emulator.

### Why Floci for `appit`
* **Real PostgreSQL**: When testing RDS/Aurora, Floci automatically spins up real Docker containers running genuine PostgreSQL, ensuring all `CREATE USER` and `CREATE DATABASE` queries execute against authentic PostgreSQL wire protocol.
* **Fast Startup & Low Footprint**: Built with GraalVM/Quarkus, Floci starts up in under a second and uses minimal RAM.
* **Go SDK Integration**: Pointing the Go AWS client to Floci requires only setting the base endpoint:
  ```go
  // In internal/testutil/aws.go
  func NewTestAWSConfig(ctx context.Context) (aws.Config, error) {
      return config.LoadDefaultConfig(ctx,
          config.WithBaseEndpoint("http://localhost:4566"), // Floci endpoint
          config.WithRegion("us-east-1"),
          config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")),
      )
  }
  ```

### Automated Integration Testing with Containers
Integration tests in `pkg/deployer` and `pkg/dbprov` spin up Floci through the container CLI helper in `internal/testutil` (Apple `container` on macOS, Docker or another OCI runtime elsewhere; see `docs/DEVELOPMENT.md`), execute a full build-and-deploy cycle, and verify:
1. S3 bundle upload and checksum.
2. Lambda function creation and active state.
3. Aurora/PostgreSQL logical database and user creation.
4. Correct generation and injection of `DATABASE_URL`.

---

## 7. Scope Delineation: V1 (MVP) vs. V2 (Preview Environments)

To ensure rapid delivery of a rock-solid, production-grade foundation, features are scoped into two distinct milestones:

### V1 (Core MVP) — Focused Scope
* **Single Environment Deployments**: Stable deployments triggered by `git push appit main` or `appit deploy`.
* **Persistent Project Database Lifecycle**:
  * One database per project (`db_<project_slug>`), provisioned once and persisted across all deployments.
  * **Opt-in database provisioning**: Projects only get a database if explicitly enabled via `appit db create` or `appit.toml`.
  * Automatic injection of `DATABASE_URL` routing through Amazon RDS Proxy.
* **Lambda Web Functions Engine**: Native HTTP server model on `process.env.PORT || 3000`, multi-request concurrency, and active-CPU billing.
* **Edge DNS**: Every app at `<project>.apps.example.com` through one wildcard CloudFront distribution with dynamic origin routing. No custom domains (D15).
* **Telemetry**: Real-time log streaming over Server-Sent Events (SSE) via `appit logs -f`.
* **Developer CLI**: Commands: `init`, `deploy`, `logs`, `env`, `db`.

> **Superseded (Oct 14, D26):** the versioned roadmap is in
> [`docs/design/roadmap.md`](docs/design/roadmap.md). V2 is now "Enterprise
> foundations"; the items below moved to V3 ("Developer experience") or, for
> teams and RBAC, into V2.

### V2 (Advanced Capabilities & Preview Environments) — historical
* **Ephemeral Branch / PR Preview Environments**:
  * Any push to a non-main branch (or GitHub Pull Request webhook) automatically provisions an isolated preview URL: `https://pr-123.<project>.apps.example.com`.
* **Ephemeral Preview Databases**:
  * Automatically spin up a dedicated preview database (`db_<project>_pr123`) for testing pull requests.
  * Automated cleanup routine that drops `db_<project>_pr123` when the pull request is merged or closed.
* **Database Branching & Seeding**:
  * Optional schema cloning or synthetic data seeding from the primary database into preview databases.
* **Traffic Splitting & Canaries**:
  * Weighted routing between Lambda function versions (e.g. 90% traffic to stable, 10% to canary) via CloudFront / Lambda alias weights.
* **Team & Role-Based Access Control (RBAC)**:
  * Multi-user organizations, collaborator invites, and audit logs.

---

## 8. Prerequisites & Getting Started

### Required Development Tools
* **Go**: `v1.27+` (Managed via `mise`: `mise use go@latest`)
* **AWS CLI**: Configured for deployment to AWS (or Floci for local development).
* **Container runtime / Floci**: Apple `container` on macOS, Docker or another OCI runtime elsewhere, for local containerized integration testing (`docs/DEVELOPMENT.md`).
* **Git**: System git client.

### Building the Binaries
```bash
# Build the developer CLI
go build -o bin/appit ./cmd/appit

# Build the control plane daemon
go build -o bin/control-plane ./cmd/control-plane

# Build the Git server daemon
go build -o bin/git-server ./cmd/git-server
```
