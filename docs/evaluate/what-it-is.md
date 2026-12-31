---
title: What app2it is, and isn't
description: A self-hosted platform that takes AI-built internal tools to production in your own AWS account. What it does, what it doesn't, and whether it fits.
sidebar:
  order: 1
---

app2it gives the tools your people build with AI agents one route to production: inside your own AWS account, behind your existing single sign-on, with no per-user fees.

It's free and open source under Apache-2.0: [read the source](https://github.com/app2it/app2it) or [install it](../operators/install.md). It's an early release, so expect changes before 1.0.

## What it does

- **Deploys apps.** A builder pushes to Git, or deploys from the command line. The platform runs its checks, builds the app, and serves it at its own HTTPS address.
- **Puts sign-in in front of apps.** You connect your identity provider once. Turning sign-in on for an app takes one command, with no new identity provider app for each tool.
- **Gives each project what it needs.** That means an optional PostgreSQL database, encrypted settings, scheduled jobs, migrations that run before a release goes live, private previews with their own databases, and rollback to an earlier release.
- **Keeps a record.** Usage for each app, deployment history, and an append-only audit log of admin and builder actions.

## What it isn't

- **A hosted service.** You install and run it in your AWS account. Nobody else runs it for you, and no data goes to us.
- **A tool for writing apps.** It doesn't build anything. People keep using whichever AI tool your organization has approved.
- **A compliance certificate.** Its deploy checks catch [four specific mistakes](/docs/security/checks/). A pass doesn't make an app secure or compliant.
- **A way to see what data an app touches.** The platform doesn't know, and doesn't claim to.

## Does it fit?

| It fits when | It doesn't fit when |
|---|---|
| You've rolled out AI tools, and internal apps are appearing | You need another cloud; it runs only on AWS |
| You run on AWS and want these tools in your own account | Your apps need Streamlit, production support for Python (a preview today), or another server runtime |
| Apps serve tens or hundreds of people | You need high availability for the platform itself; there's one control-plane host per install |
| Your team can run a small platform | Nobody can own the platform, its upgrades and its AWS bill |

## What apps can run

Each project runs one Node process on arm64, on Node 24 or 26. Static sites and compiled binaries can run too, through a small launcher that app2it adds. Python 3.15 apps (FastAPI, Flask, Django) can run as a [preview](/docs/users/python/) that an administrator turns on.

These runtime limits matter when judging a specific app:

| Limit | Value |
|---|---|
| Regions | `us-east-1`, `us-east-2`, `us-west-2`, `ap-northeast-1` and `eu-west-1`, as of October 2026 |
| Compute | 2 vCPU and 2 GB per environment |
| Start-up | The app must be listening within about 9 seconds |
| Request length | 30 seconds, unless the operator raises it. Scheduled jobs: up to 15 minutes. Deploy tasks: up to 5. One-off runs: up to 15 |
| WebSockets | Not available; streaming responses and server-sent events work |
| Addresses | `<project>.<your platform domain>`; custom domains per app aren't supported |

An environment with no traffic stops after about 5 minutes, so the next visitor waits for a cold start. For a small Node app, that's usually under a second.

## What's proven, and what isn't

| Claim | State |
|---|---|
| Deploying from the command line | Works, and tested on real AWS |
| Single sign-on | Live-tested with Okta; our automated tests use Keycloak |
| Deploying through an AI agent | Tested with Claude Code and Codex: each took an app live and fixed a planted secret from the check's message. See [Deploying with your agent](../users/agents.md) |
| One view of every app | The [app inventory](../operators/app-inventory.md) lists each app's owner, sign-in, people, last deployment and checks; it doesn't know what data an app touches |
| Blocking deploys on failed checks | Report and block modes, and an admin override, have been tested on AWS |
| Partners through guest accounts | Designed, but not tested with a real guest |

The [known limits](/docs/security/limits/) page has the full list.

## Next

- [Architecture](/docs/evaluate/architecture/): what runs where.
- [Cost](/docs/evaluate/cost/): what drives the bill.
- [How far it scales](/docs/evaluate/scaling/): how many apps and pages fit, and what to do beyond that.
- [Security](/docs/security/data-flows/): the pages for your security team.
