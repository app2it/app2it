# Restore drill for the database

**Status:** steps written December 29, 2026. Not run yet.

## Problem

app2it relies on Aurora's backups: 7 days of history, restorable to any second. Nobody has restored one. Until someone
does, we don't know that it works, how long it takes, or what a restored database still needs before app2it can use it.

## What the drill proves

1. A restore goes back to the moment asked for, not just to the latest state.
2. Everything in it matches the original: app2it's own database, every app's database, and their logins.
3. How long it takes, from asking to a database that answers.

It **reads** the demo's database and restores into a **separate, temporary copy**. The only thing it writes to the
original is one test project's database, which it then deletes.

## Before starting

- **An administrator's AWS access.** The restricted installer role can't restore or delete databases, on purpose.
- **The copy's name is `app2it-demo-restore-drill`.** Every command that deletes names it in full. The original,
  `app2it-demo-aurora`, has deletion protection on, and the drill never turns that off.
- **Never start app2it against the copy.** The copy lists the same apps, so a second app2it would deploy, clean up and
  delete the real ones.

```bash
export AWS_REGION=us-east-1
SRC=app2it-demo-aurora; COPY=app2it-demo-restore-drill
APP2IT_ENV=demo scripts/idle.sh start
```

## 1. Make something to recover

Create a project, `restore-drill`, with a database. In that database, add a table `drill` with one row, `before`.

## 2. Record the original

On the server, stop app2it for a few minutes so that nothing changes. Live apps stay up.

```bash
systemctl stop app2it-control-plane
```

For each database, save a checksum of its contents and a row count for each table. Save the list of logins too, without
passwords. `pg_dump` adds a random line to each dump, so give it a fixed key:

```bash
pg_dump --restrict-key=drill "$DATABASE" | sha256sum
```

Checksums and counts leave the server. The contents never do.

## 3. Note the time, then do the damage

```bash
T=$(date -u +%Y-%m-%dT%H:%M:%SZ); sleep 60
```

Now play the accident: delete the row `before` and add a row `after`. Start app2it again.

## 4. Restore to just before the damage

Wait until AWS can restore to that time:

```bash
aws rds describe-db-clusters --db-cluster-identifier $SRC --query 'DBClusters[0].LatestRestorableTime'
```

Then restore. AWS uses default network and database settings unless told otherwise, so name them:

```bash
aws rds restore-db-cluster-to-point-in-time --db-cluster-identifier $COPY \
  --source-db-cluster-identifier $SRC --restore-to-time "$T" \
  --db-subnet-group-name app2it-demo-aurora --db-cluster-parameter-group-name app2it-demo-aurora18 \
  --vpc-security-group-ids "$DATABASE_SECURITY_GROUP" \
  --serverless-v2-scaling-configuration MinCapacity=0.5,MaxCapacity=2 \
  --tags Key=app2it-test,Value=restore-drill
```

This makes storage with no server to answer queries. Add one:

```bash
aws rds create-db-instance --db-instance-identifier $COPY-writer --db-cluster-identifier $COPY \
  --engine aurora-postgresql --db-instance-class db.serverless --no-publicly-accessible
aws rds wait db-instance-available --db-instance-identifier $COPY-writer
```

Record the time each step took.

## 5. Check the copy

From the server, connect to the copy's address with the **original** passwords:

| Check | Passes when |
|---|---|
| The accident is undone | `drill` has the row `before` and not `after` |
| Contents | Every database's checksum matches step 2, and so does each row count |
| Logins | The same list, and app2it's own login works |
| An app's login | The test project's own database address works, with only the host name changed |
| Administrator | The original's current administrator password works. AWS doesn't document this |
| Encryption | Storage is encrypted with the same key, and connections without TLS are refused |

app2it encrypts apps' settings before storing them, so matching contents mean that the same KMS key still opens them.

**If a checksum differs,** compare the row counts to find the table, and look for an app that wrote to its database
during step 2. Don't call it a pass until that is explained.

## 6. Clean up

```bash
aws rds delete-db-instance --db-instance-identifier app2it-demo-restore-drill-writer --skip-final-snapshot
aws rds delete-db-cluster --db-cluster-identifier app2it-demo-restore-drill --skip-final-snapshot --delete-automated-backups
```

Delete the `restore-drill` project and wait until its cleanup shows `done`. Check that no database or snapshot named
`app2it-demo-restore-drill` is left and that Terraform reports no changes. Then stop the demo.

## Time and cost

Allow about an hour. AWS gives no typical restore time, so measuring it is part of the drill. The copy costs about
$0.06 an hour at its minimum size and at most $0.24, plus a little for storage. The demo's normal running cost is extra.

## What it doesn't prove

- **Switching app2it over to a restored database.** A restore has a new address, and every app holds the old one in its
  settings. The likely way is to rename the original and give the copy its name, which AWS says changes the address to
  match. The administrator password's secret would also change, and Terraform would need to accept the new database. The
  drill compares the two addresses, to see whether a rename would be enough.
- **Restoring code.** Repositories are backed up separately, in S3.
- **Losing the AWS account, the region or the KMS key.** These backups live in the same account and region.

## Decision

| Option | For | Against |
|---|---|---|
| **A. Restore a copy and compare it (recommended)** | Proves the backups work, and leaves the original in place | The switch-over stays untested |
| B. Also switch the demo over to the copy, then back | Proves the whole recovery | Renames the real demo database, and is harder to undo if a step fails |

Do A first. Its results decide whether B is a rename or needs new code. Then write the operators' recovery guide from
what was tested.

## Sources

Read December 29, 2026: [point-in-time restore](https://docs.aws.amazon.com/AmazonRDS/latest/AuroraUserGuide/aurora-pitr.html),
[the restore API](https://docs.aws.amazon.com/AmazonRDS/latest/APIReference/API_RestoreDBClusterToPointInTime.html) and
[changing a cluster](https://docs.aws.amazon.com/AmazonRDS/latest/AuroraUserGuide/Aurora.Modifying.html).
