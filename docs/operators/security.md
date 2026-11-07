# Security and ISO 27001

For security teams reviewing an app2it installation. ISO 27001 certifies an
organization's management system, not software: app2it supplies controls and
evidence that support **your** certification. The mapping below says which
Annex A controls app2it provides, which it supports, and which stay yours.
Decisions are in `DECISIONS.md`; the last full review is
[security-review.md](../design/security-review.md).

## Architecture and data flows

```
builder ── HTTPS ──▶ WAF + ALB ──▶ control plane (EC2, private subnet, SSM only)
   │  git push (HTTPS)                 ├─ git server (separate unprivileged user)
   │  app2it CLI (bearer token)         ├─ builds: containers, no capabilities,
   │  SSO in a browser (OIDC)          │    egress firewall (no metadata, VPC or host)
   │                                   ├─▶ Aurora PostgreSQL (metadata + tenant DBs)
identity provider ── SCIM ──▶ /scim    ├─▶ S3: bundles, repository backups
                                       ├─▶ Lambda Web Functions (tenant apps)
end users ── HTTPS ──▶ CloudFront ─────┘      └─▶ CloudWatch Logs ─▶ forwarder ─▶ control plane
                                       └─▶ CloudWatch Logs: audit export
```

| Data | Where | Who can read it |
|---|---|---|
| Source code | Git repositories on the host's encrypted disk; versioned backups in S3 | The project's roles (D36); the host |
| Build bundles | S3 (versioned) | Lambda, the control plane |
| Environment variables, database URLs | Metadata database, envelope-encrypted (D18) | Project builders and up (values of secrets are write-only); the running app |
| Tenant databases | Aurora, one database and role per project (D17) | The app; maintainers via `app2it db info --url` (audited) |
| Users, tokens, sessions | Metadata database; tokens and session secrets only as SHA-256 hashes | Platform admins (no secrets) |
| Audit log | Metadata database (append-only, hash-chained) and CloudWatch Logs | Platform admins; your SIEM |
| App and build logs | CloudWatch Logs, forwarded to the control plane | The project's roles |

## Encryption

| At rest | Key |
|---|---|
| Control-plane secrets (env values, database URLs) | Customer-managed KMS key `alias/appit-<env>-secrets`, envelope encryption, rotation on |
| Repository backups, exported audit log | Customer-managed KMS key: yours (`data_kms_key_arn`) or `alias/appit-<env>-data`, rotation on (D40) |
| Aurora | Encrypted; `database_kms_key_arn` sets a customer key for new installations |
| Terraform state | SSE-S3, or your KMS key with `bootstrap-state.sh --kms-key-arn` |
| Build bundles | SSE-S3 (Lambda reads them directly) |
| Host disk | Encrypted EBS |

In transit: TLS 1.2+ at the ALB and CloudFront, TLS to Aurora with RDS CA
verification (D22), HTTPS for every AWS API. A key you bring for
`data_kms_key_arn` must let CloudWatch Logs use it for the audit group; copy
the `AuditLogGroup` statement from `infra/aws/kms.tf` into its key policy.

## Private previews

Branch previews and releases awaiting `app2it promote` are served at
`<project>--<branch>` and `<project>--next` hosts that the CloudFront edge
function protects (D59). A visitor needs a signed token for that exact host:
`<expiry>.<HMAC-SHA256>`, created by `app2it preview url` (24 hours by default,
at most 7 days) and recorded as a `preview.link` audit event. The signing key
is 32 random bytes the control plane stores under `_key` in the routes
CloudFront KeyValueStore, where the edge function reads it. Anyone who can read
that store can mint links, so keep `cloudfront-keyvaluestore:*` read access as
narrow as write access. To revoke every outstanding link, delete `_key`; the
control plane creates a new one when it next signs (restart it so it drops
its cached key). Previews share the production database and environment
variables, so a preview link grants the same data access as the live app.

## Shared responsibility

| AWS | app2it (the software) | You (the operator) |
|---|---|---|
| Physical security, hypervisor, managed services (Lambda, Aurora, KMS) | Access control, audit, encryption choices, secure defaults, signed releases, vulnerability scanning of its code | Your AWS account and its root/admin access, your identity provider, who is admin, reviewing the audit log, applying releases, backups beyond the defaults, your ISMS |

## ISO/IEC 27001:2022 Annex A mapping

**Provided:** app2it implements the control. **Supports:** app2it gives you the
mechanism or evidence, and you operate it. **Yours:** outside app2it.

| Control | Status | How, and the evidence |
|---|---|---|
| A.5.15 Access control | Provided | Organizations, teams and project roles (D36); scoped tokens (D37); 404 for projects without a role. Evidence: `app2it org show`, `app2it access`, role-matrix tests. |
| A.5.16 Identity management | Provided | One account per person; service accounts for automation (D37); SCIM provisioning (D35). Evidence: `app2it admin users`. |
| A.5.17 Authentication information | Provided | SSO via your IdP (D34); 260-bit tokens stored as hashes; SSO CLI tokens expire after 12 hours; tokens can be scoped and expire. |
| A.5.18 Access rights | Supports | Provisioning and deprovisioning follow your IdP (SCIM, D35); disable and soft delete take effect at once (D31). You review access periodically: `app2it admin users --all`, `app2it org show`. |
| A.5.23 Cloud services | Supports | Runs in your AWS account only; no appit-operated service, no telemetry (D26). |
| A.5.28 Collection of evidence | Provided | Hash-chained audit log with `--verify` and JSON export (D31, D38). |
| A.5.33 Protection of records | Provided | Audit log is append-only in the database (triggers) and exported to CloudWatch Logs with retention you set (D38). |
| A.8.2 Privileged access rights | Provided | Platform admin is a separate flag; admins cannot disable or delete themselves; every admin action is audited (D31). |
| A.8.3 Information access restriction | Provided | Secret env values are write-only; database URLs need maintainer and are audited (D32, D36). |
| A.8.5 Secure authentication | Provided | OIDC with PKCE and nonce; device flow with explicit approval and CSRF protection (D34). MFA is enforced by your IdP. |
| A.8.8 Technical vulnerabilities | Supports | `govulncheck` in CI and an SBOM per release (D39); you apply releases. |
| A.8.9 Configuration management | Provided | Terraform per environment with account guard (D27, D28); idempotent installer (D29). |
| A.8.10 Information deletion | Supports | Projects' databases are deleted on request with confirmation; users are soft-deleted. A logged hard-delete path for data-protection requests is still to come. |
| A.8.12 Data leakage prevention | Supports | Build egress firewall; no secret values, tokens or URLs in audit events or logs. |
| A.8.13 Information backup | Supports | Aurora PITR (7 days); versioned, KMS-encrypted repository backups (D21, D40). Restore drills are yours (E4 adds tooling). |
| A.8.15 Logging | Provided | Audit log of admin and builder actions, sign-ins and provisioning (D31–D35, D38). |
| A.8.16 Monitoring activities | Supports | Export to CloudWatch Logs for your SIEM and alarms (D38). Platform metrics and alerts come with E4. |
| A.8.20–8.22 Network security and segregation | Provided | WAF and rate limits; private subnet; ALB allow-list of paths; builds isolated from metadata, VPC and host. Per-project execution roles are planned (E5, security review S5). |
| A.8.24 Use of cryptography | Provided | Customer-managed KMS keys (D18, D40); TLS everywhere. |
| A.8.25–8.29 Secure development and testing | Supports | Every change through review and CI with the race detector; security reviews; mutation-checked tests for access control. Your change approval applies to app2it upgrades. |
| A.8.32 Change management | Supports | Signed, versioned releases with a changelog and checksum verification (D30); content-addressed upgrades and rollback. |

## Known gaps (tracked in the roadmap)

- Per-project execution roles are implemented opt-in (D43), pending AWS
  acceptance and rollout; quotas remain E5 work. Builds share the control-plane
  host by default. The opt-in disposable EC2 executor is implemented (D41),
  pending AWS acceptance. A separate filtering CONNECT proxy and optional
  private host are implemented (D42); see [builds.md](builds.md).
- A single control-plane instance (E4).
- No logged hard-delete path or project export yet (E3).
- Single sign-on has been verified against Keycloak, not yet against a real
  Okta organization.

## Customer AWS authorization

Customers retain ownership of installer/controller policies and can supply
permissions boundaries. See [AWS permissions](aws-permissions.md) for scoped
CLI credentials, the runtime-role delegation example and remaining acceptance
gates. Per-project roles do not change existing revisions: redeploy projects
before claiming the shared-runtime-role finding resolved.
