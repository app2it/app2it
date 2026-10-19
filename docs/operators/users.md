# Managing users

Platform admins manage accounts with `appit admin`. Users are named by email
address or ID. Every change below is recorded in the [audit log](#audit-log).
All of it is also available in the API under `/api/admin/` (admins only).

## Accounts

```bash
appit admin create-user --email dev@example.com [--name "Dev"] [--admin]
appit admin users                 # active and disabled users
appit admin users --all           # including deleted ones
appit admin user dev@example.com  # details and owned projects
```

`create-user` prints the new user's first token once. Send it to them over a
channel you trust; they sign in with `appit login`.

## Removing access

Nothing is ever erased. Choose by whether the person might come back.

| Command | Effect | Reversible |
|---|---|---|
| `appit admin disable <user>` | API and Git access stop at once. Tokens, projects and history are kept. | `appit admin enable <user>` |
| `appit admin delete <user> --reason "…"` | Soft delete: all tokens are revoked and the user is hidden from `admin users`. The record, who deleted it, when and why are kept. | No |
| `appit admin reset-tokens <user> [--issue]` | Revokes every token, for example after a leak. `--issue` prints one replacement token. | Not needed |

- Git access is re-checked within 30 seconds, because the Git server caches
  authorizations that long. API access stops on the next request.
- You cannot disable, delete or reset your own account, so there is always an
  admin left. Ask another admin.
- A deleted user's email address stays reserved: it cannot be reused for a new
  account.
- Apps keep running whatever happens to their owner.

## Projects whose owner left

A deleted user's projects keep running and are flagged as needing an owner:

```bash
appit admin projects --needs-owner
appit admin transfer <project> --to new-owner@example.com
```

The new owner must be an active user. Teams can share projects too; see
[Organizations, teams and access](access.md).

## Audit log

appit keeps an append-only audit log. Each event records who did it, what
they did and to which user, project or token, the address it came from, and
details such as a deletion reason. Secret values, database URLs and tokens
are never logged; environment changes record key names only.

| Recorded | Actions |
|---|---|
| In the same transaction as the change | `user.disable`, `user.enable`, `user.delete`, `user.tokens.reset`, `project.transfer`, `project.delete` (detail: original slug and reason), `deploy.rollback` (its detail records whether it paused auto-deploy) |
| Right after the action succeeds | `user.create`, `project.create`, `project.update`, `deploy.request`, `deploy.promote`, `preview.link`, `preview.remove`, `github.connect`, `github.disconnect`, `job.run`, `git.push` (including ignored pushes), `env.set`, `env.unset`, `database.create`, `database.delete`, `database.credentials.read`, `token.create`, `token.revoke` |

If an event in the second group cannot be written, the action still stands
and the control plane logs an `ERROR` line naming it. For `git.push` the
source is `git-server`: the Git server does not pass on the pusher's address
yet.

```bash
appit admin audit                    # the first 100 events, oldest first
appit admin audit --after 2400       # events after sequence number 2400
appit admin audit --limit 0          # everything
appit admin audit --json --limit 0   # one JSON event per line, for a SIEM or archive
appit admin audit --verify           # check the hash chain from the first event
```

**How it is protected**
- The database refuses to change or delete audit events (a trigger on the
  table), even for the application's own database role.
- Each event's hash covers the previous event's hash. `--verify` recomputes
  the chain and fails if any event was changed, removed or reordered.
- Someone with full database control could drop the trigger and rebuild a
  consistent chain. To detect that, record the hash `--verify` prints
  somewhere outside appit (a ticket, a log archive). A rewritten log cannot
  keep that hash for that event.
- **Export:** the control plane copies every event, as it happens (within 30
  seconds), to the CloudWatch Logs group `/appit-<env>/audit`, one JSON line
  per event with its hash chain. The host can write there but not delete;
  CloudWatch keeps events for `audit_log_retention_days` (default 400). Point
  your SIEM at that group, or subscribe it to S3 with Object Lock for
  write-once archives. The export resumes where it stopped after any outage.

Single sign-on adds `user.signin`, `device.approve` and `device.deny`
([Single sign-on](sso.md)).

**Not yet logged:** sign-ins with personal tokens (they are not sign-ins:
each request carries the token), and actions
by the platform itself, such as a build finishing or a release rolling back
(those are in each deployment's log). A retention setting and the export are
part of V2 track E3. The database copy is never deleted; retention applies
to the exported copy.
