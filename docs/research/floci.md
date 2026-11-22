# Floci: Local AWS Emulation

> **As of October 13, 2026.** What app2it uses [Floci](https://floci.io/) for, what's verified, and what a fork would need to add Lambda Web Functions.

## Running it

| Way | Command | Notes |
|---|---|---|
| floci-service (recommended on macOS) | `floci-service start` (or `install-service` for a launchd daemon that starts at login) | Separate repo at `../floci-service`. Runs Floci 2.2.0 in an Apple container on `http://localhost:${FLOCI_PORT:-4566}`, stores data in `~/.floci/data`, and exports `AWS_ENDPOINT_URL`, which the control plane reads. Check with `floci-service status` or `curl localhost:4566/_floci/health`. |
| Tests | Automatic | `internal/testutil` starts a private Floci container on a random port when `APPIT_TEST_FLOCI_URL` is unset (about 15s to start), or reuses the given URL (about 2s). Tests skip without a container runtime. |
| Manual | `container run -d --rm --name floci -p 127.0.0.1:4566:4566 docker.io/floci/floci:latest` | Use `docker run …` off macOS. |

Use `AWS_ACCESS_KEY_ID=test` and `AWS_SECRET_ACCESS_KEY=test`, any launch region, and path-style S3 addressing (`builder.NewS3Client` enables it whenever an endpoint is set).

## Coverage relevant to app2it

| Service | Status | Used for |
|---|---|---|
| S3 (including multipart and versioning) | **Verified** under Apple `container`: streamed 20 MiB multipart upload, `PutBucketVersioning`, and `VersionId` returned and readable | Artifact bundles (Phase 3), versioned code for Web Functions (D9) |
| Lambda (Event Functions) | Listed as running in health; not exercised | The fallback deployer (see [`hosting-alternatives.md`](hosting-alternatives.md)) |
| Lambda Web Functions (`lambda-web`) | **Not supported**: no service in the health list; probe returned 404 | — |
| RDS / rds-data | Listed as running; not exercised. Floci's RDS emulation launches Postgres containers itself, so whether that works under Apple `container` is **unverified** | Phase 5 tenant databases |
| IAM, Secrets Manager, CloudFront, Route 53, ACM, CloudWatch Logs | Listed as running; not exercised | Phases 5–7 |

The full health service list (Floci 2.2.0 community edition) covers more than 100 services.

## Forking Floci to add Lambda Web Functions

Floci is open source (Java / Quarkus, GraalVM native image). A fork could make the whole push → deploy → request loop testable locally. app2it is ready for it: `LAMBDAWEB_ENDPOINT_URL` points the deployer at any endpoint (D9).

### Scope
1. **Control-plane API, about 20 operations**, modeled on the `lambdaweb` SDK (see [`lambda-web-functions.md`](lambda-web-functions.md#operations-sdk-v121-verified)):
   * functions, revisions, endpoints, resource policies, tags, and account settings
   * state machines: revisions go Pending → Active or Failed; endpoint updates go InProgress → Successful
   * mostly bookkeeping, of the kind Floci already does for other services
2. **Data plane:**
   * when a revision becomes active, fetch its S3 object version
   * start a Node 24 container with the bundle at `/var/task`, `AWS_LAMBDA_HTTP_ENDPOINT=0.0.0.0:3000`, and the revision's environment
   * import the entry file (`AWS_LAMBDA_NODEJS_ENTRYPOINT` or `index.js`)
   * expose the endpoint at a local hostname, for example `<fn>.lambda-web.localhost:4566`, by proxying HTTP to the container according to revision weights
3. **Nice to have:** idle shutdown after a timeout to imitate cold starts, `IamAuth` signature checks, and logs into the CloudWatch Logs emulation.

### First things to check
* **How Floci's existing Lambda (Event Functions) support starts containers.** It probably expects a Docker socket. Under floci-service, Floci itself runs inside an Apple container, so it may need a host-side launcher or a socket bridge. This decides how hard the data plane is.
* **How the request and response shapes are generated** (from the AWS service model, or by hand), to keep the fork in step with SDK updates.
* **Whether LocalStack's Web Functions support** (paid) is an acceptable alternative for CI.

### What app2it would gain
* An end-to-end test with no AWS account: `git push` → container build → S3 on Floci → Web Function on Floci → HTTP 200.
* Fast iteration on the deployer's real request and response handling (field names, error types), which the fake currently assumes.
