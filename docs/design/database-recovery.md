# Recovering a database

**Status:** plan A passed on the demo on December 29, 2026, first by hand and then with its script. Plan B passed there the same
day. See the results of [plan A](#results-of-plan-a) and [plan B](#results-of-plan-b). Both build on the [restore drill](restore-drill.md).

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
2. **Rehearse.** This compares the rows now and then, and changes nothing in the app's database.
3. **Recover,** by adding `--confirm` and the database's name.
4. **Check the app.** If its tables have changed since, roll the app back to a release from that time.
5. **Delete the temporary copy.** Keep the folder until the app's owner agrees, then delete it: it holds real data.

Run the script on the server, which can reach the database. `url` is a private file with the app's `DATABASE_URL`, from
`app2it db info --url`. `rds.pem` is
[Amazon's certificate bundle](https://truststore.pki.rds.amazonaws.com/global/global-bundle.pem).

```bash
python3 recover-app-database.py recover --url-file url --ca-file rds.pem --copy-host <copy's address> --dir my-app
python3 recover-app-database.py recover --url-file url --ca-file rds.pem --copy-host <copy's address> --dir my-app \
  --confirm <database name>
```

**To undo:**

```bash
python3 recover-app-database.py undo --url-file url --ca-file rds.pem --dir my-app --confirm <database name>
```

What the [script](../../scripts/recover-app-database.py) does:

- **It tries both loads on the copy first,** the recovery and its undo, and rolls them back. If either fails, it stops
  before changing the app.
- **It replaces the data in one transaction.** If any part fails, nothing changes.
- **It loses no writes.** The app's writes wait while the script saves the data and replaces it. Everything saved after
  the chosen time leaves the database and stays in `before.dump`, for the owner to merge back.
- **Requests may fail** if the load takes long, because the app waits for it.
- **To take back a few rows,** don't recover: read them from the copy and add them by hand.

### Results of plan A

The test app's database had 26,000 rows, with links between tables, a view, a function, a custom type and a second schema.
The damage changed totals, deleted rows, dropped the view, and added a column and a table.

| Check | Result |
|---|---|
| The copy matched the data from before the damage | **Passed** |
| Recovering | **Passed.** Identical to the data from before the damage, in 0.3 seconds |
| Undoing | **Passed.** Identical to the damaged data |
| A load that fails near the end | **Passed.** Nothing changed |
| Reading during the loads | **Passed.** No errors; some reads waited, and each saw either all the old data or all the new |

- **The first version of this plan was wrong.** It used `pg_dump --clean`, which recovered the data but **couldn't undo
  it**: Postgres won't drop a table that something outside the file depends on. It also left tables added since the
  accident. The app's database has to be emptied first.
- **"Identical" leaves out counters** for new row IDs, which can skip ahead after a restore.
- **AWS took 11 minutes** to make the temporary copy, and it is most of the time that a recovery takes.
- **Not checked by hand:** that no other database changed, a large database, writes during the load, extensions, and
  a real app deployed on it.

**The script's tests** run on two local Postgres servers and add another app's database, which didn't change, an
extension, large objects, writes throughout the recovery, and failures at each step. They found another mistake in the
steps used on the demo: **for an app with large objects, `pg_dump` writes its own `COMMIT`,** which ends the transaction
early, so a failure after it would have left the app half recovered. The script removes it, and its rehearsal checks that
nothing ends the transaction.

**The script on Aurora,** with 670,000 rows, an extension and large objects:

| Check | Result |
|---|---|
| Refusing the original's address as the copy | **Passed** |
| Rehearsing | **Passed.** 10 seconds; neither database changed |
| Recovering | **Passed.** 13 seconds; identical to the data from before the damage |
| Undoing | **Passed.** 4 seconds; identical to the damaged data, and a row added after the recovery was saved |
| Reading throughout the recovery | **Passed.** No errors; the slowest read took 1.7 seconds |

AWS took 11 minutes to make the copy. Still not tested: a database of many gigabytes, and a real app deployed on it.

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

1. **List the security changes made since the chosen time,** and keep the list for step 8. It comes from the audit log's
   copy in CloudWatch, which a restore doesn't touch:

   ```bash
   APP2IT_ENV=prod scripts/security-changes.py --since 2026-12-30T09:15:00Z
   ```
2. **Stop app2it** on the server: `app2it-control-plane` and `app2it-git-server`.
3. **Check that AWS can restore to the chosen time.** Turn nothing off before this.
4. **Rename the damaged database** and its server, adding `-old`.
5. **Restore under the original name,** with the same network, database settings, capacity, tags and deletion protection.
   Create its server under the original's name too.
   - **Stop the old database as soon as the new one's data is ready,** which AWS shows as `available`. Renaming alone
     isn't enough: an app with an open connection could go on writing to the old one. Stopping it before the restore
     hasn't been tested.
6. **Turn on the managed administrator password.** AWS makes a new secret for it, so app2it must be told:
   - Plan with Terraform. It should change only the server's permission to read the secret. **Stop if it wants to
     replace or delete a database.**
   - Apply it, then run `scripts/configure.sh`. This also starts app2it. Starting the services by hand isn't enough,
     because they would still use the old secret.
7. **Check app2it's health,** the audit log's hash chain and an app that uses a database.
8. **Repeat the security changes,** at once. The list from step 1 has a command for each. Make it again first, with
   `--until` set to when you stopped app2it, to catch any made in between. See below.

If the original is gone altogether, skip the rename and restore from its last backup or snapshot.

**To undo,** before anyone uses the new database: stop app2it, rename the new database, start the old one, give it back
its name, and repeat step 6. AWS says that a renamed database must be stopped and started to update its TLS address.
Anything written to the new database is left behind there.

### Results of plan B

| Check | Result |
|---|---|
| The restored database gets the original's address | **Passed.** Exactly the same |
| Terraform accepts it as its own | **Passed.** It changed the permission to read the secret and one failover setting, and replaced nothing. Afterwards it reported no changes |
| app2it starts on it | **Passed.** The audit log was intact, up to the chosen second |
| A revoked token and a deleted user come back | **They did.** Both worked again, as the plan warns |
| The list of security changes | **Passed.** It named exactly those two, from the real CloudWatch log |
| Repeating the list | **Passed.** Both were refused again |
| Reused event numbers | **Passed.** CloudWatch kept both sets, and the script warned about them |

**app2it was down for about 17 minutes,** of which AWS's restore took 10. The managed password was ready about a minute
after the new server. An app without a database would have kept running.

**Two steps in the first version were wrong,** and are corrected above: how to give app2it the new secret, and when the old
database was stopped.

**Not tested:** an app with a database finding the new one, because the demo has none. Also a large database, a database
that is really damaged or gone, and undoing plan B.

### What goes back in time

app2it's own records return to the chosen time, while AWS, the code and the apps don't.

| Changed since then | After the recovery | What to do |
|---|---|---|
| **Tokens revoked, users disabled or deleted, apps disabled, access removed** | **They work again** | Repeat each one at once |
| **Users erased** | **Their name and email address are back** | Erase them again |
| Apps created | app2it doesn't know them, and removes their addresses | Create them again and push the code |
| Projects deleted | They are listed again, with nothing behind them | Delete them again |
| Deploys | The newest version keeps running, but app2it shows an older one | Deploy again |
| Settings | The old values are used at the next deploy | Set them again before deploying |
| Audit log | Event numbers since then are used a second time | Keep the CloudWatch copy, which has both sets. **Nothing is deleted from it** |

Identity providers that use SCIM may not resend old changes, so don't rely on them for the first row.

## What I couldn't confirm

How long an app with a database takes to reconnect to the new one. The address stays the same, but what it points to
changes. AWS gives about 10 minutes for a renamed *server*, and no figure for this case.

## Does app2it need new code?

**No.** Two scripts help:

- [`recover-app-database.py`](../../scripts/recover-app-database.py) does plan A.
- [`security-changes.py`](../../scripts/security-changes.py) makes plan B's list. It only reads: it never runs the
  commands it prints, and never changes a log. It keeps the last change to each thing, leaves out people and tokens that
  the restore removed anyway, and warns if events are missing. Plan B's test used it on a real CloudWatch log.

## Testing

1. **Plan A on the demo:** done, by hand and with the script.
2. **Plan B on the demo:** done, with a test user and token.

The demo now runs on the new database, and the old one is kept, stopped. Deleting the old one is a separate decision.
AWS starts a stopped database again after 7 days, and it then costs about $1.44 a day.

## Decisions made

1. **One app:** plan A, copying only that app's database back.
2. **Everything:** plan B, option 1, restoring under the original name.

## Sources

Read December 29, 2026: [changing a cluster](https://docs.aws.amazon.com/AmazonRDS/latest/AuroraUserGuide/Aurora.Modifying.html),
[renaming a server](https://docs.aws.amazon.com/AmazonRDS/latest/UserGuide/USER_RenameInstance.html),
[stopping a cluster](https://docs.aws.amazon.com/AmazonRDS/latest/AuroraUserGuide/aurora-cluster-stop-start.html),
[managed passwords](https://docs.aws.amazon.com/AmazonRDS/latest/AuroraUserGuide/rds-secrets-manager.html) and
[Terraform's cluster resource](https://github.com/hashicorp/terraform-provider-aws/blob/main/website/docs/r/rds_cluster.html.markdown).
