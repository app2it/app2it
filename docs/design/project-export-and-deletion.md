# Project export and permanent deletion

**Status:** approved December 28, 2026, with all four recommendations. Built, and tested on the demo the same day.

## Problem

- **Getting data out.** A project's code can be cloned, but its database is on a private network, so there is no simple way
  to take the data. The settings are spread over several commands.
- **Proving it is gone.** `app2it projects delete` removes everything live within minutes. Copies stay in backups for a
  time, and no page says which, or for how long. An administrator with a data-protection request needs both answers.

## Fix first

Two faults in deletion, found while writing this and fixed in #17:

1. **A name can be reused too early.** Deleting a project frees its name at once, but cleanup removes the repository and
   routes by name at least two minutes later. A new project that takes the name in between starts with the old project's
   repository, and then cleanup deletes it. A test with the real repository code showed both.
   **Fix:** hold the name until cleanup has finished, usually under 10 minutes. Creating a project with it says so.
2. **Some rows stay.** Cleanup misses three tables: whether the app needs sign-in, who may use it, and unfinished
   sign-ins. They hold user and team IDs. **Fix:** delete them, and add a migration for projects deleted earlier.

## Export

### Options

| Option | For | Against |
|---|---|---|
| **A. The CLI builds a folder; the control plane streams the database (recommended)** | Nothing extra is stored in AWS. No new AWS permissions | CLI only. A dropped connection means starting again |
| B. The control plane builds an archive in S3 and gives a link | Works from the console, and suits large databases | Makes another copy of the data to protect and delete. New permissions |
| C. Document the manual steps | No code | Doesn't work for the database, which can't be reached from outside |

### What you get

```text
$ app2it projects export shop
shop-export-2026-12-28/
  code.bundle       every branch and tag; open it with: git clone code.bundle
  database.sql.gz   tables and data, if the project has a database
  project.json      settings, variable names, jobs, access and deployment history
  README.md         what is here, what isn't, and how to restore it
```

- **Who:** the project's owner, or an organization or platform admin: the same people who can delete it. Each export is in
  the audit log.
- **Secrets:** `project.json` lists the names of environment variables and never their values. app2it never shows
  a secret's value today, and an export shouldn't be a way around that.
- **Not included:** build and app logs, release bundles (they can be built from the code) and the audit log.
- The database file holds the app's real data, so the CLI makes the folder readable only by you and says so.

### How the database part works

1. The control plane runs `pg_dump` as the project's own database role, so it can read only that database.
   The password goes in a private file, not on the command line.
2. The output is plain SQL, compressed and streamed straight to the CLI. Nothing is written to the server's disk.
3. The compressed file is closed properly only if `pg_dump` succeeded. The CLI checks this, so a partial export is
   reported as a failure and its file removed.
4. While `pg_dump` is silent, the server sends an empty block every 20 seconds, so the load balancer, which allows 120
   seconds of silence, keeps the connection open.
5. One export runs at a time, for up to an hour. It uses one of the project's 20 connections, and the app keeps running.

The server needs the `postgresql18` package, 2 MB, which Amazon Linux 2023 offers in the same version as our default
database (18.6). `pg_dump` must be at least as new as the database, so it has to be updated with it.

## Deletion

### What happens to each copy

| Data | Live copy | Other copies |
|---|---|---|
| App, preview versions, execution role, app logs | Removed in minutes | None |
| Code | Removed in minutes | Old backup versions, 30 days |
| Release bundles | Removed in minutes | Old versions, 30 days |
| Database | Removed by `app2it db destroy` | Aurora backups, 7 days |
| Environment variables, deployments, jobs, access | Removed in minutes | Aurora backups, 7 days |
| Name, dates, who deleted it and why | Kept | Audit log and its export |

S3 removes old versions some time after the 30 days, not on the exact day. Snapshots or exports that you made yourself
are not covered.

### Options for the backup copies

| Option | For | Against |
|---|---|---|
| **A. Let them expire, show the date, and give administrators a script to remove the S3 copies sooner (recommended)** | app2it's server still can't destroy backups, even if someone takes it over | Early removal is a second step, with AWS admin access |
| B. Let app2it's server remove old versions | One command | Someone who takes over the server could wipe every project's backups. Wider permissions for every customer |
| C. Keep old versions for less time | Simple | Less time to undo a mistake, for every project |

With option A:

- `app2it admin projects --deleted` lists deleted projects: who, when and why, whether cleanup has finished, and the date
  by which the backup copies expire. Cleanup finishing also goes in the audit log, so there is a record to show.
- `scripts/purge-project.py <project id>` removes that project's old S3 versions, using the administrator's own AWS access.
  It refuses a project that isn't deleted and cleaned up, shows what it would remove, and needs `--confirm`.
  Code backups are stored by name, so it takes only versions from that project's own lifetime, and keeps
  the delete marker if an earlier project had the name. Without it, that project's old backup would be current again.
- **Aurora backups can't be edited.** The deleted data leaves them after 7 days, whatever we build. The guide will say so.

**No change:** deleting a database stays its own step. `projects delete` still refuses while there is one, and now also
suggests an export first.

## Recommendations to approve

1. The two fixes, in their own pull request, before the rest.
2. Export option A, with the CLI only and no secret values.
3. Deletion option A: the list, the audit entry and the administrator's script.
4. A guide page for both, and the table above in the security docs.

**Not planned:** an import command, exporting a whole organization, and scheduled exports.

## Tests

- **Fixes:** reuse a name during cleanup; check every table that refers to a project, so a new one can't be missed.
- **Export:** restore the files into an empty Postgres and compare them; stop `pg_dump` part-way; drop the connection;
  try it as each role; search the whole export for a known secret value.
- **Deletion:** run the script against the AWS emulator with two projects that used the same name, and check that only the
  right versions go.

## Demo test, December 28, 2026

An upgraded installation, with one Node app that had a 68 MB database:

| Test | Result |
|---|---|
| The upgrade | Installed `postgresql18` (18.7) by itself |
| Export | 2.7 seconds. Restored into an empty Postgres 18: all 60,000 rows, and the next ID was right |
| Secrets | The database password was in neither the SQL nor `project.json` |
| Deleting while it had a database | Refused, and suggested an export |
| Reusing the name during cleanup | Refused |
| Cleanup | Finished in about 8 minutes, with a `project.removed` audit entry |
| `purge-project.py` | The dry run changed nothing. With `--confirm`, it removed the app's 4 entries and left the other 278 in the two buckets |

**Not tested there:** an export that takes longer than the load balancer's 120 seconds, and a name used by two projects.
Local tests cover the empty blocks that keep a quiet connection open, and the shared name.
