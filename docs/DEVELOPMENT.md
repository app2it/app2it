# Developing app2it

This file is for running and changing the app2it platform. To deploy an application, start at [users/README.md](users/README.md).

## Toolchain

* **Go** — the version is pinned in `mise.toml`. Run `mise install`, then use `go` directly (or prefix commands with `mise exec --`).
* **git** — integration tests drive the real `git` CLI.
* **A container runtime** — for Postgres-backed tests and running local services. See below.

```bash
make test    # go test -race ./...
make build   # bin/app2it, bin/control-plane, bin/git-server
make proof   # look for locks left held, files left open and similar mistakes
```

`make proof` runs [Proof](https://github.com/mirendev/proof), a set of `go vet` checks, at a fixed version. Pull
requests run it too, and it must find nothing. Fix what it finds. If the code is right but Proof can't
tell, write it in a simpler way, because marking an exception would need Proof's package in `go.mod`.

`make test` always passes without a container runtime: tests that need one skip themselves.

Notes from running the suite (October 2026):

- **Start the container services before testing** (`container system start`).
  Without them the Postgres, Floci and container-build tests are *skipped*,
  not failed, so a green run may have exercised only the in-memory store.
  Run `go test -v -run '/QueueRollback' ./pkg/store` to see `SKIP` vs `PASS`.
- With the container runtime up, `pkg/builder` takes about a minute (a real
  container build) and `TestS3StoreOnFloci` occasionally fails to start its
  container while the whole suite runs in parallel; rerun it alone before
  investigating.
- Some tests run `node` (the edge function and the static/binary runtimes)
  and skip without it. Tests that start a process which starts children must
  put it in its own process group and kill the group, or a leftover child keeps
  `go test`'s output open and the run hangs after the tests pass.

## Container runtime

Tests and local services run OCI images (Postgres today; Floci later) through a container CLI. The test helper (`internal/testutil`) picks one automatically:

| Platform | Runtime used | Notes |
|---|---|---|
| **macOS** | Apple [`container`](https://github.com/apple/container) | Preferred on Mac. Each container is a lightweight VM; no Docker Desktop needed. |
| **Linux / other** | `docker`, then `podman`, then `nerdctl` | The first one on `PATH` whose daemon is reachable. |

Override detection with `APP2IT_CONTAINER_RUNTIME=<cli>` (e.g. `docker` on a Mac that has both). All supported CLIs accept the same `run -d --rm --name -e -p` flags, so anything Docker-compatible works.

### macOS: Apple `container`

```bash
brew install container          # or the installer from github.com/apple/container/releases
container system start          # once per boot; starts the container services
container ls                     # answers once the API server is running (`container system status` can misreport in 1.7)
```

Commands mirror Docker:

```bash
container run -d --rm --name pg -e POSTGRES_PASSWORD=app2it -p 127.0.0.1:5432:5432 docker.io/library/postgres:18-alpine
container ls
container logs pg
container kill pg               # --rm removes it
```

Use fully qualified image names (`docker.io/library/postgres:18-alpine`).

### Linux and other platforms: Docker or another OCI runtime

Install Docker Engine (or Podman / nerdctl) and make sure the daemon is running (`docker info`). The same commands work with `docker` in place of `container`.

### Skipping or reusing a server

Set `APP2IT_TEST_DATABASE_URL` to a URL for a role that can create databases (for a Homebrew `postgresql@18` started with `brew services start postgresql@18`, that's `postgres://$USER@localhost:5432/postgres?sslmode=disable`) to run Postgres tests against an existing server instead of starting a container. Each test creates and drops its own database, so the server must allow `CREATE DATABASE`.

## Running the services locally

The control plane uses the in-memory store by default. To run it on Postgres:

```bash
# macOS (use `docker` instead of `container` elsewhere)
container run -d --rm --name app2it-pg \
  -e POSTGRES_PASSWORD=app2it -e POSTGRES_DB=app2it_control_plane \
  -p 127.0.0.1:5432:5432 docker.io/library/postgres:18-alpine

STORE_DRIVER=postgres \
DATABASE_URL='postgres://postgres:app2it@127.0.0.1:5432/app2it_control_plane?sslmode=disable' \
make run-control-plane
```

Migrations in `pkg/store/migrations/` apply automatically on startup.

### Users and login

Every `/api/` call needs a token. To create the first admin, set a token of your own when starting the control plane. It is used only when the store has no users yet:

```bash
export APP2IT_BOOTSTRAP_ADMIN_EMAIL=you@example.com
export APP2IT_BOOTSTRAP_ADMIN_TOKEN="app2it_$(openssl rand -hex 32)"   # keep this; it's the admin's token
make run-control-plane

app2it login --token "$APP2IT_BOOTSTRAP_ADMIN_TOKEN"     # saves to <config dir>/app2it/credentials.json (0600)
app2it admin create-user --email dev@example.com        # prints the new user's token once
```

Bootstrap tokens must start with `app2it_` and be at least 38 characters long. On macOS the credentials file is `~/Library/Application Support/app2it/credentials.json`; on Linux it's `~/.config/app2it/credentials.json`.

### Web console

The console is a TypeScript app served by the control plane at `/console/`
on the same origin as the API. Browser access requires SSO. With SSO off,
that page tells you to use the CLI. Build the assets before compiling a
daemon that embeds them (`make build` does this). For local UI work against
a control plane on port 4000:

```bash
npm --prefix web ci --ignore-scripts --no-audit --no-fund
npm --prefix web run dev
```

The dev server proxies `/api` and `/auth` to `http://127.0.0.1:4000`.
Production assets are what the acceptance server embeds. Browser journeys
run against that loopback server and a temporary Keycloak realm:

```bash
scripts/v4-test-browser.sh
```

The script installs locked dependencies, Chromium, builds the console and
runs Playwright, as CI does on every pull request. It fails if Keycloak cannot start. An exit code of 2 means
the harness is not ready. Traces and screenshots from failures go to
`output/playwright/`.

The suite signs in through SSO and drives the shipped console. It creates
a project, deploys a known commit, reads the build log and runtime history,
promotes a no-traffic release, rolls back, grants a team, shows a token
once, shows a SCIM membership that cannot be edited, and walks platform
administration plus a non-admin denial. Playwright also measures page-level
horizontal overflow (`documentElement.scrollWidth - clientWidth` at most 1)
at 320, 390, 768, and 1440 pixels on `/console/`, a project page, account,
and organizations. The mobile project includes a keyboard test of the
navigation drawer at 390×844. A screen reader was not used.

### Git server and your first project

In another terminal:

```bash
make run-git-server
```

Then, inside any git repository:

```bash
app2it init                # creates the project (slug from the directory name; --name/--slug to override)
git push app2it main       # authenticated by the app2it credential helper; queues a deployment
app2it deploy [ref]        # deploy or roll back explicitly
app2it deployments         # recent deployments and their status
app2it logs <id>           # a deployment's build log
app2it env set KEY=VALUE   # environment variables (applied on the next deploy)
app2it env set --secret STRIPE_KEY   # prompts; secrets are never shown again
app2it env list
app2it env unset KEY
```

`app2it init` adds the `app2it` remote and points git's credential helper for the git server at `app2it git-credential`, which answers with your saved token. It also clears inherited helpers such as osxkeychain for that host, so your token isn't copied into another store. Without it, git prompts: use any username and your API token as the password.

### Configuration

| Variable | Default | Used by |
|---|---|---|
| `STORE_DRIVER` | `memory` | control plane — `memory` or `postgres`; `memory` is refused when `APP_ENV=production` |
| `TENANT_DB_ADMIN_URL` | *(none)* | control plane — development Postgres admin URL; enables tenant provisioning; mutually exclusive with `TENANT_DB_SECRET_ARN` |
| `TENANT_DB_SECRET_ARN` | *(none)* | control plane — RDS-managed Secrets Manager admin credentials; requires `TENANT_DB_HOST`; use this in production |
| `TENANT_DB_HOST`, `TENANT_DB_PORT` | admin URL host, `5432` | control plane — database endpoint apps connect to; must be reachable from apps |
| `TENANT_DB_SSLMODE` | `disable` in development, `require` in production | control plane — TLS mode in tenant URLs; `disable` is refused in production |
| `TENANT_DB_CONNECTION_LIMIT` | `20` | control plane — maximum connections per tenant role; must be at least 1 |
| `DATABASE_URL` | `postgres://postgres:postgres@localhost:5432/app2it_control_plane?sslmode=disable` | control plane (postgres store) |
| `APP_ENV` | `development` | both |
| `HTTP_PORT` | `4000` | control plane |
| `GIT_HTTP_PORT` | `8080` | git server |
| `GIT_REPOS_ROOT` | `./data/repos` | git server |
| `GIT_BACKUP_BUCKET` / `GIT_BACKUP_DIR` | unset (backups off; bucket required in production) | git server: back up repositories after pushes, restore missing ones at startup |
| `CONTROL_PLANE_URL` | `http://localhost:4000` | git server → control plane |
| `GIT_SERVER_URL` | `http://localhost:8080` | control plane → git server |
| `GIT_PUBLIC_URL` | `http://localhost:8080` | control plane — git server origin used in remote URLs shown to developers |
| `APP2IT_INTERNAL_TOKEN` | *(empty: unauthenticated)* | both — shared secret for internal calls |
| `SECRETS_KMS_KEY_ID` | *(none)* | control plane — KMS key wrapping secret data keys; required in production |
| `AWS_APPS_KMS_KEY_ARN` | *(none: AWS's own key)* | control plane — KMS key that encrypts apps' settings in Lambda and in the build transfer bucket; required in production with `DEPLOYER=lambdaweb` |
| `SECRETS_KEY`, `SECRETS_KEY_FILE` | *(none)*, `./data/secrets.key` | control plane — development key (base64, 32 bytes); the file is created if neither is set. **Back it up**: losing it makes stored secrets unreadable |
| `APP2IT_CHECK_DEPENDENCIES`, `APP2IT_OSV_SCANNER_PATH`, `APP2IT_VULNERABILITY_DIR` | `report`, `osv-scanner` from `PATH`, the user's cache directory | control plane — the [packages check](operators/deploy-checks.md#packages). Without `osv-scanner` nothing is downloaded and the check reports "not run"; its tests need it on `PATH` |
| `APP2IT_BOOTSTRAP_ADMIN_EMAIL`, `APP2IT_BOOTSTRAP_ADMIN_TOKEN` | *(unset)* | control plane — first admin, only when no users exist; set both or neither |
| `OIDC_ISSUER_URL`, `OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET` | *(unset: SSO off)* | control plane — single sign-on ([operators/sso.md](operators/sso.md)) |
| `APP2IT_PUBLIC_URL` | `GIT_PUBLIC_URL` | control plane — public origin for sign-in callbacks and device links |
| `SSO_CLI_TOKEN_TTL` | `12h` | control plane — lifetime of `app2it login --sso` tokens (max `168h`) |
| `SSO_BROWSER_IDLE_TIMEOUT` | `1h` | control plane — browser inactivity timeout; reads and log streams do not renew it |
| `SSO_BROWSER_MAX_LIFETIME` | `24h` | control plane — absolute browser session lifetime, at most `168h` |
| `APP2IT_TEST_KEYCLOAK_URL` | *(unset: start a container)* | tests — use a running Keycloak (admin/admin) for SSO tests |
| `APP2IT_API_URL`, `APP2IT_TOKEN` | saved by `app2it login`, else `http://localhost:4000` | CLI — override the credentials file |
| `APP2IT_PROJECT` | from the `app2it` git remote | CLI |
| `BUILD_CONCURRENCY` | `2` | control plane — builds run at once |
| `BUILD_TIMEOUT` | `15m` | control plane — per build, including packaging and upload |
| `BUILD_EXECUTOR` | `container` | control plane — `container` (Linux arm64, isolated) or `local` (host, unsandboxed; refused in production) |
| `BUILD_IMAGE` | `public.ecr.aws/lambda/nodejs:24` | control plane — container build image for Node 24; Node 26 builds always use `public.ecr.aws/lambda/nodejs:26` |
| `BUILD_CPUS`, `BUILD_MEMORY` | `2`, `4G` | control plane — limits per build container |
| `BUILD_WORK_DIR` | OS temp dir | control plane — temporary build directories (must be mountable by the container runtime) |
| `BUILD_CACHE_DIR` | *(none)* | control plane — npm cache shared between builds |
| `ARTIFACT_STORE` | `local` | control plane — `local` or `s3`; `local` is refused when `APP_ENV=production` |
| `ARTIFACT_DIR` | `./data/artifacts` | control plane — local artifact store |
| `AWS_REGION`, `AWS_ENDPOINT_URL`, `AWS_ARTIFACT_BUCKET` | `us-east-1`, *(AWS)*, `app2it-bundles` | control plane — S3 artifacts; set the endpoint to Floci locally |
| `AWS_PAGES_BUCKET` | *(none)* | control plane — single pages; needs CloudFront routing. Without it, `app2it publish` is refused |
| `DEPLOYER` | `none` | control plane — `none` (builds end `BUILT`) or `lambdaweb`; production requires `lambdaweb` |
| `AWS_EXECUTION_ROLE_ARN` | *(none)* | control plane — one role that all apps share. `lambdaweb` needs this or the two settings below |
| `PROJECT_EXECUTION_ROLE_PREFIX`, `PROJECT_EXECUTION_BOUNDARY_ARN` | *(none)* | control plane — name prefix and permissions boundary of the role it creates for each app |
| `DEPLOY_TIMEOUT` | `10m` | control plane — per release (revision activation plus endpoint switch) |
| `LAMBDA_TIMEOUT_SECONDS`, `LAMBDA_MAX_CONCURRENCY` | `30`, `64` | control plane — per-request timeout (3–900; a longer job `timeout` raises it for that app) and requests per environment (1–128) |
| `LAMBDA_NETWORK_CONNECTOR_ARN` | *(none)* | control plane — VPC access for Web Functions (Phase 5) |
| `LAMBDAWEB_ENDPOINT_URL` | *(AWS)* | control plane — point the deployer at an emulator (e.g. a Floci fork) |
| `APP2IT_CONTAINER_RUNTIME` | auto-detect | tests |
| `APP2IT_TEST_DATABASE_URL` | *(unset: start a container)* | tests |
| `APP2IT_TEST_FLOCI_URL` | *(unset: start a container)* | tests — use a running Floci, e.g. `http://localhost:4566` |

## Builds

Pushes to a project's default branch queue a deployment. Build workers inside the control plane claim it, fetch the commit as a tarball from the git server, and build it:

* **Package managers:** npm, pnpm, or yarn, chosen by `packageManager` in package.json or by lockfile. pnpm and yarn run through corepack.

  | Manager | Install | Build | Prune |
  |---|---|---|---|
  | npm | `npm ci` (`npm install` without a lockfile) | `npm run build` | `npm prune --omit=dev` |
  | pnpm | `pnpm install --frozen-lockfile` | `pnpm run build` | `pnpm prune --prod` |
  | yarn 1 | `yarn install --frozen-lockfile` | `yarn run build` | none (dev dependencies stay in the bundle) |
  | yarn 2+ | `yarn install --immutable` | `yarn run build` | none |

  Yarn 2+ needs `nodeLinker: node-modules` (Plug'n'Play isn't supported). bun isn't supported.
* **Entry file:** Lambda Web Functions import a file rather than running a command. app2it resolves it in order:
  1. `[run] entry` in `app2it.toml`
  2. a `"start": "node <file>"` script
  3. `main` in package.json
  4. `server.js`, `index.js`, or `app.js`

  Other start commands (for example `next start`) need `[run] entry`. The entry is checked after the build, so it can be build output such as `dist/server.js`.
* **Packaging:** the result is zipped, including `node_modules` and `.app2it/build.json` (package manager, steps, entry). It's stored as `<project_id>/<deployment_id>.zip`; with a versioned S3 bucket, the object version is recorded too. Without a deployer, the deployment ends `BUILT`.
* **Where builds run:** each step runs in a fresh `public.ecr.aws/lambda/nodejs:24` container (`linux/arm64`, Amazon Linux 2023, the same OS as Lambda Web Functions), with the source mounted at `/workspace`. The first build pulls the image (about 10s); later steps start in about 1.5s. The image has no compiler, so native modules need linux-arm64 prebuilds. `BUILD_EXECUTOR=local` runs on the host instead (see the README warning).

With `ARTIFACT_STORE=local`, bundles land in `ARTIFACT_DIR`. To use S3 against Floci, set `ARTIFACT_STORE=s3 AWS_ENDPOINT_URL=http://localhost:4566 AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test`, and create the bucket once (`aws --endpoint-url http://localhost:4566 s3 mb s3://app2it-bundles`).

### Disposable EC2 builds (V2)

`BUILD_EXECUTOR=ec2` uses a private, disposable arm64 VM per build. The
controller needs no local container runtime in this mode. See
[operators/builds.md](operators/builds.md) for the AMI, proxy, configuration
and AWS acceptance gates. Local tests use a fake EC2 API and real SSH sockets;
`APP2IT_TEST_EC2=1 go test -race ./pkg/buildvm -run TestRealEC2Build -count=1 -v`
is a **billable AWS test**, requiring the documented `BUILD_EC2_*` settings
and explicit permission to launch instances. It is skipped by default.

### CodeBuild builds

`BUILD_EXECUTOR=codebuild` runs each build in a CodeBuild MicroVM. See
[operators/builds-codebuild.md](operators/builds-codebuild.md) for the setup and
[the design](design/codebuild-builds.md) for how it works. `scripts/build-control-plane.sh` puts the
agent that runs in the VM into the release as `build-agent`. Tests use fakes for CodeBuild, Floci for the
file transfer and a Linux container for the sandbox; none needs AWS.

## Deploying to Lambda Web Functions

With `DEPLOYER=lambdaweb`, each successful build is released:

1. **First deploy:** the project gets a Web Function named `app2it-<project id>`, with a `production` endpoint (`HomeRegion`, `ApplicationManaged` auth until Phase 6).
2. **Every deploy** creates a revision from the bundle's S3 object version (runtime `nodejs24.x`, or `nodejs26.x` when the project chooses it), with these environment variables:
   * the project's variables
   * `NODE_ENV=production`, unless the project overrides it
   * `PORT=3000`
   * `AWS_LAMBDA_NODEJS_ENTRYPOINT=<entry>`
3. **Release:** once the revision and endpoint are `Active` and the endpoint is idle, traffic is switched to the revision 100%. The deployment ends `READY` with its `https://…on.aws` URL, and the time to the first response (a cold start) is written to the deployment log.

Requirements:
* a **versioned** S3 bucket (`ARTIFACT_STORE=s3`) that `lambda.amazonaws.com` can read
* an execution role
* a launch region: us-east-1, us-east-2, us-west-2, ap-northeast-1, or eu-west-1

`infra/aws` (Terraform) creates all three, plus an IAM policy for the control plane's credentials. See [`infra/aws/README.md`](../infra/aws/README.md). `scripts/tf.sh dev output -raw control_plane_env` prints the settings, and `scripts/aws-real-test.sh` (for `APP2IT_ENV`, default `dev`) runs the real-AWS test against them.

Floci doesn't emulate Web Functions yet, so the deployer is tested against a fake. `pkg/deployer/aws_test.go` deploys to real AWS when `APP2IT_TEST_LAMBDAWEB=1`, `APP2IT_TEST_LAMBDAWEB_BUCKET`, `APP2IT_TEST_LAMBDAWEB_ROLE_ARN`, and `AWS_REGION` are set. It verifies a first and subsequent revision at the same endpoint, then deletes the function and its test bundle versions. This test passed in us-east-1; see the [research record](research/lambda-web-functions.md#real-aws-verification-october-13-2026).

### `app2it.toml`

Optional, at the repository root. Unknown keys are errors.

```toml
[build]
command = "npm run compile"   # replaces "<package manager> run build"

[run]
entry = "dist/server.js"      # file the runtime imports; must listen on process.env.PORT

[database]
enabled = true                # provision once on the first build
```

## Floci (AWS emulation)

S3 (and, in later phases, Lambda and RDS) is tested against [Floci](https://floci.io/).

* **Tests** start their own Floci container on a random port with the detected runtime. It takes about 15s to start, and is skipped when no runtime is available. Set `APP2IT_TEST_FLOCI_URL` to reuse a running instance instead.
* **floci-service** (`../floci-service`, in progress) runs Floci in an Apple container as a launchd service on `http://localhost:${FLOCI_PORT:-4566}`, and exports `AWS_ENDPOINT_URL`, which the control plane reads. With it running, use `APP2IT_TEST_FLOCI_URL=http://localhost:4566`.
* **Manually:** `container run -d --rm --name floci -p 127.0.0.1:4566:4566 docker.io/floci/floci:latest` (or `docker run …` elsewhere).

S3 on Floci 2.2.0 under Apple `container` is verified, including multipart uploads. Floci's RDS emulation launches Postgres containers of its own; whether that works under Apple `container` is still unverified (Phase 5).

## Tenant databases

Enable local provisioning by setting `TENANT_DB_ADMIN_URL` to a Postgres 16+
admin URL before starting the control plane. The admin needs `CREATEDB` and
`CREATEROLE`. This is separate from the control plane's own `DATABASE_URL`.
In production, use `TENANT_DB_SECRET_ARN` and `TENANT_DB_HOST` instead;
the control plane needs permission to read that secret. Apps connect directly
to Aurora using a per-project role and connection limit, with VPC access
through `LAMBDA_NETWORK_CONNECTOR_ARN`.

From an initialized project:

```bash
app2it db create
app2it db info
app2it db info --url              # prints the connection URL, including its password
app2it db destroy --confirm <slug>
```

All commands accept `--project <slug>`. Creation is opt-in, either through the
CLI or `[database] enabled = true` in `app2it.toml`. Repeated creation returns the
existing database and preserves its data. Each release receives `DATABASE_URL`;
builds do not receive the managed database URL. Run `app2it deploy` after creating
or removing a database to update the app's environment.

An existing environment variable named `DATABASE_URL` prevents provisioning.
While a managed database exists, `app2it env set DATABASE_URL=...` is rejected.
Destroy requires the exact project slug, terminates database connections, and
permanently deletes its data. Remove `[database] enabled = true` from the manifest
if the next build should not provision a new database.

`TestDatabaseBinariesEndToEnd` runs the CLI and control-plane binaries with
Postgres metadata and tenant databases, covering bootstrap/admin commands,
creation, persistent data, URL visibility, conflicts, confirmation, deletion,
and graceful shutdown. `TestDatabaseDeployEndToEnd` additionally drives real
Git pushes, npm builds, manifest opt-in, and persistent tenant connections at
the local release boundary across three deployments. Run it with:

```bash
go test -race ./cmd/app2it -run TestDatabase -v
```

It uses `APP2IT_TEST_DATABASE_URL` or starts a throwaway Postgres container, and
skips when neither is available.

## Squash merges and stacked pull requests

The user's preferred workflow is **squash history with automated restacking**
. Dependent work goes into explicit stacked PRs managed by GitHub's
official extension:

```sh
gh extension install github/gh-stack

# Register existing dependent branches, bottom to top.
gh stack init --base main feature-foundation feature-console

# Inspect the stack; add another dependent branch when needed.
gh stack view
gh stack add feature-followup

# Publish only when authorized. Creates or updates PRs and registers the stack.
gh stack submit
```

The user reviews and squash-merges the bottom PR first. When merged as a
registered GitHub stack, GitHub automatically rebases the next open PR onto
the stack base. Merely choosing another feature branch as a PR base is not
the same as registering a stack. After a merge, synchronize the local clone:

```sh
gh stack sync
```

Sync fetches, updates the trunk, restacks remaining branches and pushes with
`--force-with-lease`. It does not merge PRs. It may also update PR metadata.
Commit or otherwise preserve local edits before starting; the tool does not
automatically stash them. Keep build output out of commits. Do not create
worktrees or use `--prune` unless deleting the merged local branches is intended.

When rewritten code needs verification before publication, split the steps:

```sh
gh stack rebase
make test
make build
gh stack push
```

Review the resulting changes as well as the test results. On a genuine
conflict, resolve and stage the affected files, then use `gh stack rebase
--continue`; use `gh stack rebase --abort` to abandon the operation. Do not
use an unguarded force push or switch merge strategies to conceal a conflict.
Existing approval rules for pushes, PRs, merges and deployments still apply.

References: [GitHub stack management](https://docs.github.com/en/pull-requests/how-tos/create-pull-requests/managing-stacked-pull-requests)
and [merging stacks](https://docs.github.com/en/pull-requests/how-tos/merge-and-close-pull-requests/merging-stacked-pull-requests).
