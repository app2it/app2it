---
title: Export or delete a project
description: Take a copy of a project's code, database and settings, and delete it.
---

Only the project's owner, an organization owner or a platform admin can export or delete a project. Both are recorded in the audit log. If a platform admin [disabled the app](out-of-service.md), only a platform admin can delete it.

## Export

```bash
app2it projects export my-app
```

This makes a folder such as `my-app-export-2026-12-28`:

| File | What it holds |
|---|---|
| `code.bundle` | Every branch and tag. Open it with `git clone code.bundle my-app` |
| `database.sql.gz` | The database's tables and data, if the project has one |
| `project.json` | Settings, names of environment variables, jobs, access and deployment history |
| `README.md` | What is in the folder and how to restore it |

**Not included:** the values of environment variables, build and app logs, release bundles and the audit log. Save the values you need yourself; app2it can't show a secret's value again.

**Keep the folder safe.** It holds the app's real data. Only your user account on the computer can open it.

- The app keeps running, and the database is saved as it was when its export started. Pushes and changes made during the export may be missing.
- One database export runs at a time on an installation, for up to an hour.
- If anything fails, app2it says so and removes the folder, so you never have half an export. Run it again.

To restore the database, use an empty Postgres 18 database and `psql` 18 or later:

```bash
gunzip -c database.sql.gz | psql -v ON_ERROR_STOP=1 "$DATABASE_URL"
```

There is no command to import a project into app2it. Create a new project, push the code to it, and load the database from your app or a script.

## Delete

```bash
app2it projects export my-app                         # if you want to keep a copy
app2it db destroy --project my-app --confirm my-app   # first, if it has a database
app2it projects delete my-app --confirm my-app --reason "replaced by my-app-v2"
```

The app stops being served, and within about 10 minutes app2it removes its previews and their databases, scheduled jobs, environment variables, release bundles, git repository and access lists. After that the name can be used again.

**Logs are kept.** Your platform team can still read the app's logs until they expire, 90 days by default, and app2it keeps the build logs and run history.

**Backup copies stay for a while:** about 30 days for code and release bundles, and 7 days for the database. Your platform team can remove the code and bundle copies sooner. The project's name, who deleted it, when and why are kept for good.
