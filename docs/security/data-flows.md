---
title: Data flows and storage
description: What app2it stores, where it's kept, how it's encrypted, and who can read it.
tableOfContents: false
sidebar:
  order: 1
---

All of it stays in your AWS account, under your keys and your logs. app2it has no vendor service and sends no telemetry. The CLI talks only to the API address you log in to.

The marketing site is separate. It counts visits with Cloudflare Web Analytics, and that has nothing to do with the product.

## How data moves

[![Data flow diagram. Builders send code, commands and tokens over HTTPS through the load balancer and WAF to the control plane. People send requests over HTTPS to CloudFront, which sends signed requests with an identity token to Lambda Web Functions. Your identity provider exchanges only identity data. The control plane stores platform data in Aurora, bundles and backups in S3, and deploys apps to Lambda with their settings. Apps query their databases over TLS. Logs go to CloudWatch, and a forwarder returns app logs to the control plane. KMS keys protect the encrypted data.](images/data-flows.svg)](images/data-flows.svg)

Select the diagram to open it full size.

| From | To | What | Protection |
|---|---|---|---|
| Builders and agents | Load balancer, then the control plane | Code, commands and API tokens | HTTPS with TLS 1.2 or later; WAF rate limits; allow-listed paths |
| People using apps | CloudFront | App requests and sign-in cookies | HTTPS; WAF rate limit and rules, unless turned off; cookies sealed and bound to one app's host |
| CloudFront | The app's function | The request, plus who the visitor is | Signed by CloudFront; identity token signed with ES256, lasting at most 15 minutes |
| Your identity provider | The control plane | Sign-in results and SCIM changes | OIDC with PKCE and a nonce; SCIM with an expiring bearer token |
| The control plane | Aurora | Platform data | TLS with certificate verification; settings envelope-encrypted with KMS; tokens stored as hashes |
| The control plane, then CloudFront | S3, then the visitor | [Single pages](../users/pages.md) | HTTPS; a private bucket encrypted with SSE-S3; CloudFront signs each request and may read only live files |
| The control plane | Lambda | The bundle, settings and database URL | AWS APIs over HTTPS |
| The control plane | The app's function, live or awaiting release | [Scheduled job](../users/jobs.md) and [deploy task](../users/deploy-tasks.md) calls | HTTPS, signed with the control plane's AWS role; each call also carries a signature the app checks |
| Apps | Their own database | Queries | TLS with certificate verification; one database role per project |
| Apps and builds | CloudWatch Logs | Logs | Within your account |
| The control plane | CloudWatch Logs | The audit log, within 30 seconds | Your KMS key; the host can write but not delete |
| Package registries | Builds | Packages | Through the NAT gateway; the build network is firewalled. [CodeBuild builds](../operators/builds-codebuild.md) connect from outside your VPC |
| The control plane | CodeBuild build VMs, on in new installations | Source and build settings, and the result back | HTTPS, through a private S3 bucket with signed links; deleted after each build |

Your identity provider and any registries or services you connect are outside the account, and yours to approve.

## What's stored

| Data | Where | Who can read it |
|---|---|---|
| Source code | Git repositories on the host's encrypted disk; versioned S3 backups | The project's roles; the host |
| Build bundles | Versioned S3 | Lambda; the control plane |
| Settings and database URLs | Metadata database, envelope-encrypted | Project builders and up; secret values are write-only; the running app and the build, as set for each variable |
| App databases | Aurora, one database and role per project | The app; maintainers through an audited command |
| Users, tokens and sessions | Metadata database; tokens and session secrets only as SHA-256 hashes | Platform admins, without any secrets |
| Audit log | Metadata database and CloudWatch Logs | Platform admins; your SIEM |
| App and build logs | CloudWatch Logs, forwarded to the control plane | The project's roles |

## Encryption at rest

| Data | Key |
|---|---|
| Settings and database URLs | Customer-managed KMS key, envelope encryption, rotation on |
| Repository backups and the exported audit log | Customer-managed KMS key, yours or one the install creates, rotation on |
| Apps' settings in Lambda, and builds' files | Customer-managed KMS key that only app2it and Lambda may use, rotation on |
| Aurora | Encrypted; you can set your own key on new installs |
| Build bundles | SSE-S3, because Lambda reads them directly |
| Host disk | Encrypted EBS |
| Terraform state | SSE-S3, or your own KMS key |

## Encryption in transit

TLS 1.2 or later at the load balancer and CloudFront, TLS to Aurora with verification against the RDS certificate authority, and HTTPS for every AWS API.

## Things reviewers should know

- **Secrets reach the running app as Lambda environment variables.** They're encrypted with a key that only app2it and Lambda may use, so permission to read a function doesn't show them. An AWS administrator could change that key's policy, which CloudTrail records.
- **Previews share the project's settings,** secrets included. Each gets its own empty database, unless the project chooses to share the production one.
- **Audit events and logs hold no secret values, tokens or database URLs.** Settings changes record key names only.
- **Deleted projects stay in backups for a while:** 30 days for code and release bundles, and 7 days for databases. An administrator can remove the first two sooner. See [Deleted projects](../operators/deleted-projects.md).
- **Deleted users keep their name and email address until an administrator [erases them](../operators/users.md#erasing-personal-data).** The audit log names people by ID, so it stays complete.
- **An export leaves your AWS account.** A project's owner can download its code and database. Each export is in the audit log.
