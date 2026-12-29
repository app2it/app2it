# Daily dependency checks of live apps

**Status:** approved December 28, 2026, with all four recommendations. Built, and tested on the demo the same day.

## Problem

The [dependency check](dependency-check.md) looks at an app only when it is deployed. If a problem is found in a package next
month, an app that nobody deploys again keeps running with it, and nobody is told. Internal tools often go months between
deploys, so this is the common case.

## Proposal

Once a day, after the new vulnerability data arrives, check the packages of every live app. Show serious findings to the
people who can work on the app and to administrators. **It never stops or changes a running app.**

```text
$ app2it admin apps --attention
shop   live   needs attention: lodash 4.17.15 has a critical vulnerability (GHSA-…), found January 14
```

## Where the package list comes from

| Option | For | Against |
|---|---|---|
| **A. Read the lockfile from the live version's commit (recommended)** | Nothing extra to store. Works at once for apps deployed before the upgrade, and after a rollback. The same code as at deploy | Reads each app's source once a day |
| B. Save each app's package list when it deploys | Quicker checks | Existing apps aren't covered until their next deploy. Another copy to keep correct |
| C. Inspect the deployed bundle in S3 | Sees exactly what runs | Downloads every bundle daily, and bundled code often has no package names left |

app2it's Git server keeps every pushed commit, even after a force push, so the live version's source is always there.

## What people see

A finding is **serious** if it would stop a deploy in `block`: a known malicious package, or a critical vulnerability that
has a fix, in a package the app ships. Everything else is only counted, as at deploy.

| Who | Where | What |
|---|---|---|
| Builders on the project | A notice on the project's page in the console, and `app2it checks` | The package, the version to update to, and when it was found |
| Administrators | App inventory and `app2it admin apps --attention` | The same, for every app |
| Your monitoring | The audit log, which is already copied to CloudWatch Logs | One `app.vulnerable` entry for each new serious finding, and `app.vulnerable.cleared` when it is gone |

**app2it doesn't send email or chat messages,** so nobody is told unless they look or you set an alarm on the audit log.
The guide will include a CloudWatch alarm to copy. Sending messages is a larger feature that deploys and jobs would use too.

## How it works

1. When the daily data arrives, the control plane lists the live apps and checks them one at a time. Previews are
   skipped.
2. For each, it unpacks the live commit into a temporary folder, reads the lockfile as data, scans it and deletes the folder.
   No app code runs.
3. It keeps one result for each project: the commit, the time, the findings, and when each was first seen. The row goes when
   the project is deleted.
4. **Deploys come first.** Only one scan runs at a time, so a deploy waits for at most the scan in progress, about 8 seconds.
5. A new live version, a rollback included, is checked within about 10 minutes, so a fixed app doesn't wait for the next day.
6. A restart continues where it left off. If a check fails, the last result stays, with its date, and it is tried again the
   next day. After 3 days without a result, the app shows as "not checked".
7. An app with no lockfile shows "not checked" with the command that fixes it, but isn't listed as needing attention for that. Earlier
   findings aren't counted as gone.
8. At most 50 findings are kept for one app. The folder an app builds from is the project's current setting.

**Time:** about 8 seconds an app on the demo's server, so 100 apps take about 14 minutes a day in the background.

**Settings:** none. It runs when the dependency check is `report` or `block`, and `off` turns off both. An upgrade turns it
on for installations that use the check, because it only reports.

**Cost:** no new AWS resources, permissions or downloads.

## Decisions, approved December 28, 2026

1. Option A: read the lockfile from the live commit.
2. Report only, never stopping a running app, not even for a malicious package.
3. Only serious findings ask for attention.
4. Use the console, the CLI and the audit log now. Leave email and chat messages for a later design.

**Not planned:** fixing packages automatically, ignoring a single finding, checking previews, and a "check now" button.

## Tests

- An app that was clean when it was deployed, then new data that names one of its packages: it appears once in the audit
  log, stays through later days, and clears after a fixed deploy.
- A rollback to an older version with a bad package; a force-pushed branch; an app in a subfolder; a deleted project.
- A deploy during the daily run, a restart in the middle, a scan that fails, and out-of-date data.
- Who can see the results: people without a role on the project can't.

## Demo test, December 28, 2026

An upgraded installation, with the packages check in `report`, and two new Node apps: one with minimist 1.2.0, one clean:

| Test | Result |
|---|---|
| Apps that were live before the upgrade | Checked right after it |
| The two new apps | Checked at the next round, 10 minutes later: one critical problem with the version to update to, and one pass |
| Where it showed | `app2it checks`, `app2it admin apps --attention`, and one `app.vulnerable` audit entry |
| minimist updated and deployed | The problem was gone at the next round, with one `app.vulnerable.cleared` entry |
| The scanner on the server | About 173 MB of memory and 8 seconds an app, with 3.4 GB of 3.8 GB still available |

At 8 seconds each, 100 apps take about 14 minutes a day.

**Not tested there:** new data that names a package of an app deployed earlier, a second day's round, the console notice,
and the CloudWatch alarm. Local tests cover the first three, and the alarm's filter pattern was tried in CloudWatch.
