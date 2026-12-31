---
title: Audit log
description: What app2it records, how the log resists tampering, how to export it, and what it doesn't cover yet.
sidebar:
  order: 6
---

app2it keeps an append-only audit log of admin and builder actions, sign-ins and provisioning. Each event records who did it, what they did, to which user, project or token, and the address it came from. **People are named by user ID, not by name or email address.** The console and CLI add the address when they show the log. Secret values, database URLs and tokens are never logged.

## What's recorded

- Account changes, sign-ins, device approvals and provisioning.
- Project creation, updates, transfers and deletion.
- Deploys, promotions, rollbacks and check overrides.
- Changes to settings, by key name only, and access to database URLs.
- Changes to access and app sign-in, and preview links.

Security-critical changes write their event in the same transaction as the change. For the rest, the event is written right after the action succeeds. If that write fails, the action still stands and the control plane logs an error naming it.

## How it's protected

- **Append-only.** A database trigger refuses changes and deletions, even from the application's own role.
- **Hash-chained.** Each event's hash covers the previous one. `app2it admin audit --verify` recomputes the chain, and fails if any event was changed, removed or reordered.
- **Never erased.** [Erasing a user](../operators/users.md#erasing-personal-data) clears their account, not the log. Their events stay, and show as `erased user (usr_…)`.
- **Exported.** Every event is copied within 30 seconds to CloudWatch Logs, where the host can write but not delete. The default retention is 400 days, and the export resumes after an outage.

**One real limit:** someone with full database control could drop the trigger and rebuild a consistent chain. To detect that, record the hash `--verify` prints somewhere outside app2it, such as a ticket or a log archive.

## Using it

```text
app2it admin audit                    # the newest 100 events
app2it admin audit --json --limit 0   # every event, one JSON object per line
app2it admin audit --verify           # check the hash chain
app2it admin users --all --json       # whose ID is whose, for your SIEM
```

Administrators can turn on [alarms](../operators/security.md#security-alarms) for vulnerable apps, new administrators, overridden checks and refused sign-ins. Point your SIEM at the CloudWatch Logs group, or subscribe it to S3 with Object Lock for write-once archives. The database copy is never deleted, and retention applies only to the export.

## What isn't logged yet

- Requests made with personal tokens, as sign-ins. Each request carries the token, so there's no sign-in event.
- Actions by the platform itself, such as a build finishing. Those are in each deployment's log.
- The pusher's address on `git.push`. The source is recorded as the Git server.

People opening protected apps appear in usage, as a count per day kept for 35 days, not as audit events.
