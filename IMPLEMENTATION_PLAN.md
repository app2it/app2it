# `appit` Implementation Plan
## A Serverless PaaS Built on AWS Lambda Web Functions

`appit` is a lightweight, developer-first Platform-as-a-Service (PaaS) built on top of **AWS Lambda Web Functions**. It provides a Heroku/Render/Vercel-style developer experience: developers push code to a Git remote (`git push appit main`), and the platform automatically handles source control, building, deploying to serverless HTTP endpoints, real-time logging, DNS routing, and per-tenant database provisioning.

---

## 1. System Architecture & Component Mapping

```
                                      +---------------------------------------------+
                                      |                 Developer                   |
                                      +---------------------------------------------+
                                             |                            ^
                                    git push |                            | appit logs / web UI
                                             v                            |
                                      +-----------------+                 |
                                      | @appit/git-serv |                 |
                                      +-----------------+                 |
                                             | post-receive hook          |
                                             v                            |
+-------------------------------------------------------------------------+--------------------+
|                                    @appit/control-plane                                      |
|                                                                                              |
|  - Manages Projects, Deployments, Domains, Environment Variables                             |
|  - Coordinates Build, Deploy, DNS, and Database Pipelines                                    |
|  - State Storage: SQLite / PostgreSQL (PaaS metadata)                                        |
+----------------------------------------------------------------------------------------------+
         |                          |                           |                      |
         v                          v                           v                      v
+-----------------+        +------------------+        +-----------------+    +----------------+
| @appit/builder  |        | @appit/deployer  |        | @appit/router   |    | @appit/db-prov |
+-----------------+        +------------------+        +-----------------+    +----------------+
| - Pulls commit  |        | - AWS Lambda     |        | - Route 53 DNS  |    | - Provisions   |
| - npm run build |        |   Web Functions  |        | - CloudFront    |    |   logical DB   |
| - Packages zip  |        | - Injects env    |        |   wildcards     |    |   per project  |
| - Uploads S3    |        | - Sets up role   |        | - Custom domain |    | - Injects      |
+-----------------+        +------------------+        +-----------------+    |   DATABASE_URL |
         |                          |                           |             +----------------+
         v                          v                           v                      |
  [S3 Artifacts]             [Lambda Web Func]            [CloudFront]                 v
                                    |                                           [Aurora / PG]
                                    v
                           [CloudWatch Logs]
                                    |
                                    v
                           +-----------------+
                           |  @appit/logger  | ---> Real-time log streaming via SSE / WS
                           +-----------------+
```

---

## 2. Core Entities & Data Model

Stored in the PaaS Control Plane metadata database:

### Projects
```typescript
interface Project {
  id: string;              // "proj_abc123"
  slug: string;            // "my-web-app"
  name: string;
  gitRepoPath: string;     // "/var/appit/repos/my-web-app.git"
  defaultBranch: string;   // "main"
  createdAt: Date;
  updatedAt: Date;
}
```

### Deployments
```typescript
interface Deployment {
  id: string;              // "dep_xyz789"
  projectId: string;
  commitSha: string;
  branch: string;
  status: "QUEUED" | "BUILDING" | "DEPLOYING" | "READY" | "FAILED";
  buildLogUrl?: string;
  s3ArtifactKey?: string;
  functionArn?: string;
  functionUrl?: string;
  deployedUrl: string;     // "https://my-web-app.appit.dev"
  errorMessage?: string;
  createdAt: Date;
  completedAt?: Date;
}
```

### Environment Variables
```typescript
interface EnvVar {
  id: string;
  projectId: string;
  key: string;             // e.g. "NODE_ENV", "DATABASE_URL"
  value: string;
  isSecret: boolean;
}
```

### Databases
```typescript
interface DatabaseResource {
  id: string;
  projectId: string;
  engine: "POSTGRESQL";
  host: string;
  port: number;
  dbName: string;
  dbUser: string;
  connectionUrl: string;   // "postgres://user:pass@host:5432/dbname"
  createdAt: Date;
}
```

### Domains
```typescript
interface DomainMapping {
  id: string;
  projectId: string;
  hostname: string;        // "app.mycustomdomain.com"
  status: "PENDING_VERIFICATION" | "ACTIVE" | "FAILED";
  acmCertificateArn?: string;
}
```

---

## 3. Milestones & Implementation Roadmap

### Milestone 1: Workspace Scaffolding & Core Shared Types
* **Goal**: Establish the monorepo structure, shared TypeScript interfaces, configuration management, and database schema for the control plane.
* **Deliverables**:
  - Root `package.json` with npm/pnpm workspaces.
  - Root `tsconfig.json` with strict type checking.
  - `@appit/shared`: Export interfaces (`Project`, `Deployment`, `EnvVar`, `DatabaseResource`, `DomainMapping`).
  - Metadata storage setup (SQLite for local development, PostgreSQL ready for production).

### Milestone 2: Git Server & Hook Engine (`@appit/git-server`)
* **Goal**: Enable Git operations over Smart HTTP/SSH, authenticate pushes, and trigger automated builds.
* **Deliverables**:
  - HTTP Git server endpoint (`http://git.appit.local/:projectSlug.git`) utilizing Node.js streams or `git-http-backend`.
  - Repository manager to initialize bare repositories (`git init --bare`).
  - Automated `hooks/post-receive` generation on repo creation.
  - Webhook delivery to the Control Plane API (`POST /api/deployments/webhook`).

### Milestone 3: Builder Engine (`@appit/builder`)
* **Goal**: Checkout code, detect dependencies, execute builds, validate the Lambda Web Function contract, and upload zip artifacts to S3.
* **Deliverables**:
  - Isolated build workspace creation per commit.
  - Framework auto-detection (Express, Hono, Next.js, Fastify, static Node.js).
  - Validation check: ensure code listens on `process.env.PORT || 3000`.
  - Automated packaging into a zip bundle (excluding devDependencies).
  - S3 artifact upload service (`s3://appit-artifacts/<projectId>/<commitSha>.zip`).

### Milestone 4: Lambda Web Function Deployer (`@appit/deployer`)
* **Goal**: Provision and configure AWS Lambda Web Functions using the AWS SDK v3.
* **Deliverables**:
  - IAM Execution Role generator with CloudWatch & VPC execution policies.
  - Function creator/updater:
    - Create function with runtime `nodejs20.x` or container image.
    - Set execution mode to **Web Function** (listening directly on port).
    - Configure concurrency and warm instance parameters.
  - Environment variable sync (`PORT=3000`, user env vars, and provisioned `DATABASE_URL`).
  - Health check polling: verify that the deployed endpoint responds with HTTP 200 before cutting over.

### Milestone 5: Database Provisioning Engine (`@appit/db-provisioner`)
* **Goal**: Automatically provision isolated databases for deployed applications.
* **Deliverables**:
  - Master connection pool to a PostgreSQL / Aurora Serverless v2 cluster.
  - Isolated tenant database generation:
    - Secure username & random password generation.
    - `CREATE USER`, `CREATE DATABASE`, and privilege grant queries.
  - Connection string assembly and automated injection into the project's environment variables.
  - Teardown & cleanup routine on project deletion.

### Milestone 6: Edge Routing & Domain Management (`@appit/router`)
* **Goal**: Route traffic dynamically to the correct Lambda Web Function using CloudFront and Route 53.
* **Deliverables**:
  - Wildcard CloudFront distribution with `*.appit.dev` wildcard certificate.
  - CloudFront Function (Edge URL rewrite) inspecting the `Host` header to route requests to the matching Lambda Web Function origin.
  - Custom domain registration API:
    - Route 53 record validation.
    - AWS Certificate Manager (ACM) SSL certificate request & validation loop.

### Milestone 7: Telemetry & Real-Time Logging (`@appit/logger`)
* **Goal**: Stream build logs and runtime application logs to the developer in real-time.
* **Deliverables**:
  - Build log capture: streaming stdout/stderr during the build phase to Redis/memory.
  - Runtime log ingestion: CloudWatch Logs Subscription Filter attached to `/aws/lambda/paas-app-<projectId>`.
  - Server-Sent Events (SSE) / WebSocket endpoint (`GET /api/projects/:id/logs`) for streaming logs live to the CLI and Web Dashboard.

### Milestone 8: Developer CLI (`@appit/cli`)
* **Goal**: Provide an intuitive CLI tool for developers to interact with the platform.
* **Commands**:
  - `appit init`: Detects current directory, creates project on control plane, adds Git remote `appit`.
  - `appit deploy`: Triggers manual deployment or pushes to Git remote.
  - `appit logs [-f]`: Streams real-time runtime or build logs.
  - `appit env set KEY=VAL` / `appit env list`: Manages project environment variables.
  - `appit db info`: Retrieves database connection details and status.
  - `appit domains add <domain>`: Configures a custom domain.

---

## 4. Verification & Testing Strategy

1. **Unit & Integration Tests**:
   - Test Git Smart HTTP protocol handling with standard `git clone` / `git push`.
   - Test build runner with sample Express and Hono starter apps.
   - Test database provisioning against local PostgreSQL instance (Docker) and AWS Aurora.
2. **End-to-End Test Workflow**:
   ```bash
   # 1. Initialize starter app
   mkdir test-app && cd test-app && npm init -y && npm install hono
   
   # 2. Add sample Web Function server
   cat << 'EOF' > index.js
   import { Hono } from 'hono';
   import { serve } from '@hono/node-server';
   const app = new Hono();
   app.get('/', (c) => c.text('Hello from appit on Lambda Web Functions!'));
   serve({ fetch: app.fetch, port: process.env.PORT || 3000 });
   EOF

   # 3. Deploy via appit
   git init && git add . && git commit -m "initial commit"
   appit init
   git push appit main

   # 4. Verification
   # - Check build logs via `appit logs -f`
   # - Query live URL: curl https://test-app.appit.dev
   # - Verify HTTP streaming and response time
   ```

---

## 5. Security & Isolation Considerations

1. **Network Security**:
   - Lambda Web Functions run within dedicated VPC subnets with Security Groups allowing only inbound traffic from CloudFront.
   - Aurora Serverless v2 PostgreSQL is private within the VPC; functions access it via VPC endpoints or internal subnets.
2. **Tenant Isolation**:
   - Each project has its own dedicated AWS IAM role with least-privilege permissions.
   - Database users are strictly restricted to their own database (`db_<projectId>`) with no cross-database read permissions.
3. **Secret Storage**:
   - All environment variables are encrypted at rest (AES-256-GCM or AWS KMS) before storage in the control plane database.
