---
title: Known limits
description: What app2it doesn't do yet, what hasn't been tested, and what stays your responsibility.
sidebar:
  order: 9
---

This page lists what app2it doesn't do yet, and what hasn't been tested. Read it before relying on anything else in these guides.

## Availability of the code

- **The code isn't public yet.** You can't read or run it today. Claims here can't be verified by you until it's released.
- **Support is limited.** This is a small project, with no promised response times or support terms.

## Assurance

- **No independent audit.** No third party has done a penetration test or audit.
- **Not certified.** ISO 27001 certifies organizations, and our [control mapping](/docs/security/iso-27001/) hasn't been reviewed by an auditor.
- **Deploy checks are basic.** They catch [three mistakes](/docs/security/checks/). They don't find vulnerable dependencies or insecure code.

## Platform

- **One control-plane host.** There's no high availability. By design, live apps keep being served by Lambda and CloudFront, but sign-in, deploys, management and scheduled jobs depend on the host. We haven't tested an outage.
- **AWS only,** in the Regions that offer Lambda Web Functions.
- **Node, static sites and binaries only.** Python tools such as Streamlit won't run.
- **No WebSockets,** and requests are limited to 30 seconds unless the operator raises it.
- **No custom domains per app.**
- **The platform doesn't know what data an app touches.** The [app inventory](../operators/app-inventory.md) shows owners, sign-in, people, deployments and checks, not data.

## Isolation

- **Builds differ from running apps.** They run in containers on the control-plane host by default, unless you turn on disposable EC2 builds.
- **The runtime role is shared by default.** Per-project roles are opt-in. See [isolation](/docs/security/isolation/).
- **Secrets are visible to AWS principals** who can read a function's configuration.
- **Previews use production data.** A preview link grants the same data access as the live app.

## Access

- **Removing access to an app can take up to 15 minutes.**
- **App sign-in covers the whole app,** with no per-path rules.
- **Sign-in is off for an app until someone turns it on,** unless the sign-in check requires it.

## Data

- **No logged hard delete or project export yet.**
- **Restore drills are yours to run.**

## Untested

- Block mode for checks on AWS.
- Deploying through real AI agents.
- Partners using a real guest account.
- Live single sign-on with providers other than Okta.
- A brand-new AWS account, end to end.
- The rename to app2it on a fresh restricted install. Earlier results used the previous names.

## AWS permissions

- Some AWS services allow only request-tag checks, so a few risks remain in what the installer can adopt.
- IAM limits aren't a spending cap.
- See [AWS permissions](/docs/security/permissions/#known-limits).
