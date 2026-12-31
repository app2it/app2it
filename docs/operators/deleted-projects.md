---
title: Deleted projects
description: See what was deleted, when its backups expire, and remove them sooner.
---

[Deleting a project](../users/export-delete.md) removes the app, its code and its settings within about 10 minutes. **It never deletes logs.** This page is about the copies in backups, for example when you answer a request to erase data.

## What stays, and for how long

| Data | Live copy | Other copies |
|---|---|---|
| App, previews and execution role | Removed in minutes | None |
| App logs | Kept in CloudWatch for your app log retention, 90 days by default | None |
| Build logs, and the records of deployments, job runs and deploy tasks | Kept | Aurora backups, 7 days |
| Code | Removed in minutes | Old backup versions in S3, 30 days |
| Release bundles | Removed in minutes | Old versions in S3, 30 days |
| Database | Removed by `app2it db destroy` | Aurora backups, 7 days |
| Databases of its previews | Removed in minutes | Aurora backups, 7 days |
| Environment variables, job schedules and access | Removed in minutes | Aurora backups, 7 days |
| Name, dates, who deleted it and why | Kept | The audit log and its export |

S3 removes old versions within a day or so after the 30 days. The table doesn't cover snapshots you made, backups set up outside app2it, or folders from `app2it projects export`.

## See deleted projects

```bash
app2it admin projects --deleted
```

It shows who deleted each project and why, whether cleanup has finished, and the date by which its S3 copies are gone. The audit log has `project.delete` for the request and `project.removed` when cleanup finished.

If cleanup says `running` for more than about 15 minutes, look for `[teardown]` in the control plane's log. A build that is still running delays it, and so does a missing [AWS permission](aws-permissions.md). The project's name can't be used again until cleanup finishes.

## Read a deleted project's logs

- **App logs:** open the log group `/aws/lambda/web/<function prefix><project ID>` in CloudWatch, with your own AWS access. The project ID is
  in the list above, and has `-` instead of `_` in the group's name.
- **Build logs and run records:** they stay in app2it's own database. No command shows them yet.

Logs can hold personal data if an app printed it. app2it has no way to remove it, and app logs expire with your retention.
`app_log_retention_days = 0` keeps them forever.

## Remove the S3 copies now

The control plane can't remove old versions, so that someone who takes it over can't destroy your backups. A script does it with your own access:

```bash
APP2IT_ENV=prod scripts/purge-project.py prj_1a2b3c4d5e6f7a8b            # show what would go
APP2IT_ENV=prod scripts/purge-project.py prj_1a2b3c4d5e6f7a8b --confirm  # remove it for good
```

Take the ID from `app2it admin projects --deleted`. You need:

- `app2it` signed in as a platform admin;
- a checkout with your installation's Terraform settings, as for `scripts/configure.sh`;
- AWS credentials with `s3:ListBucketVersions` and `s3:DeleteObjectVersion` on the bundle, page and repository backup buckets. The restricted installer role doesn't have them.

**This can't be undone.** The script refuses a project that isn't deleted, or whose cleanup hasn't finished. app2it doesn't log it, so keep the output with your request; CloudTrail records it only if you log S3 data events.

**Aurora's backups can't be edited.** A deleted database leaves them after 7 days.

## People

Deleting a user turns the account off and keeps its name and email address. To remove those too, [erase the user](users.md#erasing-personal-data). No log is changed: the audit log names people by ID.
