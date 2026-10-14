# Developing appit

## Toolchain

* **Go** — the version is pinned in `mise.toml`. Run `mise install`, then use `go` directly (or prefix commands with `mise exec --`).
* **git** — integration tests drive the real `git` CLI.
* **A container runtime** — for Postgres-backed tests and running local services. See below.

```bash
make test    # go test -race ./...
make build   # bin/appit, bin/control-plane, bin/git-server
```

`make test` always passes without a container runtime: tests that need one skip themselves.

## Container runtime

Tests and local services run OCI images (Postgres today; Floci later) through a container CLI. The test helper (`internal/testutil`) picks one automatically:

| Platform | Runtime used | Notes |
|---|---|---|
| **macOS** | Apple [`container`](https://github.com/apple/container) | Preferred on Mac. Each container is a lightweight VM; no Docker Desktop needed. |
| **Linux / other** | `docker`, then `podman`, then `nerdctl` | The first one on `PATH` whose daemon is reachable. |

Override detection with `APPIT_CONTAINER_RUNTIME=<cli>` (e.g. `docker` on a Mac that has both). All supported CLIs accept the same `run -d --rm --name -e -p` flags, so anything Docker-compatible works.

### macOS: Apple `container`

```bash
brew install container          # or the installer from github.com/apple/container/releases
container system start          # once per boot; starts the container services
container system status         # should report "running"
```

Commands mirror Docker:

```bash
container run -d --rm --name pg -e POSTGRES_PASSWORD=appit -p 127.0.0.1:5432:5432 docker.io/library/postgres:17-alpine
container ls
container logs pg
container kill pg               # --rm removes it
```

Use fully qualified image names (`docker.io/library/postgres:17-alpine`).

### Linux and other platforms: Docker or another OCI runtime

Install Docker Engine (or Podman / nerdctl) and make sure the daemon is running (`docker info`). The same commands work with `docker` in place of `container`.

### Skipping or reusing a server

Set `APPIT_TEST_DATABASE_URL` to a URL for a role that can create databases (for a Homebrew `postgresql@18` started with `brew services start postgresql@18`, that's `postgres://$USER@localhost:5432/postgres?sslmode=disable`) to run Postgres tests against an existing server instead of starting a container. Each test creates and drops its own database, so the server must allow `CREATE DATABASE`.

## Running the services locally

The control plane uses the in-memory store by default. To run it on Postgres:

```bash
# macOS (use `docker` instead of `container` elsewhere)
container run -d --rm --name appit-pg \
  -e POSTGRES_PASSWORD=appit -e POSTGRES_DB=appit_control_plane \
  -p 127.0.0.1:5432:5432 docker.io/library/postgres:17-alpine

STORE_DRIVER=postgres \
DATABASE_URL='postgres://postgres:appit@127.0.0.1:5432/appit_control_plane?sslmode=disable' \
make run-control-plane
```

Migrations in `pkg/store/migrations/` apply automatically on startup.

### Users and login

Every `/api/` call needs a token. To create the first admin, set a token of your own when starting the control plane. It is used only when the store has no users yet:

```bash
export APPIT_BOOTSTRAP_ADMIN_EMAIL=you@example.com
export APPIT_BOOTSTRAP_ADMIN_TOKEN="appit_$(openssl rand -hex 32)"   # keep this; it's the admin's token
make run-control-plane

appit login --token "$APPIT_BOOTSTRAP_ADMIN_TOKEN"     # saves to <config dir>/appit/credentials.json (0600)
appit admin create-user --email dev@example.com        # prints the new user's token once
```

Bootstrap tokens must start with `appit_` and be at least 38 characters long. On macOS the credentials file is `~/Library/Application Support/appit/credentials.json`; on Linux it's `~/.config/appit/credentials.json`.

### Git server and your first project

In another terminal:

```bash
make run-git-server
```

Then, inside any git repository:

```bash
appit init                # creates the project (slug from the directory name; --name/--slug to override)
git push appit main       # authenticated by the appit credential helper; queues a deployment
appit deploy [ref]        # deploy or roll back explicitly
```

`appit init` adds the `appit` remote and points git's credential helper for the git server at `appit git-credential`, which answers with your saved token. It also clears inherited helpers such as osxkeychain for that host, so your token isn't copied into another store. Without it, git prompts: use any username and your API token as the password.

### Configuration

| Variable | Default | Used by |
|---|---|---|
| `STORE_DRIVER` | `memory` | control plane — `memory` or `postgres`; `memory` is refused when `APP_ENV=production` |
| `DATABASE_URL` | `postgres://postgres:postgres@localhost:5432/appit_control_plane?sslmode=disable` | control plane (postgres store) |
| `APP_ENV` | `development` | both |
| `HTTP_PORT` | `4000` | control plane |
| `GIT_HTTP_PORT` | `8080` | git server |
| `GIT_REPOS_ROOT` | `./data/repos` | git server |
| `CONTROL_PLANE_URL` | `http://localhost:4000` | git server → control plane |
| `GIT_SERVER_URL` | `http://localhost:8080` | control plane → git server |
| `GIT_PUBLIC_URL` | `http://localhost:8080` | control plane — git server origin used in remote URLs shown to developers |
| `APPIT_INTERNAL_TOKEN` | *(empty: unauthenticated)* | both — shared secret for internal calls |
| `APPIT_BOOTSTRAP_ADMIN_EMAIL`, `APPIT_BOOTSTRAP_ADMIN_TOKEN` | *(unset)* | control plane — first admin, only when no users exist; set both or neither |
| `APPIT_API_URL`, `APPIT_TOKEN` | saved by `appit login`, else `http://localhost:4000` | CLI — override the credentials file |
| `APPIT_PROJECT` | from the `appit` git remote | CLI |
| `BUILD_CONCURRENCY` | `2` | control plane — builds run at once |
| `BUILD_TIMEOUT` | `15m` | control plane — per build, including packaging and upload |
| `BUILD_EXECUTOR` | `container` | control plane — `container` (Linux arm64, isolated) or `local` (host, unsandboxed; refused in production) |
| `BUILD_IMAGE` | `public.ecr.aws/lambda/nodejs:24` | control plane — container build image |
| `BUILD_CPUS`, `BUILD_MEMORY` | `2`, `4G` | control plane — limits per build container |
| `BUILD_WORK_DIR` | OS temp dir | control plane — temporary build directories (must be mountable by the container runtime) |
| `BUILD_CACHE_DIR` | *(none)* | control plane — npm cache shared between builds |
| `ARTIFACT_STORE` | `local` | control plane — `local` or `s3`; `local` is refused when `APP_ENV=production` |
| `ARTIFACT_DIR` | `./data/artifacts` | control plane — local artifact store |
| `AWS_REGION`, `AWS_ENDPOINT_URL`, `AWS_ARTIFACT_BUCKET` | `us-east-1`, *(AWS)*, `appit-bundles` | control plane — S3 artifacts; set the endpoint to Floci locally |
| `APPIT_CONTAINER_RUNTIME` | auto-detect | tests |
| `APPIT_TEST_DATABASE_URL` | *(unset: start a container)* | tests |
| `APPIT_TEST_FLOCI_URL` | *(unset: start a container)* | tests — use a running Floci, e.g. `http://localhost:4566` |

## Builds

Pushes to a project's default branch queue a deployment. Build workers inside the control plane claim it, fetch the commit as a tarball from the git server, and build it:

* **Node.js with npm only, for now:** `npm ci` (or `npm install` without a lockfile), `npm run build` if defined, then `npm prune --omit=dev`. Projects with a yarn, pnpm, or bun lockfile fail with a clear message.
* **Packaging:** the result is zipped, including `node_modules` and `.appit/build.json`, which records the start command. It's stored as `<project_id>/<deployment_id>.zip`, and the deployment moves to `DEPLOYING` for Phase 4.
* **Where builds run:** each step runs in a fresh `public.ecr.aws/lambda/nodejs:24` container (`linux/arm64`, Amazon Linux 2023, the same OS as Lambda Web Functions), with the source mounted at `/workspace`. The first build pulls the image (about 10s); later steps start in about 1.5s. The image has no compiler, so native modules need linux-arm64 prebuilds. `BUILD_EXECUTOR=local` runs on the host instead (see the README warning).

With `ARTIFACT_STORE=local`, bundles land in `ARTIFACT_DIR`. To use S3 against Floci, set `ARTIFACT_STORE=s3 AWS_ENDPOINT_URL=http://localhost:4566 AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test`, and create the bucket once (`aws --endpoint-url http://localhost:4566 s3 mb s3://appit-bundles`).

## Floci (AWS emulation)

S3 (and, in later phases, Lambda and RDS) is tested against [Floci](https://floci.io/).

* **Tests** start their own Floci container on a random port with the detected runtime. It takes about 15s to start, and is skipped when no runtime is available. Set `APPIT_TEST_FLOCI_URL` to reuse a running instance instead.
* **floci-service** (`../floci-service`, in progress) runs Floci in an Apple container as a launchd service on `http://localhost:${FLOCI_PORT:-4566}`, and exports `AWS_ENDPOINT_URL`, which the control plane reads. With it running, use `APPIT_TEST_FLOCI_URL=http://localhost:4566`.
* **Manually:** `container run -d --rm --name floci -p 127.0.0.1:4566:4566 docker.io/floci/floci:latest` (or `docker run …` elsewhere).

S3 on Floci 2.2.0 under Apple `container` is verified, including multipart uploads. Floci's RDS emulation launches Postgres containers of its own; whether that works under Apple `container` is still unverified (Phase 5).
