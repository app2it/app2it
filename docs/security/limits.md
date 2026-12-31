---
title: Known limits
description: What app2it doesn't do yet, what hasn't been tested, and what stays your responsibility.
sidebar:
  order: 9
---

This page lists what app2it doesn't do yet, and what hasn't been tested. Read it before relying on anything else in these guides.

## Maturity and support

- **This is an early release.** Expect changes before 1.0. The [source is public](https://github.com/app2it/app2it), so you can check the claims in these guides.
- **Support is limited.** This is a small project, with no promised response times or support terms.

## Assurance

- **No independent audit.** No third party has done a penetration test or audit.
- **Not certified.** ISO 27001 certifies organizations, and our [control mapping](/docs/security/iso-27001/) hasn't been reviewed by an auditor.
- **Deploy checks are basic.** They catch [four mistakes](/docs/security/checks/). They don't find insecure code, and a vulnerable package found after a deploy is only reported, never stopped.

## Platform

- **One control-plane host.** There's no high availability. By design, live apps keep being served by Lambda and CloudFront, but sign-in, deploys, management and scheduled jobs depend on the host. We haven't tested an outage.
- **AWS only,** in the Regions that offer Lambda Web Functions.
- **Node, static sites, binaries, and Python as a preview.** Python apps are off until an administrator
  [allows them](../operators/preview-runtimes.md), because AWS doesn't support its Python runtime for production yet.
  Streamlit and other tools that need WebSockets won't run.
- **No WebSockets,** and requests are limited to 30 seconds unless the operator raises it. [Scheduled jobs](../users/jobs.md) can run for up to 15 minutes.
- **No custom domains per app.**
- **The platform doesn't know what data an app touches.** The [app inventory](../operators/app-inventory.md) shows owners, sign-in, people, deployments and checks, not data.

## Isolation

- **Builds differ from running apps.** In new installations each runs in its own CodeBuild MicroVM. Installations from v0.1.0 use containers on the control-plane host until you change that.
- **An AWS administrator can still get at apps' secrets,** by changing a [key's policy](../operators/security.md#the-key-for-apps-settings), which CloudTrail records, or through the control plane's server. Read access alone isn't enough.
- **Previews use production secrets.** A preview gets the live app's settings, so it can reach the same outside services. Its database is separate, unless the project's `app2it.toml` shares the production one. Then a preview link grants the same data access as the live app.

## Access

- **Removing access to an app can take up to 15 minutes.**
- **App sign-in covers the whole app,** with no per-path rules.
- **Sign-in is off for an app until someone turns it on,** unless the sign-in check requires it.

## Data

- **A deleted project's data can't be removed from Aurora's backups early.** It leaves them after 7 days.
- **Erasing a user doesn't reach everything.** IP addresses in the audit log, backups, Git commits and what apps stored are [listed here](../operators/users.md#erasing-personal-data).
- **Restore drills are yours to run.** We restored a small database to an exact time and it matched, in 10 minutes. Switching app2it over to a restored database is untested. See [the drill](https://github.com/app2it/app2it/blob/main/docs/design/restore-drill.md).

## Untested

- AI agents other than Claude Code and Codex.
- Partners using a real guest account.
- Live single sign-on with providers other than Okta.
- A brand-new AWS account, end to end.
- The rename to app2it on a fresh restricted install. Earlier results used the previous names.

## AWS permissions

- Some AWS services allow only request-tag checks, so a few risks remain in what the installer can adopt.
- IAM limits aren't a spending cap.
- See [AWS permissions](/docs/security/permissions/#known-limits).
