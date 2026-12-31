---
title: Running it
description: What running app2it asks of your team, including upgrades, monitoring, backups and access reviews.
sidebar:
  order: 5
---

app2it runs in your account, so your team owns it. It's meant to be a small job, but it isn't no job.

## What your team does

| Task | What it involves |
|---|---|
| Upgrades | Applying signed releases to the host through Session Manager. Rollback means running the upgrade again with the earlier release, as long as no schema change prevents it |
| Monitoring | Pointing your monitoring at `/readyz`. app2it reports its own health but sends no alerts |
| Access reviews | Reviewing who's an admin and who holds which roles. With SCIM, accounts follow your identity provider |
| Audit | Reviewing or exporting the audit log, and verifying its hash chain |
| Backups | Aurora keeps 7 days of point-in-time recovery, and repositories have versioned S3 backups. Restore drills are yours to run |
| Host patching | The host applies operating system updates weekly on its own. Your team checks that they ran |
| Cost | Watching the AWS bill and each app's usage |

## What it handles for you

- Deploying, previewing and rolling back apps, without your team.
- Creating each project's function, database and role.
- Routing each app's address, with one wildcard certificate.
- Sign-in for each app, with no per-app work from your identity team.
- Flagging projects left without an owner, so apps can keep running when someone leaves.

## When something goes wrong

| Situation | What happens |
|---|---|
| A release fails to start | It never reaches live traffic, and the previous release keeps serving |
| A release misbehaves | A builder rolls back without a rebuild. Rollbacks skip the checks so they always work in an incident |
| A check blocks a deploy wrongly | A platform admin can override that one deployment, with a recorded reason |
| The host goes down | By design, live apps keep being served, but [sign-in and deploys depend on the host](/docs/evaluate/architecture/#what-depends-on-the-host). We haven't tested an outage |

## Limits to plan around

- One control-plane host, with no high availability.
- Hard limits of about 10,000 apps in an AWS account, or 80,000 pages in an installation. See [How far it scales](/docs/evaluate/scaling/).
- Installations from v0.1.0 build on that host until you turn on CodeBuild or disposable EC2 builds.
- A deleted project stays in backups for a time: 30 days for code and bundles, 7 days for databases. Deleted users keep their name and email address.
- Support is limited. This is a small project, with no promised response times.

The [known limits](/docs/security/limits/) page has the full list.
