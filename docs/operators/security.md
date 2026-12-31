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
| Apps' settings in Lambda, and builds' files | `alias/<prefix>-<env>-apps`, rotation on. Only app2it and Lambda may use it | `apps_kms_key_arn` |
| Aurora | Encrypted; a customer key for new installations | `database_kms_key_arn` |
| Terraform state | SSE-S3, or your key | `bootstrap-state.sh --kms-key-arn` |

The prefix is `app2it` by default. A key you bring for `data_kms_key_arn` must let CloudWatch Logs use it for the audit group, so copy the `AuditLogGroup` statement from `infra/aws/kms.tf` into its key policy.

### The key for apps' settings

Each app gets its settings, secrets included, as Lambda environment variables. This key hides them from people who can
read functions in your AWS account, administrators included. The [bootstrap](install.md) creates it.

**Never disable or delete this key. Apps stop starting without it.** AWS waits 30 days before it deletes the key.

- To read a secret in AWS, an administrator must first change the key's policy, or get into the control plane's server.
  CloudTrail records a policy change as `PutKeyPolicy`, so consider an alert on it.
- An app deployed with one key keeps using it. If you replace the key, deploy every app again before you retire the old
  one.
- With your own key, copy the policy from `infra/aws/templates/apps-key-policy.json.tftpl`.

## Preview links

Branch previews and releases awaiting `app2it promote` are served at `<project>--<branch>` and `<project>--next` hosts, which the CloudFront edge function protects. A visitor needs a signed token for that exact host, created by `app2it preview url`. It lasts 24 hours by default and at most 7 days, and creating it is recorded as a `preview.link` audit event.

The signing key is 32 random bytes the control plane stores under `_key` in the routes CloudFront KeyValueStore, where the edge function reads it. Anyone who can read that store can mint links, so keep `cloudfront-keyvaluestore:*` read access as narrow as write access. To revoke every outstanding link, delete `_key`, then restart the control plane so it drops its cached key and creates a new one.

A preview has the live app's settings and secrets, and its own empty database. A project can choose to share the production database with its previews (`preview = "shared"` in `app2it.toml`). Then a preview link grants the same data access as the live app.

## Security alarms

app2it sends no messages itself. It can create CloudWatch alarms on the exported [audit log](users.md#audit-log) that notify
an SNS topic you already have. Set the topic in your Terraform variables, then plan and apply:

```hcl
security_alarm_topic_arn = "arn:aws:sns:us-east-1:123456789012:security"
```

| Alarm | When |
|---|---|
| `<prefix>-<env>-security-vulnerable-app` | The [daily check](deploy-checks.md#live-apps-every-day) finds a serious problem in a live app |
| `<prefix>-<env>-security-new-administrator` | Someone creates a platform administrator |
| `<prefix>-<env>-security-checks-overridden` | An administrator runs a deployment past its checks |
| `<prefix>-<env>-security-refused-sign-ins` | app2it refuses at least 5 sign-ins within an hour |

- **The topic** must be a standard one in the same account and Region. If it's encrypted, use a customer-managed key whose
  policy lets CloudWatch use it. The `alias/aws/sns` key doesn't work with alarms.
- **Refused sign-ins** are people your identity provider signed in but app2it didn't accept. Wrong passwords are in your
  identity provider's own log.
- **The restricted installer role** needs permission for alarms. Run `make installer-policies ENV=<env>`, then review and
  apply the bootstrap before turning them on.
- **Cost:** AWS charges for four alarms, and for each metric in months when its event happens.
- **Test it** after the apply: `aws cloudwatch set-alarm-state --alarm-name <name> --state-value ALARM --state-reason test`.

## The apps' firewall

AWS's web firewall (WAF) stands in front of every app, with three rules:

| Rule | What it stops | What the visitor gets |
|---|---|---|
| Rate limit | More than 10,000 requests in 5 minutes from one address to one app | 429 and "Too many requests from your network" |
| Amazon's IP reputation list | Addresses that AWS has seen attacking or scanning | CloudFront's 403 page |
| Amazon's known bad inputs | Requests that match known exploits | CloudFront's 403 page |

- **Change the limit** with `app_rate_limit_per_5min`. People in one office often share an address, so don't set it low.
  It's protection against floods, not an exact quota: AWS can take 30 seconds or more to act.
- **See what it blocked** in the AWS console, under WAF, Global, `<prefix>-<env>-apps`: counts, and samples from the last
  3 hours. app2it keeps no log of blocked requests.
- **It doesn't replace safe code.** It doesn't look for SQL injection or cross-site scripting, or stop an attack spread
  over many addresses. Amazon's common rule set is left out because it blocks requests over 8 KB, so most uploads.
- **Cost:** $8 a month, about $7.30 from February 1, 2027, plus $0.60 for each million requests. It costs the same while
  the installation is stopped.
- **Turn it off** with `app_firewall = false` and a Terraform apply.
- **The restricted installer role** needs permission for it. Run `make installer-policies ENV=<env>`, then review and
  apply the bootstrap first.

The API, Git and the console have their own firewall, with a rate limit and the same IP reputation list.

## Browser security headers

CloudFront adds these headers to every app's responses, with AWS's managed `SecurityHeadersPolicy`:

| Header | Value | If the app sends its own |
|---|---|---|
| `Strict-Transport-Security` | `max-age=31536000` | The app's is used |
| `X-Frame-Options` | `SAMEORIGIN` | The app's is used |
| `Referrer-Policy` | `strict-origin-when-cross-origin` | The app's is used |
| `X-XSS-Protection` | `1; mode=block` | The app's is used |
| `X-Content-Type-Options` | `nosniff` | Always `nosniff` |

They start with the first Terraform apply after an upgrade to v0.3.0. **Check first for apps shown inside a page on another
site,** such as an intranet portal: browsers stop showing them there until the app
[allows it](../users/your-app.md#security-headers). To keep the headers off, set `app_security_headers = false`.

app2it adds no Content Security Policy, because a safe one depends on each app.

## Your responsibilities

- Your AWS account and its administrator access.
- Your identity provider, MFA, and who is assigned to app2it.
- Who is a platform admin, and reviewing access and [tokens](access.md#how-long-tokens-last).
- Reviewing the [audit log](users.md#audit-log), and recording its hash outside app2it.
- Applying [releases](releases.md).
- Backups beyond the defaults, and restore drills.
- Limiting who can change KMS key policies, or get into the control plane's server. Either gives access to apps' secrets.

## AWS permissions

See [AWS permissions](aws-permissions.md) for the installer and controller policies, permissions boundaries and project runtime roles. Each app has its own role. With `enable_project_execution_roles = false`, all apps share one, and one app could write to another's logs.
