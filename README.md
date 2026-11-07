# app2it

> A high-performance, lightweight Platform-as-a-Service (PaaS) written in **Go**, powered by **AWS Lambda Web Functions**.

`app2it` brings the simplicity and ergonomics of platforms like Vercel, Render, or Heroku to serverless AWS infrastructure without the operational burden of managing Kubernetes or container clusters.

## Deploying an app

Guides for shipping an application are in [docs/users](docs/users/README.md): the first deploy, the Node server the platform runs, databases, and environment variables. This README and [docs/DEVELOPMENT.md](docs/DEVELOPMENT.md) are for working on app2it itself.

---

## Key Features

- **Built with Go**: Single static binaries, zero runtime dependencies, low memory footprint, and high-concurrency network streaming.
- **Powered by Lambda Web Functions**: Native HTTP request handling on a port (`process.env.PORT || 3000`), multi-request concurrency per container, active-CPU billing, and native response streaming.
- **Git-driven Deployments**: Push code directly via `git push app2it main` or deploy locally using the `app2it` CLI.
- **Automated Tenant Databases**: Instant provisioning of isolated logical PostgreSQL databases and credentials on Aurora Serverless v2 per project.
- **Every app on its own subdomain**: each project is served at `https://<slug>.appit.dev` through one wildcard CloudFront distribution (no custom domains).
- **Real-Time Telemetry**: Live build logs and runtime application logs streamed via Server-Sent Events (SSE).

---

## Architecture & Binaries

`app2it` compiles into three primary binaries:

1. **`cmd/app2it`**: The builder CLI tool (`app2it init`, `app2it deploy`, `app2it logs -f`, `app2it env`).
2. **`cmd/control-plane`**: Central API orchestrator managing projects, deployments, AWS SDK invocations, and database provisioning.
3. **`cmd/git-server`**: Git Smart HTTP server handling pushes and dispatching build events (HTTPS only; D23).

```
app2it/
├── cmd/
│   ├── app2it/                 # Builder CLI binary (Cobra + Bubbletea)
│   ├── control-plane/         # Central orchestration API daemon
│   └── git-server/            # Git Smart HTTP daemon
├── pkg/
│   ├── models/                # Core domain entities & validation
│   ├── store/                 # State persistence (in-memory / PostgreSQL)
│   ├── gitengine/             # Bare repository management & go-git integration
│   ├── builder/               # Build sandbox, stack detection, zip packaging, S3 upload
│   ├── deployer/              # AWS Lambda Web Functions lifecycle client (AWS SDK Go v2)
│   ├── dbprov/                # Dynamic PostgreSQL database & user provisioning (pgx/v5)
│   ├── router/                # CloudFront, Route 53, and ACM management
│   ├── logger/                # CloudWatch subscription ingestion & SSE log broker
│   └── api/                   # HTTP REST handlers & middleware (chi router)
├── internal/
│   └── config/                # Environment & configuration parser
├── IMPLEMENTATION_PLAN.md      # Comprehensive 8-phase implementation plan
└── README.md
```

---

## ⚠️ Build isolation

By default, builds run in a throwaway Linux arm64 container (`BUILD_EXECUTOR=container`, the Lambda Node 24 image), using Apple `container` on macOS or Docker elsewhere. This keeps build scripts off the host and makes native modules match production. The containers still run on the control plane machine with network access, so hosting builds for untrusted users needs a separate, hardened build fleet or CodeBuild (`DECISIONS.md` D7, D10). `BUILD_EXECUTOR=local` runs builds directly on the host, unsandboxed; use it only for quick local experiments.

## Development

Setup, the container runtime (Apple `container` on macOS, Docker elsewhere), running the services locally, and configuration are covered in [**`docs/DEVELOPMENT.md`**](./docs/DEVELOPMENT.md).

## Research & Design

Background research (Lambda Web Functions, hosting alternatives and cold starts, Floci) is in [`docs/research/`](./docs/research/), and designs are in [`docs/design/`](./docs/design/). Decisions are recorded in [`DECISIONS.md`](./DECISIONS.md).

## Milestone status

M1–M11 are implemented and verified, including two real-AWS Web Function releases
and local Postgres/container integration. See the [completion audit](docs/design/milestone-completion.md).
Aurora/VPC infrastructure, wildcard routing, live log streaming and AWS hosting are
deployed and verified (see SESSION_HANDOFF.md). The Cobra/Bubbletea CLI work remains.
SSH Git transport is not part of V1 (DECISIONS.md D23).

## Implementation Plan

For the detailed architecture, data structures, Go libraries, and phased roadmap, refer to [**`IMPLEMENTATION_PLAN.md`**](./IMPLEMENTATION_PLAN.md).
