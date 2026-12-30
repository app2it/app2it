# A small installation

**Status:** approved December 29, 2026, with the recommended options. The AWS tests passed, and the one
problem they found is fixed: see [Results](#results-of-the-aws-tests). It's built, and the demo
moved to it on December 29, 2026: see [Moving the demo](#moving-the-demo).

## Problem

The smallest app2it that runs today costs about $121 a month, even if nobody uses it. That is too much for one person
or a small team. The aim is about $40, with the same app2it.

| What the $121 pays for | A month |
|---|---:|
| Aurora, at its smallest, with storage and I/O | $46 |
| The server, a `t4g.medium`, and its 100 GB disk | $33 |
| The load balancer and its two addresses | $24 |
| The firewall in front of the API | $7 |
| Outbound internet: a small NAT server, its disk and address | $7 |
| Keys, secrets and DNS | $5 |

Apps themselves cost almost nothing here: Lambda charges only when they are used.

## Proposal

Three changes, each a setting, so that a small installation can grow into a standard one.

| Change | Instead of | Saves a month |
|---|---|---:|
| **Ordinary managed Postgres,** a `db.t4g.micro` with 20 GB on Amazon RDS, for $14 | Aurora | $32 |
| **CloudFront sends API, Git and console traffic straight to the server,** which stays private | The load balancer and its firewall | $31 |
| **A smaller server,** `t4g.small` with a 30 GB disk, for $15 | `t4g.medium` with 100 GB | $18 |

**That leaves about $41 a month,** before use, at AWS's prices of December 29, 2026.

## Decision 1: the database

| Option | Total a month | For | Against |
|---|---:|---|---|
| **A. Managed Postgres on RDS (recommended)** | **$41** | AWS does backups and patches. It restores to any second of the last 7 days. app2it's code already speaks plain Postgres | Doesn't grow by itself, and has 1 GB of memory |
| B. Postgres on app2it's own server | $27 | Cheapest | app2it must do backups, upgrades and recovery. One failed server takes everything down, and a build can starve the database |
| C. Aurora, as now | $73 | No change | Costs more than everything else in the small installation together, and app2it's regular checks never let it pause |

**A needs little code.** app2it creates ordinary Postgres databases and logins, and its tests already run on ordinary
Postgres. The work is in Terraform, the installer's permissions, `scripts/idle.sh`, and names such as
`AURORA_MASTER_SECRET_ARN`.

**The limit to know:** 1 GB of memory allows 78 connections, shared by every app and app2it. So each app may use 10
instead of 20, and app2it itself 20 instead of 40, of which it needs about 4.

## Decision 2: how traffic reaches the server

| Option | A month | For | Against |
|---|---:|---|---|
| **A. CloudFront to the private server (recommended)** | **$0** | No open ports and no public address. AWS renews the certificate | Git pushes through CloudFront are untested |
| B. A public address on the server, with its own certificate | $4 | Simple and common | The server is open to the internet, and app2it must renew certificates |
| C. The load balancer, as now | $24, and $7 for its firewall | No change | The second-largest cost |

CloudFront can reach a private server without a load balancer, and AWS doesn't charge for the connection itself. Its
limits look safe: request bodies up to 64 GB, and up to 120 seconds between pieces of a response.

**This gives up the API's rate limit,** which the firewall enforces: 2,000 requests in 5 minutes from one address. A
firewall on CloudFront is about $7 more a month. I recommend leaving it off by default in a small installation, with a
setting to turn it on.

## Decision 3: leaving AWS

**Using Postgres directly is easy. Leaving AWS isn't.** They are separate questions:

| Part | Today | Outside AWS | Size |
|---|---|---|---|
| Database | Aurora | Any Postgres | **Small.** The code already works with it |
| Code and bundles | S3 | A disk, or S3-compatible storage | Small. A local version exists for development |
| Encrypting secrets | KMS | A key file | Small. It exists for development, but a stolen disk would expose the secrets |
| Builds | CodeBuild | Containers on the server | None. It exists |
| Logs and usage figures | CloudWatch | app2it's own | Medium |
| Addresses and sign-in for apps | CloudFront | A web proxy, with the same sign-in checks | Large |
| **Running apps** | **Lambda** | **Containers that app2it starts, stops, limits and isolates** | **Large** |

About a tenth of app2it's Go code is in files that use AWS, but it does the central job. Lambda gives each app its own
small virtual machine, stops it when idle, and keeps old versions ready for a rollback. On one server, app2it would do
all of that itself, and apps would share the server's kernel. That is weaker isolation for code that an AI wrote.

| Option | For | Against |
|---|---|---|
| **A. Stay on AWS, with the small installation (recommended)** | Keeps isolation, rollback and previews. Far less work | About $41 a month |
| B. Also support one server anywhere, with containers | Likely the cheapest, and no AWS account needed | In effect a second product: two ways to run, secure and test every feature |

**The first two changes help either way,** because they remove the need for Aurora and the load balancer. So B can be
decided later without wasting this work.

## What stays the same

Builders see no difference: the same CLI, console, addresses, previews, rollbacks and sign-in. The audit log, its copy in
CloudWatch and the backups of code stay too. **No logs are deleted.**

## What a small installation gives up

- **Room to grow without a change.** Many busy database apps need a larger database, which means a few minutes offline.
- **A second place to run.** One database server and one app2it server. If app2it's server fails, apps without a database
  keep serving, but nobody can deploy or sign in until it's back. The standard installation has one of each too.
- **Rate limiting on the API,** unless the firewall is turned on.
- **Builds on the server.** It has 2 GB of memory, so builds must run in CodeBuild, which charges by the minute.

## Results of the AWS tests

Run December 29, 2026 with a temporary `t4g.small` server, a `db.t4g.micro` database and a CloudFront distribution. The
server ran a separate app2it, in development mode.

| Test | Result |
|---|---|
| app2it on ordinary Postgres 18.7 | **Passed,** with no code change, including a database for an app |
| The managed administrator password | **Passed.** It has the same form as Aurora's |
| Encryption | **Passed.** The certificate is checked, and unencrypted connections are refused |
| CloudFront reaching both of app2it's ports | **Passed,** with one private connection for each port |
| `git push` through CloudFront | **Passed,** small and 150 MB. The clone was identical |
| App sign-in traffic | **Passed.** Signatures stay valid, a forged one is replaced, and cookies and redirects arrive unchanged |
| The visitor's address | **Passed.** The audit log recorded it, not CloudFront's, and a forged one didn't change that |
| Long responses | **Passed.** 10 minutes with a message every 20 seconds, a first byte after 110 seconds, and a 1 GB download |
| Memory during live deploys | **Passed.** The demo's server used 438 MB at most, with two deploys at once in CodeBuild |
| Memory during a large push | **Failed,** and fixed since. See below |

**A large push can use up a small server's memory.** The Git server used about 820 MB for a 150 MB push, and it accepts
up to 512 MB. A 450 MB push made the test server stop answering, though the client was running there too. The Git library
is meant to write large files straight to disk, but its check for that never matches, so it keeps them in memory. This
affected every installation.

**Fixed.** The Git server now stores a push on disk and checks it before loading anything. It keeps packs with large files
as they arrive, asks Git for complete packs, and sends large files straight from disk. One file may have up to 100 MB.
Measured on a Mac with a 104 MB file, not yet on AWS:

| Step | Most memory before | After |
|---|---|---|
| First push | 491 MB | 122 MB |
| A push that changes the file | 713 MB | 222 MB |
| Clone | 993 MB | 223 MB |
| Deploy | 1,388 MB | 223 MB |

The steps ran one after the other on the same server, so memory that an earlier step kept counts in later ones. A client
that sends deltas against stored files anyway still needs several times the file's size. For that case the service is
capped at half of the server's memory, so it restarts instead of stopping the server.

**For the build:**

- **Let CloudFront in through its own security group,** `CloudFront-VPCOrigins-Service-SG`. AWS counts CloudFront's
  address list as so many rules that a group can't allow it for two ports.
- **Setting up takes time:** about 8 minutes for the private connections, then 3 for the distribution.

## Moving the demo

Done December 29, 2026, with an administrator's access. The demo was offline for about 4 minutes.

| Check | Result |
|---|---|
| Creating the database, server and CloudFront route with Terraform, beside the running demo | **Passed,** in 12 minutes |
| Copying app2it's own database | **Passed.** Every table, counter and the schema were identical, in 1 second for 10 MB |
| Repositories | **Passed.** The new server restored all four from their backups, at the same commits |
| Switching the address and removing the load balancer | **Passed.** Terraform then found nothing to change |
| A push, deploy, clone and scheduled job for an app with its own database | **Passed.** The app's connection was encrypted |
| The audit log | **Passed.** It carried on from event 291, with visitors' real addresses, and reached CloudWatch |
| App sign-in | **Passed.** A person signed in to an app, and the audit log recorded it |
| The restricted installer | **Partly tested.** With its new permissions it planned everything and changed one database setting. It hasn't created these resources |

**The order that worked:**

1. Release the old server and database from Terraform's records with `state rm`, which keeps them in AWS.
2. Apply only the database, server, CloudFront distribution and its two firewall rules. The new server refuses the old
   configuration, so app2it can't start on an empty database.
3. Stop app2it on the old server. Apply only the operator policy, then `apply -refresh-only`: without it, one output still
   describes the old database, and `configure.sh` stops.
4. Run `configure.sh --no-restart`, then `control-plane init-metadata` on the new server, and copy the database.
5. Install the release, test through CloudFront's own address, then apply the rest.

**Found, and fixed the same day:**

- AWS created the database with Postgres 18.3, its default for "18", though 18.7 was available. Terraform now asks for
  the newest minor version. When a newer one comes out, a plan shows it, and it's installed in the next maintenance
  window.
- Terraform finds this database by the ID AWS gave it, which AWS authorizes as a list. So the restricted installer can
  read the settings, not the data, of every RDS database in the region. Policy simulations hadn't shown this.

No app on the demo had its own database. One that did would need its data copied and a new deploy.

## Installing it from scratch

Tested December 30, 2026 with v0.3.1, twice, in an account that already had the AWS service roles. Each took about half
an hour, and both were removed afterwards.

- **As an administrator:** `scripts/install.sh` was interrupted and run again, and carried on. A static app went live in
  54 seconds and a Node app with a database in under a minute and a half. A push of 105 MB kept the Git server under
  201 MB of memory. After a restart of the server, the API was back in 24 seconds and apps never failed.
- **With the restricted installer:** AWS refused it once, at the NAT instance's launch, which happens in an earlier step
  than the guide described. It installed, connected Okta and upgraded the server. The guide is corrected.
- **A new address takes time.** For up to a minute or more, some CloudFront servers know a new app and others don't. The
  first deploy now waits for ten good answers in a row.

## Building it

1. ~~Run the tests above with temporary resources, and record the results here.~~ Done.
2. ~~Add the database option, its permissions and lower connection limits.~~ Done: `database_engine = "postgres"`.
3. ~~Fix the Git server's memory use.~~ Done.
4. ~~Add the CloudFront route, the smaller server and their permissions.~~ Done: `api_entry = "cloudfront"` and
   `control_plane_disk_gib`.
5. ~~Move the demo to it.~~ Done. The installer's grant covers one kind of database and one way in, so an administrator removes
   the old ones. Its database is copied over with `pg_dump`, and the old one is kept until the new one is trusted.
6. ~~Update the cost and installation guides for the rest.~~ Done.

**Size:** medium, in two pull requests: the database first, because it saves the most, then traffic and the server.

## Decisions made

1. **Database:** A, managed Postgres on RDS.
2. **Traffic:** A, CloudFront to the private server, with its firewall off by default.
3. **Leaving AWS:** A, not now.

## Sources

Read December 29, 2026: [CloudFront to private servers](https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/private-content-vpc-origins.html),
[CloudFront limits](https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/cloudfront-limits.html),
[CloudFront prices](https://aws.amazon.com/cloudfront/pricing/),
[RDS limits](https://docs.aws.amazon.com/AmazonRDS/latest/UserGuide/CHAP_Limits.html), and the AWS Price List API for EC2
and RDS. Options for running apps were compared in [hosting alternatives](../research/hosting-alternatives.md).
