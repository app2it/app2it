---
title: Usage analytics
description: Where usage figures come from, and the permission they need.
sidebar:
  order: 11
---

Each project's **Usage** tab shows the app's requests, errors, people, deploy
activity and an estimated compute cost over 24 hours, 7 days or 30 days
.

## Permissions

The control plane reads Lambda Web Functions metrics with
`cloudwatch:GetMetricData`. AWS doesn't support resource-level permissions for
it, so the grant covers every metric in the account. It is read-only. It's
part of the control plane's Terraform policy (`ReadApplicationMetrics`) and is
applied once per installation, not per app.

If the installation supplies a platform permissions boundary
(`platform_permissions_boundary_arn`) or a customer-managed operator policy
(`create_operator_policy = false`), that policy must also allow
`cloudwatch:GetMetricData`. Otherwise the Usage tab shows a traffic error.

## Where the numbers come from

| Figure | Source |
|---|---|
| Requests, 5xx/4xx, CPU time, data served | CloudWatch `AWS/Lambda/Web`, read when someone opens the tab and cached for 5 minutes |
| People | app2it's own record of who signed in to a protected app, per UTC day. Kept 35 days; counting starts when this feature is installed |
| Deployments | app2it's deployment records |

There is no response-time figure, because Lambda Web Functions publish no
latency metric.

## Cost estimate

Only project owners, organization owners and platform admins see the
estimate. The formula is:

- requests × price per million;
- plus CPU seconds × price per vCPU-second;
- plus peak memory (GB) × active seconds × price per GB-second.

It excludes data transfer, the free tier, the database and shared platform
costs.

The default prices come from the AWS Lambda pricing page (Lambda Web
Functions, US East, Arm, as of November 3, 2026). Override them for your
region or contract:

```bash
app2it admin usage-prices
app2it admin usage-prices --set requests_per_million=0.30 --set source="AWS contract" --set as_of=2026-12-01
app2it admin usage-prices --reset
```

Changes are audited. Cached reports pick up new prices within 5 minutes.

## Across the installation

Platform admins open **Administration → Usage** for every project in the
installation: totals, a requests trend, a needs-attention list, a sortable
project table and a by-organization breakdown. The report is cached for 1
minute and is built from the per-project reports (at most 8 at once), so it
shares their 5-minute caches and adds no new AWS calls beyond them. Because the overview is cached for 1 minute
on top of the 5-minute project reports, a price change can take about 6
minutes to show there. On installations without metrics, every live project is
listed under Needs attention as "This installation does not read app metrics".
