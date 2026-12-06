# Changelog

All notable changes to app2it. Versions follow [Semantic Versioning](https://semver.org/);
`scripts/release.sh vX.Y.Z` publishes the section with that heading as the
release notes. Add entries under **Unreleased** as changes merge, and rename it
to the version when releasing.

## Unreleased

The product is app2it: the CLI, Go module, console, guides, project manifest (`app2it.toml`), settings (`APP2IT_*`), tokens (`app2it_`), sign-in paths and headers, and the `@app2it/auth` package all use that name. New installs use `app2it` for AWS tags, resource names, function names and the IAM role path.

On the control-plane host, the users, folders and services are `app2it` too (`/opt/app2it`, `/etc/app2it`, `/var/lib/app2it`, `/var/lib/app2it-git`, `app2it-control-plane`, `app2it-git-server`, the first-boot log tag `app2it-bootstrap`), as are the build machine's user and files. Build bundles keep their platform files in `.app2it/`. Database and role names follow the new `database_name_prefix` Terraform variable (default `app2it`: `app2it_control_plane`, `app2it_<project id>`); keep the prefix an installation was created with, because changing it replaces the database cluster.

The project role `developer` is now `builder` (D96). Existing grants and scoped tokens migrate
automatically, and commands still accept `developer`. To roll back past this release, change `builder`
values back first.

Deploy checks (D95): a secrets scan, required sign-in and an active owner, run before any app code.
Each is off, report or block per installation; new installs block, and upgrades stay in report.
The release now includes gitleaks, so upgrade the host installer with it.

V2 track E1 (installable in any AWS account), and the first part of E2/E3
(user management and the audit log).

### Added
- Reviewed-input installer compute policies, pinned controller AMI support and
  explicit instance/root-volume ownership tags (D50). AWS acceptance pending.
- Future-version customer-app security-checks proposal linked from the roadmap;
  implementation remains deferred (D49).
- Installer network policies with separate creation/dependency ownership
  checks, stable installation tags and tag-adoption/removal restrictions
  (D48). Compute launch permissions and AWS acceptance remain outstanding.
- Scoped installer storage and upgrade components: bucket placement/ownership,
  release-only transfers, exact-controller SSM commands and named configuration
  secrets, with read-only policy simulation checks (D47).
- Customer-managed state bucket mode and exact-key backend policy generator
  (D44); bounded installer IAM policy components with read-only AWS policy
  simulation checks (D46). Full provisioning policy remains in progress.
- Per-project Lambda execution roles under mandatory permissions boundaries,
  ownership/trust checks and project-only log grants. Customers can supply
  platform/runtime boundaries; Web Functions management is scoped to app2it
  ARNs. Customer IAM/installation guidance added (D43; AWS acceptance pending).
- Separate build registry CONNECT proxy with exact-host policy, IPv4 address
  checks and pinned dialing, tunnel resource/time limits and graceful cleanup.
  Optional private Terraform host, AMI preparation and signed release binary
  included; existing external proxies remain supported (D42).
- Disposable EC2 build executor (`BUILD_EXECUTOR=ec2`): per-build SSH keys,
  metadata disabled before tenant inputs, unprivileged arm64 agent, bounded
  workspace transfer, cancellation cleanup and expired-instance reaping.
  Opt-in Terraform restricts builds to a filtering proxy. Signed releases
  include the agent; AMI preparation and operator instructions are provided.
  AWS acceptance remains outstanding (D41).
- `scripts/install.sh <env>`: one idempotent installer (state bucket, base
  stack, release upload, host, host configuration, first admin), with a
  read-only `--check` mode. Operator guide in `docs/operators/install.md`.
- `scripts/bootstrap-state.sh`: creates the Terraform state bucket for any
  account and writes the environment's backend file.
- `scripts/tf.sh <env>`: runs Terraform for one environment (dev, stage,
  prod) with its own state and variables.
- `host-config --retire-bootstrap-admin`: gives the first admin a token of
  their own and retires the bootstrap token for good.
- Versioned, checksummed and signed releases (`scripts/release.sh`,
  `scripts/verify-release.sh`). Binaries report their version
  (`app2it version`, daemon startup logs).
- `app2it admin users | user | disable | enable | delete --reason |
  reset-tokens | projects --needs-owner | transfer --to | audit`, with the
  matching `/api/admin/` endpoints. Users are disabled or soft-deleted, never
  removed; a disabled or deleted user loses API and Git access at once.
- An append-only, hash-chained audit log: admin user changes (written in the
  same transaction as the change), plus project, deploy, push, env (key names
  only), database and token actions. `app2it admin audit --verify` checks it.
  Guide: `docs/operators/users.md`.

- Single sign-on through OIDC (Okta first; tested with Keycloak):
  `app2it login --sso` signs the CLI in through the browser with a 12-hour
  token, and `/auth/login` signs in browsers. Configure with
  `host-config --oidc-issuer --oidc-client-id --oidc-client-secret-file`.
  Guide: `docs/operators/sso.md`.
- Tokens can expire; `app2it tokens list` shows when.
- SCIM 2.0 provisioning at `/scim/v2/` (Okta first): the identity provider
  creates, updates, deactivates (disables) and deletes (soft-deletes) users
  and pushes groups. `app2it admin scim-token` creates its token.

- Organizations, teams and project roles (viewer, developer, maintainer,
  owner): `app2it orgs`, `app2it org`, `app2it team`, `app2it access`,
  `app2it projects`, `app2it init --org`. Teams can follow SCIM groups.
  Guide: `docs/operators/access.md`.

- The audit log is exported to CloudWatch Logs (`/<name prefix>-<env>/audit`) with
  a retention setting (`audit_log_retention_days`, default 400).
- A CI workflow (vet, race tests, build, `govulncheck`) and a CycloneDX SBOM
  in every release.
- Customer-managed KMS keys for repository backups and the audit log
  (`data_kms_key_arn`), Aurora (`database_kms_key_arn`, new installations) and
  Terraform state (`bootstrap-state.sh --kms-key-arn`); a security guide with
  an ISO 27001 Annex A mapping (`docs/operators/security.md`).
- Scoped tokens (`app2it tokens create --project --role --expires`) and
  service accounts for CI (`app2it sa`).

### Changed
- `app2it` project lists and access checks follow roles: team members see and
  use projects they are granted, and Git pushes need the developer role.
- The Terraform S3 backend is a partial configuration; nothing
  account-specific remains in the code.
- `account_id` is a required Terraform variable, and Terraform refuses
  credentials for any other account.
- Per-environment `<env>.tfvars` replaces `terraform.tfvars`, which is now
  refused because Terraform would load it for every environment.
- Release and test scripts act on `APP2IT_ENV` (default `dev`).

## v0.1.0 — 2026-10-14

V1: the first complete platform, running live.

- `git push` deploys Node apps to AWS Lambda Web Functions, with builds in
  isolated containers, deployment history, redeploys, and rollback of releases
  that fail their first request.
- Opt-in persistent Aurora PostgreSQL database per project.
- Wildcard routing at `https://<slug>.<domain>` through CloudFront.
- Live and historical logs over Server-Sent Events.
- The `app2it` CLI (`init`, `deploy`, `logs -f`, `env`, `db`, `tokens`,
  `admin`), HTTPS-only Git with a credential helper.
- A hosted control plane behind an ALB with WAF, encrypted secrets, and
  repository backups to S3.
