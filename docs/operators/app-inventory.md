---
title: App inventory
description: One view of every app on the installation, and what needs attention.
sidebar:
  order: 11
---

The app inventory lists every app on the installation in one place, for platform admins. Open it from
**Administration → App inventory** in the console, or run:

```bash
app2it admin apps                 # every app
app2it admin apps --attention     # only apps that need attention
app2it admin apps --json          # for scripts and reports
```

The API is `GET /api/admin/apps`.

## What each row shows

| Column | Where it comes from |
|---|---|
| App | The project, its organization and its live address, if it has one. **Disabled** or **In maintenance** if it is out of service |
| Owner | The project's owner, and whether that account is still active |
| Sign-in | **Protected** (app2it sign-in is on), **Public, allowed** (an admin recorded an exemption) or **Public** |
| People | Distinct signed-in people over the last 30 days. Counted only for protected apps, because app2it sees who signed in, not anonymous visitors |
| Last deployment | The newest deployment's status, commit and age |
| Checks | The results from the newest deployment that ran [deploy checks](deploy-checks.md) |
| Needs attention | See below |

Apps that need attention are listed first.

## What needs attention

- **Needs an owner:** the project has no owner, or its owner's account was deleted. See
  [Managing users](users.md).
- **In maintenance past the time given:** its maintainers said it would be back by now. Only a person ends maintenance.
- **Live without sign-in:** the app is live, sign-in is off, and no admin has allowed it to be public.
- **GitHub repository hasn't named this project:** it was connected before app2it checked this. See
  [Connect a project](github.md#connect-a-project).
- **A package with a serious problem:** the [daily check](deploy-checks.md#live-apps-every-day) found a known malicious
  package, or a critical vulnerability that has a fix, in the live app. It names the package, the advisory and the day.
- **Packages not checked since** a date: the daily check has had no result for 3 days.
- **Failed check** or **check not run:** the newest checks found something, or couldn't run.
- **Latest deployment FAILED** or **CHECKS_FAILED.**

## Turn an app off

If an app must stop, for example because its owner left or it leaks data:

```bash
app2it disable --project <slug> --reason "Under review"
app2it enable --project <slug>
```

Or open the project in the console, then **Settings**, or **Access** for a page. Nobody can open the app or its previews, its jobs are
skipped, and it gets no deploys. Nothing is deleted. The project's members see your reason; visitors don't. **If you, as a platform
admin, disable an app, its owner can't enable or delete it.** The audit log records both as `project.disable` and `project.enable`.

Disabling doesn't stop a task that is already running, or change the app's database password and secrets. After a leak, replace those too. See
[Maintenance and turning an app off](../users/out-of-service.md) for the details, and for maintenance mode, which a project's own
maintainers use.

## What it doesn't show

- **What data an app touches.** app2it doesn't inspect what an app reads or stores, so the inventory
  makes no claim about it. Ask each app's owner.
- **Anonymous visitors.** For request counts and errors, see each project's **Usage** tab and
  [Usage analytics](usage-analytics.md).
