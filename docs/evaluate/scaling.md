---
title: How far it scales
description: How many apps and pages one installation can hold, which limit you reach first, and how to go past each one.
sidebar:
  order: 6
---

**The hard limits for one installation are about 10,000 apps, or about 80,000 [single pages](/docs/users/pages/).** AWS sets both, and nobody can raise them. Lower limits also apply at first, and an administrator can change those. To go past the hard limits, [run several installations](#several-installations).

These are ceilings, not promises. We've tested 1,000 pages, but not hundreds of apps.

An address costs very little. One wildcard domain, such as `*.apps.example.com`, covers every app and page, so a new one needs no DNS record, certificate or CloudFront distribution.

## What we've tested

| What | Tested |
|---|---|
| Pages | 1,000 on a [small installation](/docs/evaluate/cost/#keeping-it-down), with 200 people publishing at once and 200 opening pages at once. Nothing failed |
| Apps | A handful at a time |
| Installations | Two in one AWS account, each with its own domain |

Everything beyond that on this page is worked out from AWS's limits and app2it's code, not measured.

## Hard limits

No setting raises these, and AWS doesn't raise its own on request. The last two come from how app2it is built, so a later version could change them.

| Limit | Most you can have | Why | How to go past it |
|---|---|---|---|
| Apps in one AWS account | About 10,000 | Each app has its own AWS role, and AWS allows 10,000 in an account at most | Another installation in another AWS account. Or [let apps share one role](/docs/administrators/aws-permissions/), which isolates them less |
| Addresses in one installation | About 65,000 for apps, or 80,000 for private pages | One 5 MB CloudFront table holds them all | Another installation |
| Traffic to all apps in an AWS account and Region | Set by AWS, and different for each account. Ours allows 800 processors and 40,000 requests a second, and a new account may start lower | AWS marks both quotas as not adjustable in Service Quotas, where you can see yours | Another Region or AWS account, with its own installation. Pages don't count, because they come from S3 |
| Previews of one app | 8 at a time | AWS allows 10 endpoints for each app, and app2it uses two | Remove a preview you've finished with |
| Control-plane servers in one installation | One | app2it doesn't run on several servers | A larger server, or another installation |
| Size of one page | 10 MB | app2it's own limit, because larger files need changes to app2it | Publish it as an app |

**The total number of addresses** comes from the table that CloudFront reads to find what an address serves. AWS limits it to 5 MB, with one table for each installation. An app's address takes about 80 bytes, a private page's about 60 and a public page's about 40. Branch previews, and releases that wait to be promoted, take one each too.

**The control-plane server may slow down first.** We haven't measured where. Some of its screens and checks read the whole list of projects. With 1,000 pages the list took 0.6 seconds, and the server took 11 seconds to restart. Expect to need a larger server, and some changes to app2it, well before tens of thousands of projects.

## Limits you can raise

You meet these first. They're starting values, not ceilings.

| Limit | Starts at | How to raise it |
|---|---|---|
| Projects in an organization | 100 | A platform administrator [sets any number, or unlimited](/docs/administrators/access/) |
| Projects and pages one person may own | 10 projects and 100 pages | A platform administrator sets any number |
| AWS roles | 1,000 in an AWS account, shared with everything else in it | Ask in AWS Service Quotas. AWS approves up to 10,000 automatically |
| Database size and connections | Each app may open 20 connections, or 10 on a small installation | A larger database, or Aurora, which grows by itself. Pages don't have a database |
| Builds at once | [Four](/docs/administrators/builds-codebuild/). Others wait in line | The server accepts up to 10 as `BUILD_CONCURRENCY` in its configuration. There's no install setting for it yet |
| New addresses | About 165 a minute. Others wait in line. Updates to a page aren't limited this way | CloudFront accepts up to 50 changes in one call, which app2it doesn't use yet |

### An example

1,000 people with 10 private pages each and 300 apps between them would use about 12% of the address table and 300 of 1,000 roles. An administrator would raise the limit of 100 projects in an organization, and choose a database for the apps that need one. We've tested a tenth of that many pages.

## Several installations

You can run as many installations as you like, in one AWS account or many. Common ways to divide them are by department, by country, or by how sensitive the data is.

**Each one is separate:**

- its own domain, such as `apps.sales.example.com` and `apps.finance.example.com`
- its own server, database, encryption keys and audit log
- its own connection to your single sign-on, which can be the same identity provider
- its own administrators, organizations, limits and upgrades

**What to expect:**

- **It adds up every limit above that isn't shared.** Address tables, servers and databases are separate. Roles and Lambda's traffic limits are shared inside one AWS account, so use a second account to get past those.
- **Trouble stays in one place.** An outage or a mistake in one installation doesn't stop the others.
- **Nothing joins them.** There's no shared list of apps, and no way to move an app between them except by deploying it again. People sign in to each one separately, usually without typing a password again.
- **Each costs its own base price,** from about $41 a month for a [small one](/docs/evaluate/cost/#keeping-it-down).
- **AWS allows 5 networks (VPCs) in a Region by default,** and each installation uses one. AWS raises that on request.

## Other ways to make room

- **Use pages instead of apps** for reports, diagrams and slides. A page has no role, function, build or database.
- **Put related pages in one static app.** One app with 200 HTML files uses one address and one role. Everyone who can open the app can open all of its files.
- **Delete what nobody uses.** The [app inventory](/docs/administrators/app-inventory/) shows apps with few or no visitors. Deleting an app or page frees its address and role.
- **Move your busiest app out.** See [Moving an app off app2it](/docs/evaluate/graduating/).

## What could change later

A later version could raise some of these limits inside one installation. None of this is built or scheduled:

- **Several control-plane servers,** mostly so that sign-in and deploys keep working when one fails.
- **Apps in several AWS accounts,** behind one console and one sign-in. Each account has its own roles and traffic limits.
- **Addresses in several CloudFront tables.** CloudFront sends a request to the most specific domain that matches, so one installation could use more than one.
