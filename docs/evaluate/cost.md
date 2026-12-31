---
title: Cost
description: What app2it costs to run in your AWS account, line by line. The base platform, what grows with use, worked examples, what drives the bill, and how to keep it down.
sidebar:
  order: 3
---

There are no per-user fees. app2it's software will be free under Apache-2.0, and you pay AWS directly for what runs in your account. The base platform costs as little as about **$7.00 a day, or about $213 a month**, before your apps and traffic.

All prices on this page are AWS list prices in `us-east-1`, checked on November 7, 2026, mostly through the AWS Price List API. They're estimates, not a quote or a billing forecast. Your Region, discounts and usage will change them.

## The base platform

These run around the clock, whether or not anyone uses an app.

| AWS resource | What it's for | List price | Per day | Per month |
|---|---|---|---:|---:|
| EC2 `m7g.large`, one instance | The control-plane host | $0.0816 an hour | $1.96 | $59.57 |
| EBS gp3, 100 GB | The host's disk, including Git repositories | $0.08 per GB a month | $0.26 | $8.00 |
| Aurora Serverless v2 PostgreSQL, 0.5 ACU | Platform data and app databases, at minimum capacity | $0.12 per ACU an hour | $1.44 | $43.80 |
| NAT gateway, one | Outbound access for builds and identity provider calls | $0.045 an hour | $1.08 | $32.85 |
| Interface VPC endpoint, three Availability Zones | Private access to Secrets Manager | $0.01 per zone an hour | $0.72 | $21.90 |
| Application Load Balancer, one | The way in to the API, Git and console | $0.0225 an hour | $0.54 | $16.43 |
| Public IPv4 addresses, three | Two for the load balancer, one for the NAT gateway | $0.005 per address an hour | $0.36 | $10.95 |
| AWS WAF for the API, two rules | Rate limits and IP reputation | $7 a month | $0.23 | $7.00 |
| AWS WAF for apps, three rules | Rate limits, IP reputation and known exploits | $8 a month | $0.26 | $8.00 |
| KMS, three keys | Encrypting secrets, apps' settings and platform data | $1 per key a month | $0.10 | $3.00 |
| Secrets Manager, three secrets | Host settings, the log token and the database login | $0.40 per secret a month | $0.04 | $1.20 |
| **Total** | | | **$7.00** | **about $213** |

Hourly prices use 730 hours a month. Monthly prices are converted at 30.4 days a month. The WAF, KMS and Secrets Manager rates come from AWS's published prices, because the Price List query didn't return them.

AWS [changes WAF's prices](https://aws.amazon.com/waf/pricing/) on February 1, 2027 (checked December 29, 2026). Each of the two firewalls then costs about $7.30 a month, however many rules it has. A KMS key costs $1 more a month after each of its first two yearly rotations.

## What grows with use

| What | Grows with | List price |
|---|---|---|
| Lambda Web Functions | Requests, active CPU time, and memory while an app's environment exists | See [AWS Lambda pricing](https://aws.amazon.com/lambda/pricing/). We haven't confirmed Web Functions' rates from AWS directly |
| Aurora capacity above the minimum | Database load across all projects | $0.12 per ACU an hour |
| Aurora storage | The size of the platform and app databases | $0.10 per GB a month |
| Aurora I/O | Database reads and writes | $0.20 per million requests |
| Aurora backups | Backup storage beyond the free allowance | $0.021 per GB a month |
| CloudFront requests | Visits to apps | $0.01 per 10,000 HTTPS requests in the US |
| Firewall requests | Visits to apps, and API calls | $0.60 per million requests |
| CloudFront data transfer | Data sent to visitors | See [CloudFront pricing](https://aws.amazon.com/cloudfront/pricing/) |
| Load balancer capacity | API, Git and console traffic | $0.008 per capacity unit an hour |
| NAT gateway data | Packages downloaded by builds, and other outbound traffic | $0.045 per GB |
| CloudWatch Logs ingestion | Log volume from apps, builds and the audit export | $0.50 per GB |
| CloudWatch Logs storage | Logs kept | $0.03 per GB a month |
| S3 storage | Bundles, single pages and repository backups | $0.023 per GB a month |

## Optional features

| Feature | What it adds | List price |
|---|---|---|
| CodeBuild builds (on in new installations) | One MicroVM per build, billed for at least a minute | About $0.0025 a minute, up to about $0.01 at its peak size |
| Disposable EC2 builds | One `m7g.large` instance per build, for the build's length, plus its disk | $0.0816 an hour, about $0.0014 per build-minute |
| The filtering build proxy | One `t4g.small` instance, running all the time | $0.0168 an hour, about $0.40 a day |
| Per-project runtime roles | IAM roles | No charge |

## The ceiling to plan for

Aurora is the part that can grow fastest. It scales between 0.5 and 16 ACUs by default, so a busy database could cost up to **$1.92 an hour**, about $46 a day, plus storage and I/O. Set `database_max_capacity` lower to cap it, at the cost of slower queries under load.

## Worked examples

Each example adds to the base platform, and states its assumptions.

| Example | Assumptions | Added cost |
|---|---|---|
| No apps yet | The platform running, nobody using it | Nothing; $7.00 a day in total |
| One quiet test app | A small app with about 5,000 requests in 30 days, measured on our own development install | About $0.92 for those 30 days, in app2it's usage estimate |
| Logs | Apps and builds write 1 GB of logs a day, kept for a month | About $0.50 a day to ingest, plus about $0.90 a month to store |
| A growing database | 20 GB of app data | About $2 a month in storage |
| Busy databases | Load keeps Aurora at 2 ACUs during an 8-hour workday | About $1.44 a day more than the minimum |
| Builds on CodeBuild | 50 builds a day, about 2 minutes each | About $0.25 to $1 a day |
| Builds on EC2 | 50 builds a day, about 2 minutes each | About $0.14 a day, plus disk |

App2it's usage estimate uses default compute prices that admins can override, so treat the test-app figure as an estimate, not an invoice.

## What drives the bill

- **The base platform,** which runs whether or not apps are used.
- **Database load,** because Aurora scales up under queries and stays shared by every project.
- **Log volume,** at $0.50 per GB ingested. A chatty app can cost more in logs than in compute.
- **How long logs are kept.** App logs are kept for 90 days by default, and longer retention costs more to store.
- **Apps kept busy all day,** because an environment exists, and is billed for memory, while it's serving traffic.
- **Build traffic** through the NAT gateway, if builds run on the host, and CodeBuild or EC2 build time if they don't.

## Keeping it down

| Lever | Setting | Trade-off |
|---|---|---|
| Cap database capacity | `database_max_capacity` | Slower queries under heavy load |
| Use one small Postgres instance | `database_engine = "postgres"`, before the first apply | About $14 a month instead of about $46: a `db.t4g.micro` at $0.016 an hour and 20 GB at $0.115 per GB. It has 1 GB of memory, doesn't scale by itself, and allows each app 10 connections instead of 20 |
| Reach the server through CloudFront | `api_entry = "cloudfront"`, before the first apply | Saves about $24 a month for the load balancer and its two addresses, and about $7 for the API's firewall. The API then has no rate limit unless you set `api_firewall = true` |
| Use a fixed database instance | `database_instance_class`, such as a small `db.t4g` class | Cheaper for small, steady load; doesn't scale down to 0.5 ACU |
| Use a smaller host | `control_plane_instance_type`, such as `t4g.medium` (4 GiB), with `build_memory = "2G"` | Slower builds, and a build that needs more than 2 GiB fails. The host is burstable, so long busy periods slow down |
| Use a smaller disk | `control_plane_disk_gib`, 30 or more, before the first apply | $0.08 per GB a month. It holds the Git repositories, and can grow but never shrink |
| Use a NAT instance | `database_nat_instance_type = "t4g.nano"`, with a `nat` profile in the installer's `compute_profiles` | About $6 a month instead of about $37 for the NAT gateway and its address. One small instance carries all outbound traffic and doesn't recover by itself: if it stops, builds, sign-in and app calls to public services fail until it's started again |
| Drop the Secrets Manager endpoint | `enable_secrets_endpoint = false` (needs NAT) | Saves about $22 a month. The host reaches Secrets Manager over its public endpoint through NAT, still over TLS and still checked by IAM |
| Turn off the apps' firewall | `app_firewall = false` | Saves about $8 a month. Nothing then limits floods or blocks known exploits before they reach apps |
| Run builds in containers | `enable_codebuild_builds = false` | Builds share the host. See [isolation](/docs/security/isolation/) |
| Limit projects and builds | Organization and platform quotas | Builders may need to ask for more |
| Shorten log retention | `app_log_retention_days` for app logs, 90 days by default; `audit_log_retention_days` for the audit export, 400 days by default | Less history for investigations. Keep the audit export as long as your policy requires |
| Stop the installation between uses | `scripts/idle.sh stop`, then `start` (an administrator's profile) | Apps and the API are down while stopped. Saves the host and database compute; the load balancer, NAT gateway, endpoints and storage still cost money. AWS restarts a stopped database after 7 days |
| Rely on idle apps stopping | Built in: environments stop after about 5 minutes without traffic | The next visitor waits for a cold start |

Previews and the private next host cost nothing while nobody opens them.

## Seeing what you're spending

- **Each project's Usage tab** shows requests, errors, people, deploys and an estimated compute cost over 24 hours, 7 days or 30 days. Admins see the same across the platform.
- **AWS Cost Explorer** gives your real bill. Every resource the installer creates is tagged with `app2it:installation`, and each app's function is tagged with `app2it:project`. Activate those as cost allocation tags to see cost by install, and by app where AWS supports tag-based cost allocation for that service.
- **AWS Budgets** can alert you when spending passes a threshold. app2it doesn't send cost alerts itself.

## What you don't pay

- **No per-user fees.** Adding people to an app costs nothing extra from us.
- **No license fee.** The software is free and open source under Apache-2.0.
- **No separate Git host.** It has built-in Git, and works with GitHub if you have it.

## What this page doesn't count

- Your team's time to run the platform. See [Running it](/docs/evaluate/operating/).
- Your domain, and Route 53 hosted zones and queries.
- Data transfer between Regions or accounts, if you set that up.
- Support, which isn't offered today. Any future support plan would be based on usage, not users.

## Compared with other approaches

This compares approaches, not products, for one example organization. Where we name a product's
price, it's to show the shape of its pricing. Prices change often, so check the linked page before
relying on any figure.

**The example:** 10 people build apps with AI agents, 15 internal apps are live, and 200 staff use
them, each app having 10 to 100 users. Every app needs company sign-in and some need a database.

| Approach | How it's priced | The example, per month | What you get |
|---|---|---|---|
| **app2it** in your AWS account | AWS usage. No per-user or per-app fee | About **$235 to $270**: the $213 base, about $1 per quiet app, plus logs and database storage | Your account, your single sign-on, one inventory. Your team runs it |
| **Per-seat app builders** (low-code tools for internal apps) | Per builder and per end user | **About $1,100 to $3,500** at [Retool](https://retool.com/pricing)'s Team and Business list prices of $10 and $50 per builder plus $5 and $15 per internal user, billed annually | A hosted visual builder. Apps are built in its editor rather than as code your agent writes |
| **Per-seat hosting platforms** (frontend and serverless hosts) | Per deploying member, plus usage | **From about $200** at [Vercel](https://vercel.com/pricing) Pro's $20 per deploying seat; viewers are free | Hosted for you. Company sign-in for every app, databases and private networking may need add-ons or a higher plan |
| **Per-app hosting** (a small always-on server per app) | Per service, plus a workspace plan | **From about $130** at [Render](https://render.com/pricing)'s $7 Starter instance for each of 15 apps plus a $25 workspace plan, before databases | Hosted for you. Each app's sign-in, database and access are set up separately |

What this shows:

- **Per-user pricing is what grows.** At 200 users, per-seat app builders cost several times more than
  app2it, and the gap widens with every person added. app2it's bill doesn't change when people are added.
- **app2it isn't always the cheapest.** With a few apps and few builders, a per-app or per-seat host can
  cost less, because app2it's base platform runs around the clock. The base is roughly the price of
  15 to 30 small always-on servers.
- **The costs that matter most aren't on the bill:** sign-in and access done once for every app, data
  staying in your account, and one view of every app. Your team's time to run app2it is real too. See
  [Running it](operating.md).

**How we got these figures:** app2it's come from this page. The others come from published list
prices, checked on November 15, 2026 through third-party price summaries, because the vendors' pages
weren't read directly. They're list prices before discounts, taxes and usage, and the plans may have
changed since. We don't quote a savings figure, because it depends on your apps, users and current
contracts.
