---
title: Managing users
description: Create, disable and remove accounts, handle departed owners, and read the audit log.
sidebar:
  order: 5
---

Platform admins manage accounts with `app2it admin`. Users are named by email
address or ID. Every change below is recorded in the [audit log](#audit-log).
All of it is also available in the API under `/api/admin/` (admins only).

## Accounts

```bash
app2it admin create-user --email dev@example.com [--name "Dev"] [--admin]
app2it admin users                 # active and disabled users
app2it admin users --all           # including deleted ones
app2it admin user dev@example.com  # details and owned projects
```

`create-user` prints the new user's first token once. Send it to them over a
channel you trust; they sign in with `app2it login`.

With [single sign-on](sso.md), a person's first sign-in matches their account by
verified email address. If your provider doesn't verify addresses, link the
account to the provider's user ID instead (in Okta, the ID starting with `00u`):

```bash
app2it admin link-sso dev@example.com --subject 00u1abcd2EFGH3ijk4l5
```

`--replace` changes an existing link. Accounts that Okta provisions over
[SCIM](scim.md) are linked automatically on first sign-in. Each link is in the
audit log as `user.sso.link`.

## Removing access

These keep the person's record, and every log. Choose by whether they might come back.

| Command | Effect | Reversible |
|---|---|---|
| `app2it admin disable <user>` | API and Git access stop at once. Tokens, projects and history are kept. | `app2it admin enable <user>` |
| `app2it admin delete <user> --reason "…"` | Soft delete: all tokens are revoked and the user is hidden from `admin users`. The record, who deleted it, when and why are kept. | No |
| `app2it admin reset-tokens <user> [--issue]` | Revokes every token, for example after a leak. `--issue` prints one replacement token. | Not needed |

- Git access is re-checked within 30 seconds, because the Git server caches
  authorizations that long. API access stops on the next request.
- You cannot disable, delete or reset your own account, so there is always an
  admin left. Ask another admin.
- A deleted user's email address stays reserved, until you
  [erase their personal data](#erasing-personal-data).
- Apps keep running whatever happens to their owner.

## Erasing personal data

If someone asks for their personal data to be erased, delete their account first, then erase it:

```bash
app2it admin delete dana@example.com --reason "left the company"
app2it admin erase dana@example.com --confirm dana@example.com
```

Or open **Administration → Users** in the console and choose **Erase** under **Deleted users**. **This can't be undone.**

| Erased | Kept |
|---|---|
| Name and email address | The user ID, such as `usr_1a2b3c` |
| The link to their single sign-on, and their SCIM record | When the account was deleted, and by whom |
| The reason for the deletion, in the account's record | **Every log,** complete and unchanged |
| Their project limit and access to apps | Their projects, until you transfer them |

- **The audit log names people by ID only,** so nothing in it needs to change. The console and CLI look up the email
  address when they show the log. After erasing, they show `erased user (usr_1a2b3c)`.
- **The email address can be used again.** A new account gets a new ID and inherits nothing.
- **Remove the person from your identity provider first.** If it still lists them, SCIM can create a new account.
- **Keep names out of free text.** A deletion reason or a token's name stays in the audit log as it was typed.

**What erasing doesn't cover:**
- IP addresses in the audit log, and the provider's own ID for the person when a sign-in was refused or linked by hand.
- Aurora's backups, for 7 days, and the server's own log until it rotates. That log has the email address of anyone
  whose sign-in was refused.
- What your apps stored. Apps with app2it sign-in receive the person's name and email address.
- Git commits, which carry their author's name and email address.
- Your identity provider, and exports or reports people saved.

## Projects whose owner left

A deleted user's projects keep running and are flagged as needing an owner:

```bash
app2it admin projects --needs-owner
app2it admin transfer <project> --to new-owner@example.com
```

The new owner must be an active user. Teams can share projects too; see
[Organizations, teams and access](access.md).

## Audit log

app2it keeps an append-only audit log. Each event records who did it, what
they did and to which user, project or token, the address it came from, and
details such as a deletion reason. **Events name people by user ID,** never by
name or email address; the CLI and console add the address when they show them. Secret values, database URLs and tokens
are never logged; environment changes record key names only.

| Recorded | Actions |
|---|---|
| In the same transaction as the change | `user.disable`, `user.enable`, `user.delete`, `user.erase`, `user.tokens.reset`, `user.sso.link`, `project.transfer`, `project.disable`, `project.enable`, `project.maintenance.on`, `project.maintenance.off`, `project.delete` (detail: original slug and reason), `deploy.rollback` (its detail records whether it paused auto-deploy) |
| Right after the action succeeds | `user.create`, `project.create`, `project.update`, `deploy.request`, `deploy.promote`, `page.publish`, `preview.link`, `preview.remove`, `github.connect`, `github.disconnect`, `job.run`, `deploy.task`, `git.push` (including ignored pushes), `env.set`, `env.unset`, `database.create`, `database.delete`, `database.credentials.read`, `token.create`, `token.revoke` |
| When the export starts, even if it then fails | `project.export`, `database.export` |
| By app2it itself | `project.removed`, when cleanup after a deletion has finished |

If an event in the second group cannot be written, the action still stands
and the control plane logs an `ERROR` line naming it. For `git.push` the
source is `git-server`: the Git server does not pass on the pusher's address
yet.

```bash
app2it admin audit                    # the newest 100 events, newest last
app2it admin audit --after 2400       # 100 events after sequence number 2400
app2it admin audit --limit 0          # everything
app2it admin audit --json --limit 0   # one JSON event per line, for a SIEM or archive
app2it admin users --all --json       # whose ID is whose
app2it admin audit --verify           # check the hash chain from the first event
```

**How it is protected**
- The database refuses to change or delete audit events (a trigger on the
  table), even for the application's own database role.
- Each event's hash covers the previous event's hash. `--verify` recomputes
  the chain and fails if any event was changed, removed or reordered.
- Someone with full database control could drop the trigger and rebuild a
  consistent chain. To detect that, record the hash `--verify` prints
  somewhere outside app2it (a ticket, a log archive). A rewritten log cannot
  keep that hash for that event.
- **Export:** the control plane copies every event, as it happens (within 30
  seconds), to the CloudWatch Logs group `/<prefix>-<env>/audit` (`app2it` by default), one JSON line
  per event with its hash chain. The host can write there but not delete;
  CloudWatch keeps events for `audit_log_retention_days` (default 400). Point
  your SIEM at that group, or subscribe it to S3 with Object Lock for
  write-once archives. The export resumes where it stopped after any outage.
- **After restoring app2it's own database** to an earlier time, revoked tokens work again and deleted users are back.
  `APP2IT_ENV=prod scripts/security-changes.py --since <time>` reads the exported copy and prints a command for each
  change to repeat. It changes nothing itself.

Single sign-on adds `user.signin`, `user.signin.refused` (a person your provider signed in but
app2it refused, with the provider's ID for them and the reason; the email address the provider sent is in the
control plane's own log), `device.approve` and `device.deny`
([Single sign-on](sso.md)), and SCIM adds events with the actor `scim` ([SCIM provisioning](scim.md)).

**Not yet logged:** sign-ins with personal tokens (they are not sign-ins:
each request carries the token), and actions
by the platform itself, such as a build finishing or a release rolling back
(those are in each deployment's log). The database copy is never deleted;
retention applies to the exported copy.
