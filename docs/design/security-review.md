# Security review — October 14, 2026

A later review covers what was added since: [December 28, 2026](security-review-2026-12.md).

Scope: the whole V1 system as deployed. That covers the public API and the
`/internal/*` endpoints, the Git server, the build pipeline (which runs
untrusted tenant code), log forwarding and ingestion, secrets, the hosted EC2
control plane, and AWS IAM and networking. Nearly all code is uncommitted on
`post-phase2`, so this was a full-system review by attack surface rather than a
diff review. The `/security-review` command needs an `origin/HEAD` this clone
lacks. Dependencies were scanned with `govulncheck`.

## Findings

| # | Severity | Finding | Status |
|---|---|---|---|
| S1 | **High** | **Build output could redirect host writes.** After a build, the control plane wrote `.app2it/build.json` and `.app2it/database-ca.pem` with `os.MkdirAll` and `os.WriteFile`, which follow symlinks. A tenant build could make either path (or `.app2it` itself) a symlink to a host path. The control plane then truncated and overwrote it as the `app2it` user, which owned every tenant's Git repository: cross-tenant integrity and denial of service. The entry check's `os.Stat` also followed symlinks out of the build (existence probe). | **Fixed.** `writeBuildFile` and `exists` use `os.Root`: they replace any non-directory or symlink the build left and never leave the build directory. Regression test `TestPoolDoesNotFollowBuildSymlinks` covers both a symlinked directory and symlinked files. It failed before the fix. |
| S2 | **Medium** | **The internet-facing Git server ran with root-equivalent rights.** It ran as the control plane's user, which is in the `docker` group (root on the host). A packfile-parsing bug could reach host root and the instance role: the Aurora master secret, KMS and Web Functions. | **Fixed and deployed.** Verified on the host: `git-server` runs as `app2it-git` (no other groups), repositories moved with refs intact, and a push, deploy, clone and backup all work. The Git server runs as `app2it-git` (not in `docker`, `PrivateTmp`). Repositories move to `/var/lib/app2it-git/repos`, and the installer migrates existing ones. Rendered units were checked. |
| S3 | **Medium** | **`/internal/*` could run unauthenticated in production.** With `APP2IT_INTERNAL_TOKEN` empty, both daemons only warned. The hosted config always sets it and the ALB blocks `/internal/*`, so this was defense in depth. | **Fixed.** `APP_ENV=production` requires a token of at least 32 characters in `config.Validate` and in the Git server. Config tests cover it. |
| S4 | **Medium** | **Shared build cache.** `BUILD_CACHE_DIR` mounts one npm/corepack cache into every tenant's builds, so a build could poison packages other projects install. It is not set on the hosted platform. | **Fixed.** It is rejected when `APP_ENV=production`. A per-project cache is a future option. |
| S5 | **Low–Medium** | **Cross-tenant log writes.** All Web Functions share one execution role with `AWSLambdaBasicExecutionRole`, which allows `logs:PutLogEvents` and `CreateLogGroup` on every log group. Tenant code can write into another tenant's log group. Ingestion accepts a line only when its stream's revision matches a recorded deployment, which an attacker can't list, so injection into another tenant's `app2it logs` needs a guessed revision ID. Non-matching writes still cause forwarder retries and CloudWatch cost, and tenants can create arbitrary log groups. | **Backlog (user decision, Oct 14).** Per-project execution roles limited to the project's own log groups, created by the deployer under a permissions boundary. This needs IAM role-creation rights for the control plane. |
| S6 | **Low–Medium** | **No CLI token revocation.** The API could list, issue and revoke tokens, but the CLI couldn't, so a leaked token couldn't be revoked without raw API calls. The bootstrap admin token in the host config also stays a valid admin token indefinitely. | **Fixed.** `app2it tokens list\|create\|revoke` has an end-to-end test proving a revoked token is rejected. On Oct 14 a personal token (`andrew-mac`) was created straight into the user's local login without being displayed, and the bootstrap token was revoked; the API now returns 401 for it. |
| S7 | Low | **Unreached dependency vulnerabilities.** `govulncheck` found no reachable vulnerabilities, but 5 advisories in `golang.org/x/net` v0.57.0 and 1 in `x/crypto`. | **Fixed.** Upgraded to `x/net` v0.60.0 and `x/crypto` v0.57.0. A rescan reports 0 affecting the code. |
| S8 | Low | **Tenant runtime secrets readable by account principals.** `DATABASE_URL` and secret env vars become Lambda environment variables, readable by anyone in the AWS account with `lambda:GetFunction*`. They are encrypted at rest in the metadata DB. | **Accepted for V1** (single-owner account). Revisit with per-project roles and Secrets Manager references if the account gains other users. |
| S9 | Low | **No edge rate limiting or resource caps.** The ALB has no WAF or rate limits. Builds have CPU, memory and PID limits but no disk quota. Each ingestion batch lists all projects (O(n)). Token brute force is infeasible (260-bit tokens), but floods could cost money or degrade the single host. | **Fixed.** AWS WAF on the ALB (2,000 requests per IP per 5 minutes, plus AWS's IP-reputation list; body-inspecting rule sets left out because they break Git pushes); API checked healthy afterwards. Build workspaces are capped by a watchdog (`BUILD_MAX_WORKSPACE`, default 10G). Ingestion resolves the project with one indexed lookup. All three are tested. |

## Verified controls

* **API:** bearer tokens on every `/api/` route (no cookies, so no CSRF). Owner or admin checks return 404 for other users' projects. Request bodies are size-capped. Tokens are 260-bit random values, stored as SHA-256 hashes.
* **Internal endpoints:** shared-token checks use `subtle.ConstantTimeCompare`. The ALB answers 404 for every `/internal/*` path except `POST /internal/logs`, which has its own token. Probed live: all denied paths returned 404.
* **Git:** every request authorizes before a repository can be auto-created. 512 MiB push cap. Stale-push compare-and-swap. Slug validation and reserved slugs (`api`, `git`, `internal` and others).
* **Builds:** run as the unprivileged host user with `--cap-drop ALL`, `no-new-privileges` and `--pids-limit 512`. The egress firewall blocks metadata, VPC and host ports while allowing DNS and HTTPS; probed live on the host. Archives are extracted through `os.Root`.
* **Host:** private subnet with no public IP, SSM-only access, IMDSv2 with hop limit 1, encrypted retained disk. Config files are root-only (0600). Releases are verified by SHA-256 and content-addressed.
* **Secrets:** the metadata DB uses a least-privilege role. Tenant DB passwords are sent only as SCRAM verifiers. Tenant TLS is verified with the RDS CA. Envelope encryption uses KMS. The forwarder token never passes through Terraform. Host credentials leaked to the journal on Oct 14 were rotated and purged.
* **Routing:** unsigned origin requests are refused (403) and unknown slugs return 404, both verified live.

## Deployment (done Oct 14)

Release `1b9ba85f…` and installer `ab62c81d…` were installed via SSM after
rerunning `host-config`. The WAF was applied as 2 Terraform resources, and
`terraform plan` shows no drift. The previous instructions are kept below.

### Deploying the fixes

S1, S3, S4 and S7 take effect on the host after the next release, and S2 after the installer runs. Installing them on the hosted control plane takes three steps:
1. Upload a release (`scripts/upload-control-plane-release.sh`).
2. Rerun `host-config` (without `--rotate`), which moves `GIT_REPOS_ROOT` to `/var/lib/app2it-git/repos`.
3. Run `scripts/upgrade-control-plane.sh` with the new digests.

Then verify the units' users, that repositories moved, a push and clone, and the backup.
