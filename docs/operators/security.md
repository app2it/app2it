---
title: Security settings
description: Encryption keys, preview link signing, and what stays your responsibility.
sidebar:
  order: 13
---

This page covers the security settings you choose when installing and running app2it. The [security guides](../security/data-flows.md) explain the design, data flows, isolation, evidence and limits for reviewers.

## Encryption keys

| Data | Key | Setting |
|---|---|---|
| Settings and database URLs | Customer-managed KMS key `alias/<prefix>-<env>-secrets`, envelope encryption, rotation on | Created by the installer |
| Repository backups and the exported audit log | Your key, or `alias/<prefix>-<env>-data`, rotation on | `data_kms_key_arn` |
| Aurora | Encrypted; a customer key for new installations | `database_kms_key_arn` |
| Terraform state | SSE-S3, or your key | `bootstrap-state.sh --kms-key-arn` |

The prefix is `app2it` by default. A key you bring for `data_kms_key_arn` must let CloudWatch Logs use it for the audit group, so copy the `AuditLogGroup` statement from `infra/aws/kms.tf` into its key policy.

## Preview links

Branch previews and releases awaiting `app2it promote` are served at `<project>--<branch>` and `<project>--next` hosts, which the CloudFront edge function protects. A visitor needs a signed token for that exact host, created by `app2it preview url`. It lasts 24 hours by default and at most 7 days, and creating it is recorded as a `preview.link` audit event.

The signing key is 32 random bytes the control plane stores under `_key` in the routes CloudFront KeyValueStore, where the edge function reads it. Anyone who can read that store can mint links, so keep `cloudfront-keyvaluestore:*` read access as narrow as write access. To revoke every outstanding link, delete `_key`, then restart the control plane so it drops its cached key and creates a new one.

Previews share the production database and settings, so a preview link grants the same data access as the live app.

## Your responsibilities

- Your AWS account and its administrator access.
- Your identity provider, MFA, and who is assigned to app2it.
- Who is a platform admin, and reviewing access.
- Reviewing the [audit log](users.md#audit-log), and recording its hash outside app2it.
- Applying [releases](releases.md).
- Backups beyond the defaults, and restore drills.
- Limiting who can read Lambda function configuration, which includes apps' secret settings.

## AWS permissions

See [AWS permissions](aws-permissions.md) for the installer and controller policies, permissions boundaries and project runtime roles. Per-project roles apply when a project is next deployed, so redeploy projects after turning them on.
