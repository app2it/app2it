# Phase 6 Design: Routing `*.appit.dev` and Custom Domains to Web Functions

> **Status: proposed, as of October 13, 2026.** This replaces the routing strategy in `IMPLEMENTATION_PLAN.md` (Subsystem 5), which predates Lambda Web Functions. Option A needs a prototype before it's adopted. Background: [`docs/research/lambda-web-functions.md`](../research/lambda-web-functions.md).

## Problem

Every project should be reachable at `https://<slug>.appit.dev`, and optionally at customer domains (`www.customer.com`). With Web Functions:

* **Each project's `production` endpoint has its own AWS domain**, `<id>.<shard>.lambda-web.<region>.on.aws`, with a certificate for `*.on.aws`.
* **Endpoints have no custom-domain feature** that I found, so a front door is needed.
* **The recommended front door is CloudFront** with an `IamAuth` endpoint and origin access control (OAC) of type `lambda`, so only the distribution can invoke the endpoint.

The original plan assumed one wildcard CloudFront distribution and a CloudFront Function that "rewrites the request origin" from the `Host` header. The open question is whether that still works when each project is a different, OAC-signed origin.

## Constraints

* **Rollout speed:** routes change on every new project, slug rename, and first deploy, so updates must take seconds, not minutes.
* **Scale:** thousands of projects per account, which rules out one AWS resource per project that has a low quota.
* **Security:** once routing is in place, endpoints should accept only CloudFront (`IamAuth` + OAC), so nobody bypasses appit's edge.
* **VPC-connected apps are limited to their home region**, because network connectors force `HomeRegion` endpoints. So routing doesn't need multi-region origins for database-backed apps.

## Options

### A. One wildcard distribution that chooses the origin per request (recommended, pending a prototype)

* **The distribution:** alternate domain `*.appit.dev`, a wildcard ACM certificate (us-east-1), and Route 53 `*.appit.dev` as an alias to it.
* **A CloudFront KeyValueStore** maps `slug → endpoint domain`. appit's router writes it when a project's endpoint is created or its slug changes. KeyValueStore updates propagate in seconds.
* **A viewer-request CloudFront Function:**
  1. read `Host`
  2. extract the slug
  3. look it up in the KeyValueStore
  4. call `cf.updateRequestOrigin({domainName, originAccessControlConfig: {…}})` to target that project's endpoint
  5. return 404 for unknown slugs
* **Endpoints switch to `IamAuth`**, and each function gets a resource policy allowing `cloudfront.amazonaws.com` to call `lambda:InvokeWebFunctionEndpoint`, scoped to this distribution's ARN.
* **Caveat:** the `cf.updateRequestOrigin` helper, its `originAccessControlConfig` parameter, and multi-tenant distributions (below) are cited from general knowledge of CloudFront features released in 2024–2025, not from a source checked for this document. Confirm the current API names and limits against AWS documentation during the prototype.
* **Advantages:** one distribution, one certificate, no per-project CloudFront resources, and fast updates.
* **Risks to prototype:**
  * whether OAC signing (type `lambda`) applies to an origin selected by `updateRequestOrigin`
  * whether the signed request's `Host` and SigV4 scope match what the endpoint expects
  * caching behavior with per-request origins (`Host` must be part of the cache key)
  * KeyValueStore size and key limits at appit's scale
* **If the CloudFront Function can't apply OAC:** fall back to a single origin that is a small Lambda@Edge router signing requests itself (more latency and cost), or to option D.

### B. One distribution per project

* A static origin with OAC for each project.
* Simple and fully supported, but distributions take minutes to create and update, the default quota is 200 per account, and every project adds certificate and DNS work.
* **Rejected** for scale and rollout speed. It's acceptable for a few hand-picked enterprise custom domains.

### C. DNS CNAME straight to the endpoint

* `myapp.appit.dev → <endpoint>.on.aws`
* **Doesn't work:** the endpoint presents a `*.on.aws` certificate, so browsers reject `myapp.appit.dev`. **Rejected.**

### D. appit-operated reverse proxy

* A fleet (for example on Fargate behind an NLB) that terminates TLS for `*.appit.dev` and custom domains, then proxies to endpoints with SigV4.
* Works with any endpoint auth, and gives full control over headers and logging.
* But it adds a network hop, always-on infrastructure, and certificate automation appit must run. **Fallback only.**

## Custom domains

One distribution has one certificate, so customer domains can't all hang off option A's wildcard distribution. **CloudFront multi-tenant distributions** (distribution tenants, from CloudFront SaaS Manager) let each tenant have its own domains and certificates while sharing one configuration, including the routing function. They are the natural fit to put beside option A. Flow:

1. The customer adds `www.customer.com`.
2. appit creates a distribution tenant with an ACM certificate (DNS validation), or uses CloudFront-managed certificates if available.
3. appit shows the CNAME target for the customer to set.
4. The KeyValueStore maps the hostname to the project's endpoint.

`models.DomainMapping` (status `PENDING|ACTIVE|FAILED`, `ACMCertificateARN`) already fits this lifecycle.

## Prototype plan (before Phase 6 implementation)

1. Create one Web Function with an `IamAuth` endpoint and a resource policy for a test distribution.
2. Create the distribution with a placeholder origin, an OAC of type `lambda` (sign always), a KeyValueStore, and a viewer-request function that calls `updateRequestOrigin` with the OAC config.
3. Check:
   * a request through CloudFront returns 200
   * a direct request to the endpoint returns 403
   * a second function served through the same distribution under a different hostname works
   * how long a KeyValueStore update takes to apply
4. Record the results here and in `DECISIONS.md`, then implement `pkg/router` around the chosen option.

## Effect on appit until then

* Endpoints stay `ApplicationManaged` (D9), so apps are reachable directly at their `on.aws` URL, which `appit deployments` shows.
* Phase 6 switches existing endpoints to `IamAuth` and backfills resource policies and KeyValueStore entries for all projects.
