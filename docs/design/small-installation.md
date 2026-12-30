# A small installation

**Status:** proposed December 29, 2026. Nothing is built.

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

**The limit to know:** 1 GB of memory allows about 100 connections, shared by every app and app2it. Each app may use up
to 20 today, so a small installation needs a lower limit for each app, such as 10.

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

## Before building: what must be tested on AWS

1. **`git push` through CloudFront,** including a large one. AWS's guide doesn't say whether it accepts a push sent in
   pieces.
2. **App sign-in.** Apps' own CloudFront address forwards it to the API, which would then be behind CloudFront too. The
   audit log must still record the visitor's address, not CloudFront's.
3. **Long responses:** database exports and live logs.
4. **app2it in 2 GB of memory,** measured during a deploy.
5. **RDS managing the administrator's password** for ordinary Postgres, in the same form as Aurora.

If the first or second fails, option B for traffic adds about $4 a month.

## Building it

1. Run the tests above with temporary resources, and record the results here.
2. Add the settings and the installer's permissions, with Terraform tests.
3. Move the demo to it. Its database is copied over with `pg_dump`, and the old one is kept until the new one is trusted.
4. Update the cost and installation guides.

**Size:** medium, in two pull requests: the database first, because it saves the most, then traffic and the server.

## Decisions needed

1. **Database:** A, managed Postgres on RDS.
2. **Traffic:** A, CloudFront to the private server, with its firewall off by default.
3. **Leaving AWS:** A, not now.

## Sources

Read December 29, 2026: [CloudFront to private servers](https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/private-content-vpc-origins.html),
[CloudFront limits](https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/cloudfront-limits.html),
[CloudFront prices](https://aws.amazon.com/cloudfront/pricing/),
[RDS limits](https://docs.aws.amazon.com/AmazonRDS/latest/UserGuide/CHAP_Limits.html), and the AWS Price List API for EC2
and RDS. Options for running apps were compared in [hosting alternatives](../research/hosting-alternatives.md).
