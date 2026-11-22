# AGENTS.md — AI Agent Guidelines for `app2it`

Welcome, AI Agent! This document outlines the architecture, toolchains, operational guidelines, and conventions for working on the **`app2it`** codebase.

---

## 1. Project Overview & Core Mission

`app2it` is a developer-first Platform-as-a-Service (PaaS) written in **Go**, designed to run full-stack web applications on top of **AWS Lambda Web Functions** and **Amazon Aurora Serverless v2 PostgreSQL** (direct tenant connections with per-project limits; D17).

* **Core MVP (V1 Scope)**:
  * Single/main branch deployments (`git push app2it main` or `app2it deploy`).
  * Persistent per-project database lifecycle (databases are **opt-in** and provisioned **once per project**, never recreated per deployment).
  * Direct port-listening serverless compute on AWS Lambda Web Functions.
  * Wildcard subdomain routing (`*.apps.example.com`) via CloudFront and Route 53.
  * Real-time build and application log streaming over Server-Sent Events (SSE).
  * Developer CLI (`app2it init`, `app2it deploy`, `app2it logs -f`, `app2it env`, `app2it db`).
* **Direction (D26):** open source, single-tenant installs in the customer's own AWS account. Roadmap: [`docs/design/roadmap.md`](./docs/design/roadmap.md).
* **V2 (next): Enterprise foundations.** Installable in any account, SSO (Okta; Keycloak for tests), organizations and roles, audit (ISO 27001 controls), HA, tenant isolation (short-lived build VMs), admin and user UIs.
* **V3: Developer experience.** PR previews, branch databases, canaries, Git provider integration.

---

## 2. Environment & Toolchains

* **Language**: Go `v1.27.3+`
* **Version Manager**: [`mise`](https://mise.jdx.dev/). Go is configured in `.mise.toml`.
  * If running commands via shell, `go` is available directly. If invoking within restricted environments, prepend `mise exec --`.
* **Testing & Local Cloud Emulation**: **[Floci](https://floci.io/)** (emulates AWS on `http://localhost:4566` with real containerized PostgreSQL instances).
* **Research and design docs**: `docs/research/` (Lambda Web Functions, hosting alternatives and cold starts, Floci) and `docs/design/` (Phase 6 routing). Read the relevant one before changing the deployer, builder, or routing, and record new research there with sources and verification status.
* **Container runtime**: Apple `container` on macOS; Docker or another OCI runtime elsewhere. Never assume Docker on a Mac. Setup, the test helper, and env vars are in [`docs/DEVELOPMENT.md`](./docs/DEVELOPMENT.md).
* **Key Dependencies**:
  * Git: `github.com/go-git/go-git/v5` (Smart HTTP only; no SSH in V1, DECISIONS.md D23)
  * AWS: `github.com/aws/aws-sdk-go-v2`
  * PostgreSQL: `github.com/jackc/pgx/v5`
  * HTTP Routing: `github.com/go-chi/chi/v5`
  * CLI & TUI: `github.com/spf13/cobra` + `github.com/charmbracelet/bubbletea`

---

## 3. Repository Architecture & Layout

```
app2it/
├── cmd/
│   ├── app2it/                 # Developer CLI binary
│   ├── control-plane/         # Central orchestration API daemon
│   └── git-server/            # Git Smart HTTP daemon
├── pkg/
│   ├── models/                # Core domain entities (Project, Deployment, etc.)
│   ├── store/                 # State persistence (Store interface, MemStore, Postgres)
│   ├── gitengine/             # Bare repository management & go-git integration
│   ├── builder/               # Build sandbox, stack detection, zip packaging, S3 upload
│   ├── deployer/              # AWS Lambda Web Functions lifecycle client
│   ├── dbprov/                # Aurora Serverless v2 & RDS Proxy tenant provisioner
│   ├── router/                # CloudFront, Route 53, and ACM management
│   ├── logger/                # CloudWatch subscription ingestion & SSE log broker
│   └── api/                   # HTTP REST handlers & middleware
├── internal/
│   ├── config/                # Environment variables & configuration parsing
│   └── testutil/              # Test helpers, mocks, and fixture loaders
├── infra/aws/                 # Terraform: artifact bucket, execution role, control-plane policy
├── scripts/                   # Helper scripts (e.g. aws-real-test.sh)
├── Makefile                   # Automation for build and test workflows
├── IMPLEMENTATION_PLAN.md      # Detailed multi-phase blueprint
├── SESSION_HANDOFF.md         # Current status & handoff instructions
└── AGENTS.md                  # This file
```

---

## 4. Engineering Standards & Rules for AI Agents

1. **Idiomatic Go Conventions**:
   * Keep package names short, concise, and focused.
   * `cmd/` entrypoints should remain thin: parse config, wire dependencies, handle OS signals, and start servers.
   * Business logic belongs in `pkg/`.
   * Wrap errors with context using `fmt.Errorf("...: %w", err)`.
2. **Concurrency & Thread Safety**:
   * Always guard shared state with `sync.RWMutex` or use channels.
   * Test all concurrent code with Go's race detector: `go test -race ./...`.
   * Daemons must implement graceful shutdown using `context.WithTimeout` and `os/signal`.
3. **Database Rules**:
   * **Never** write logic that recreates databases per deployment. Databases belong to the **Project**, not the commit.
   * Tenant apps connect directly to the shared Aurora cluster with a per-project role, database, and connection limit (DECISIONS.md D17; this replaces the earlier RDS Proxy rule).
4. **Verification Requirement**:
   * **Never declare a task or phase complete without running the tests.**
   * Run `make test` and `make build` to verify clean compilation and zero test failures before responding to the user.

---

## 5. Git workflow preference (D83)

* **Keep squash history.** The user prefers squash-merging PRs into `main`.
* **Use explicit stacked PRs for dependent changes.** Manage them with GitHub's
  official `gh stack` extension (`gh extension install github/gh-stack`).
  Use `gh stack init --base main <bottom-branch> ... <top-branch>` to register
  a stack, `gh stack add <branch>` for a dependent layer, and `gh stack submit`
  when publication is authorized. Do not create worktrees.
* After a lower PR is squash-merged, use `gh stack sync` to fetch, restack and
  update the remaining PRs. GitHub can automatically rebase the next PR when
  merging a registered stack through its stack UI; sync updates the local clone.
  Ordinary PRs merely targeting one another do not establish that stack.
* Preserve local edits before restacking, review the resulting diff, and run the
  required verification before publishing rewritten code. When verification
  must precede a push, use `gh stack rebase`, verify, then `gh stack push`.
  Stack pushes use leases; never use an unguarded force push.
* Resolve genuine conflicts explicitly. Do not replace this workflow with merge
  commits or GitHub's Rebase and merge strategy to avoid restacking.
* A stack operation does not authorize merging PRs. The user reviews and merges;
  existing push, PR, deployment and AWS approval requirements still apply.

## 6. Roadmap Status & Where to Resume

* **Phase 1 (Scaffolding & Store)**: **DONE** (Models, Config, Store interface, MemStore, CLI/Daemon mains).
* **Phase 2 (Git Server & Hook Engine)**: **Smart HTTP DONE**. SSH dropped for V1 (DECISIONS.md D23).
* **Milestones M1–M4** in [`DECISIONS.md`](./DECISIONS.md): **DONE** (Postgres store, users/tokens/auth, git auth + `app2it init`, Phase 3 builder). Read `DECISIONS.md` before starting new work; its decisions and unattended run rules take precedence over older plan text.
* **Milestones M5–M8**: **DONE**: container builds, appit.toml/pnpm/yarn, deployment visibility, and the Phase 4 Lambda Web Functions deployer (fake-tested and verified against real AWS).
* **Milestones M9–M11**: **DONE**: secret encryption, tenant database provisioner, and database API/CLI/deployment integration, including a binary end-to-end test against real Postgres.
* **M1–M11 audit**: [`docs/design/milestone-completion.md`](./docs/design/milestone-completion.md) maps requirements to verified tests; first and subsequent real-AWS releases passed.
* **Phases 5–8 and hosting**: **DONE and live** (V1 complete, merged Oct 14 as PR #1). The platform runs at `https://api.apps.example.com` with apps at `https://<slug>.apps.example.com`. The V1 audit is in `milestone-completion.md`; the security review is in `docs/design/security-review.md`.
* **V2 (D45 scope) and V3**: **DONE and merged** (PR #9, Oct 19); project deletion (D62) is in PR #10. V3 is verified on `example-dev` (D61).
* **V4 (web console)**: **DONE** (D85, Oct 22). Release `989153bd…` is on `example-dev`
  after a rollout and rollback drill. The screen-reader pass is deferred to Future.
* **NEXT UP**: see `SESSION_HANDOFF.md` (start there) and the Future section of [`docs/design/roadmap.md`](./docs/design/roadmap.md). Read `DECISIONS.md` D58–D62 for V3.
* **Appit-managed authentication (D84, D86)**: MA1–MA3 live on dev; **MA4 controls live on dev (D88); MA5 acceptance passed on dev November 3 (D89)**; **live platform health (D90) released to example-dev November 3**; **usage analytics (D91) released to example-dev November 4**; **platform-wide usage overview (D92) released to example-dev November 5**; **customer bootstrap as Terraform (D93) live acceptance passed November 6**; **deploy checks (D95) and the builder role (D96) released to example-dev November 7; public launch spec approved (D94)** — see `SESSION_HANDOFF.md`. App2it owns
  hosted-app sessions, access and app-scoped tokens; Okta is upstream sign-in
  only. See [`appit-managed-authentication.md`](./docs/design/appit-managed-authentication.md).
  Roadmap/design approval does not authorize implementation or deployment.
