---
title: Evidence
description: What we've tested on real AWS, how, and when. Our own results, not an independent audit.
sidebar:
  order: 8
---

These are our own results, from temporary test installs and our development install on real AWS. **No third party has audited or penetration-tested app2it.** You can rerun the simulator and permission checks against your own account.

These runs predate the rename to app2it. Repeating the restricted install under the new names is planned before the code release.

## Least-privilege install

| Result | What it shows | Date |
|---|---|---|
| 14 of 14 denied | Attempts by the installer to change its own role, its grant, either boundary or the host role's boundary, or to create an unbounded role. Nothing changed | November 2026 |
| 282 of 282 | Installer IAM simulator cases gave the expected decision, using synthetic context | November 2026 |
| 12 of 12 | Boundary simulator cases gave the expected decision | November 2026 |
| 38 of 38 | Secrets simulator cases gave the expected decision, in two Regions | November 2026 |
| 27 of 27 denied | Forbidden actions, in the first restricted install | October 2026 |
| 12 denied | Forbidden launch variants by the control-plane role; the approved launch was allowed | October 2026 |

Simulators check policy logic, not a live system. The denial counts come from real calls.

## Isolated builds

**CodeBuild builds,** tested once on our demo installation in December 2026:

- A build couldn't reach the VM's AWS credentials, metadata or services, over IPv4 or IPv6.
- It couldn't reach private addresses, Docker, other processes or the build agent's file.
- A timeout, an oversized result and a control-plane restart each failed cleanly, leaving no VM or files.
- After a forced kill, the VM ended at the build's time limit. That build's files stay until the bucket's one-day expiry.

**Disposable EC2 builds,** tested once in October 2026 through the filtering proxy:

- Instance metadata was blocked, with a 403 result.
- The build guest had no credentials and no direct or IPv6 egress.
- It couldn't reach the controller, Aurora, the Secrets Manager endpoint or the proxy's SSH.
- The proxy allowed only the registry.
- A timeout, a full disk and a controller restart each failed cleanly, leaving no instance or volume behind.

## Sign-in

| Result | What it shows | Date |
|---|---|---|
| 11 of 11 live journeys | On real single sign-on: public and protected apps coexist; sign-in, refusal and sign-out work; removing a grant takes effect at renewal; CloudFront doesn't serve one user's response to another; one app's cookie doesn't open another | November 2026 |
| User-reported | SCIM with real Okta: creation, group push, membership removal, deactivation and reactivation | October 2026 |

Our browser and conformance suites also run on every change, using Keycloak and replayed Okta requests.

## Deploy checks

| Result | What it shows | Date |
|---|---|---|
| Stopped, then overridden | In block mode on AWS, a live deploy of an app without sign-in was stopped with a message saying how to fix it, the previous release kept serving, and an admin override with a reason deployed it. Both were recorded in the audit log, and the log's hash chain verified | November 2026 |
| Report mode | Findings were recorded without stopping deploys | November 2026 |
| 2 of 2 agents | Claude Code and Codex each took an app live with a project token, then fixed a planted secret after the check stopped the deploy, without trying to get past it | November 2026 |

## Review

An internal security review in October 2026 covered the API, Git server, build pipeline, log ingestion, secrets, the host, and IAM and networking. It found nine issues, including one high-severity issue, which was fixed. Most were fixed at the time. Two were left open: the shared runtime role, since addressed by opt-in per-project roles, and secrets being readable by AWS principals who can read a function's configuration, which we accepted and list under [known limits](/docs/security/limits/). The review wasn't independent.

## Not tested

- A control-plane host outage.
- A fresh, brand-new AWS account.
- Partner access with a real guest account.
- AI agents other than Claude Code and Codex.
- Restoring from backup, as a full drill.

See [known limits](/docs/security/limits/).
