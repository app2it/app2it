# AGENTS.md — AI Agent Guidelines for `app2it`

This document outlines the architecture, toolchains, rules and conventions for AI agents working on the **`app2it`** codebase. Contributors should also read [CONTRIBUTING.md](CONTRIBUTING.md).

---

## 1. Project Overview

`app2it` is the production home for AI-built internal tools. Customers install it in their own AWS
account, and it runs their people's web apps on **AWS Lambda Web Functions**, with an optional
per-project Postgres database on **Amazon Aurora Serverless v2**, behind the customer's single
sign-on. It is written in **Go**, with a TypeScript web console and Node SDK.

* **Builders** deploy with `git push app2it main` or from GitHub, and use the CLI (`app2it init`,
  `deploy`, `logs -f`, `env`, `db`) or the web console.
* **Administrators** install it with Terraform, connect SSO (OpenID Connect) and SCIM, and manage
  organizations, teams, quotas, deploy checks and the audit log.
* Each app is served at `https://<slug>.<platform domain>` through one wildcard CloudFront
  distribution; apps can require app2it sign-in.
* User, administrator, security and evaluation guides are in `docs/` and published at
  https://app2it.com/docs/.

---

## 2. Environment & Toolchains

* **Language**: Go `v1.27.5+`
* **Version Manager**: [`mise`](https://mise.jdx.dev/). Go and Node are configured in `mise.toml`.
  * If running commands via shell, `go` is available directly. If invoking within restricted environments, prepend `mise exec --`.
* **Testing & Local Cloud Emulation**: **[Floci](https://floci.io/)** (emulates AWS on `http://localhost:4566`), plus Postgres and Keycloak containers started by the tests.
* **Research and design docs**: `docs/research/` (Lambda Web Functions, hosting alternatives and cold starts, Floci) and `docs/design/` (routing, SSO, organizations, builds, previews, rollback, security review). Read the relevant one before changing the deployer, builder or routing, and record new research there with sources and verification status.
* **Container runtime**: Apple `container` on macOS; Docker or another OCI runtime elsewhere. Never assume Docker on a Mac. Setup, the test helper, and env vars are in [`docs/DEVELOPMENT.md`](./docs/DEVELOPMENT.md).
* **Key Dependencies**:
  * Git: `github.com/go-git/go-git/v5` (Smart HTTP only; no SSH)
  * AWS: `github.com/aws/aws-sdk-go-v2`
  * PostgreSQL: `github.com/jackc/pgx/v5`
  * CLI: `github.com/spf13/cobra`

---

## 3. Repository Layout

```
app2it/
├── cmd/
│   ├── app2it/          # The CLI
│   ├── control-plane/   # API, web console and orchestration daemon
│   ├── git-server/      # Git Smart HTTP daemon
│   └── host-config/     # Writes a host's configuration secret
├── pkg/                 # The platform: api, store, builder, buildvm, deployer, router,
│                        # dbprov, logger, sso, appauth, checks, models and more
├── internal/            # config, container runtime detection, test helpers
├── web/                 # The web console (TypeScript)
├── sdk/                 # Node and Python SDKs for app2it sign-in in hosted apps
├── infra/               # Terraform: the installation (aws/) and the installer's grant (bootstrap/)
├── scripts/             # Install, upgrade, release, policy generation and test scripts
├── docs/                # Guides (users, operators, security, evaluate), design notes, research
├── Makefile             # make test, make build
└── AGENTS.md            # This file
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
   * Tenant apps connect directly to the shared Aurora cluster with a per-project role, database, and connection limit.
4. **Verification Requirement**:
   * **Never declare a task or phase complete without running the tests.**
   * Run `make test` and `make build` to verify clean compilation and zero test failures before responding to the user.

---

## 5. Git workflow (maintainers)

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
* **An agent merges its own PRs once every check passes.** Watch the checks in the
  session, then run `gh pr merge <n> --squash --match-head-commit <sha>` and
  sync `main`. Don't merge with a failed, missing or pending check, or with
  conflicts, and don't merge other people's PRs. In a stack, merge from the bottom.
* Put follow-up work in an open PR when you can, to keep the number of PRs low.
* Ordinary pushes and pull requests need no approval. Releases, Terraform applies and other AWS
  changes still do.

## 6. Maintainers

Maintainers keep private working notes (status, decisions, session handoffs) outside the published
tree. If `MAINTAINERS-NOTES.md` exists in your checkout, read it before starting work; it takes
precedence over older plan text.
