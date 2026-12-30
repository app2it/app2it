# Recovering a database

**Status:** plan written December 29, 2026. Nothing here has been run. The [restore drill](restore-drill.md), which it
builds on, passed.

## Problem

The drill showed that AWS can restore a copy of the database to an exact second. It didn't show how to put app2it, or one
app, back on the restored data. This plan covers both, with a way back from each step.

## Two different accidents

| | One app's data is wrong | The whole database is lost or damaged |
|---|---|---|
| Example | A bad release or a mistaken `DELETE` | The database was deleted, or app2it's own data is corrupt |
| What to do | Copy that app's database back | Put the installation on a restored database |
| Who is affected | That app only | Every app, and app2it |
| What goes back in time | That app's data | Everything, **including who has access** |

**The first is far more likely, so it comes first.** Never use the second to fix one app: it would undo every other app's
work since the accident.

## Plan A: one app

1. **Restore a temporary copy** to just before the accident, as in the drill.
2. **Save the app's database as it is now.** This is the way back.
3. **Load the app's database from the copy into the original,** using the app's own login, in one transaction. If any
   part fails, nothing changes.
4. **Check the app.** If its tables have changed since, roll the app back to a release from that time.
5. **Delete the temporary copy.** Keep the file from step 2 until the app's owner agrees.

```bash
pg_dump "$COPY_OF_APP_DATABASE" --clean --if-exists --no-owner --no-privileges > then.sql
pg_dump "$APP_DATABASE" --clean --if-exists --no-owner --no-privileges > now.sql
psql "$APP_DATABASE" --single-transaction -v ON_ERROR_STOP=1 -f then.sql
```

- **Everything the app saved after the chosen time is lost,** unless the owner merges it back from `now.sql`.
- **The app waits while the load runs,** because its tables are locked. Requests may fail if that takes long.
- **Tables added since the accident stay.** The load replaces only what existed at the time.
- **To take back a few rows,** don't load anything: read them from the copy and add them by hand.

**To undo:** load `now.sql` the same way.

## Plan B: the whole installation

Every app has the database's address in its settings. The drill showed that a copy's address differs only in the name, so
a restored database **with the original's name** should get the original's address, and no app needs a new deploy.

| Option | For | Against |
|---|---|---|
| **1. Rename the damaged database, then restore under the original name (recommended)** | One rename. The new database has the right name from the start | Apps have no database while AWS restores, about 10 minutes for a small one |
| 2. Restore under a temporary name, check it, then swap the names | You can check it before switching | Renames two databases. AWS says to stop and start one after a rename, to update its TLS address |
| 3. Keep the new address, and change every app's settings | No renames | Every app must be deployed again, and app2it has no command to change them all |

### Steps

Needs an administrator's AWS access: the restricted installer role can't rename or restore a database.

1. **Save the evidence.** List the audit events recorded since the chosen time from the copy in CloudWatch, which a
   restore doesn't touch. Step 8 needs them.
2. **Stop app2it** on the server: `app2it-control-plane` and `app2it-git-server`.
3. **Check that AWS can restore to the chosen time.** Turn nothing off before this.
4. **Rename the damaged database** and its server, adding `-old`. **Then stop it.** Renaming alone isn't enough: an app
   with an open or remembered connection could go on writing to the old one.
5. **Restore under the original name,** with the same network, database settings, capacity, tags and deletion protection.
   Create its server under the original's name too.
6. **Turn on the managed administrator password.** AWS makes a new secret for it, so app2it must be told:
   - Plan with Terraform. It should change only the server's permission to read the secret. **Stop if it wants to
     replace or delete a database.**
   - Apply it, then run `scripts/configure.sh --no-restart`.
7. **Start app2it.** Check its health, the audit log's hash chain and an app that uses a database.
8. **Repeat the security changes made since the chosen time,** at once. See below.

If the original is gone altogether, skip the rename and restore from its last backup or snapshot.

**To undo,** before anyone uses the new database: stop app2it, rename the new database, start the old one, give it back
its name, and repeat step 6. AWS says that a renamed database must be stopped and started to update its TLS address.
Anything written to the new database is left behind there.

### What goes back in time

app2it's own records return to the chosen time, while AWS, the code and the apps don't.

| Changed since then | After the recovery | What to do |
|---|---|---|
| **Tokens revoked, users disabled or deleted, access removed** | **They work again** | Repeat each one at once |
| **Users erased** | **Their name and email address are back** | Erase them again |
| Apps created | app2it doesn't know them, and removes their addresses | Create them again and push the code |
| Projects deleted | They are listed again, with nothing behind them | Delete them again |
| Deploys | The newest version keeps running, but app2it shows an older one | Deploy again |
| Settings | The old values are used at the next deploy | Set them again before deploying |
| Audit log | Event numbers since then are used a second time | Keep the CloudWatch copy, which has both sets. **Nothing is deleted from it** |

Identity providers that use SCIM may not resend old changes, so don't rely on them for the first row.

## What I couldn't confirm

The tests must answer these:

- Whether a restored database with a reused name gets exactly the old address, and how long apps take to find it. AWS
  gives about 10 minutes for a renamed *server*, and no figure for this case.
- Whether Terraform accepts the new database as the one it created.
- Whether app2it's administrator password changes at once when AWS starts to manage it. AWS's guide doesn't say.
- Whether `--clean` works with an app's own login, which owns its database but isn't an administrator.

## Does app2it need new code?

**Not to recover.** After the tests, two small additions may be worth it:

- a script for plan A, so that nobody types those commands under pressure;
- a command that lists the security changes since a time, for step 8.

## Testing

1. **Plan A on the demo,** with a temporary project: damage its data, restore it, undo that, and check that no other
   database changed.
2. **Plan B on the demo,** only if A passes. Before the chosen time, create a test user and a token. After it, revoke the
   token and delete the user. Confirm that both come back, and that repeating the changes removes them.

Plan B leaves the demo on the new database and keeps the old one, stopped. Deleting the old one is a separate decision.
AWS starts a stopped database again after 7 days, and it then costs about $1.44 a day.

**Time and cost:** about two hours, and less than $1 on top of the demo's normal running cost.

## Decisions needed

1. **One app:** plan A, copying only that app's database back.
2. **Everything:** plan B, option 1, restoring under the original name.

## Sources

Read December 29, 2026: [changing a cluster](https://docs.aws.amazon.com/AmazonRDS/latest/AuroraUserGuide/Aurora.Modifying.html),
[renaming a server](https://docs.aws.amazon.com/AmazonRDS/latest/UserGuide/USER_RenameInstance.html),
[stopping a cluster](https://docs.aws.amazon.com/AmazonRDS/latest/AuroraUserGuide/aurora-cluster-stop-start.html),
[managed passwords](https://docs.aws.amazon.com/AmazonRDS/latest/AuroraUserGuide/rds-secrets-manager.html) and
[Terraform's cluster resource](https://github.com/hashicorp/terraform-provider-aws/blob/main/website/docs/r/rds_cluster.html.markdown).
