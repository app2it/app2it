---
title: Usage
description: Requests, errors, people, deploys and estimated cost for an app.
sidebar:
  order: 10
---

Each project's **Usage** tab shows how the deployed app is used, over the
last 24 hours, 7 days or 30 days.

| Figure | Meaning |
|---|---|
| Requests | Requests the live app served. Requests to a release waiting for promotion are shown separately. |
| Error rate (5xx) | Server errors as a share of requests. 4xx responses (for example not found) are charted separately and not counted as errors. |
| People | Distinct people who signed in with app2it, for apps with app2it sign-in on (or with sign-ins earlier in the period). Counted per UTC day, so the 24-hour view covers today and yesterday; names are never shown. |
| Finished deployments | Deployments that finished in the period (succeeded or failed), how many failed, and the median build time of successful ones. The chart counts every deployment started. |
| Estimated cost | Shown to project owners, organization owners and platform admins. An estimate from AWS list prices for requests, CPU and memory; it excludes data transfer, the free tier, the database and shared platform costs. |

Traffic appears once the project has a live deployment. Figures update within
5 minutes. Response time isn't shown: Lambda Web Functions don't publish it.

## Across an organization

Organization owners see their organization's projects on **Usage & limits**,
above the limits. The figures are the same as on each project's Usage tab,
added up across the organization, except People, which counts each person
once across all its apps. Platform admins can open this page too. A needs-attention list flags projects with a
5xx error rate over 5% (with at least 20 requests), a failed deployment, no
traffic in the period, or traffic that could not be read. A sortable table
lists every project.
