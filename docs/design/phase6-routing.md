# Phase 6 Design: Routing `*.apps.example.com` to Web Functions

> **Status: implemented and verified against AWS, October 13, 2026.** This replaces the routing strategy in `implementation-plan.md` (Subsystem 5), which predates Lambda Web Functions. Option A needs a prototype before it's adopted. Background: [`docs/research/lambda-web-functions.md`](../research/lambda-web-functions.md).

## Problem

Every project is reachable at `https://<slug>.apps.example.com`, its only public address. Custom domains are out of scope. With Web Functions:

* **Each project's `production` endpoint has its own AWS domain**, `<id>.<shard>.lambda-web.<region>.on.aws`, with a certificate for `*.on.aws`.
* **Endpoints have no custom-domain feature** that I found, so a front door is needed.
* **The recommended front door is CloudFront** with an `IamAuth` endpoint and origin access control (OAC) of type `lambda`, so only the distribution can invoke the endpoint.

The original plan assumed one wildcard CloudFront distribution and a CloudFront Function that "rewrites the request origin" from the `Host` header. The open question is whether that still works when each project is a different, OAC-signed origin.

## Constraints

* **Rollout speed:** routes change on every new project, slug rename, and first deploy, so updates must take seconds, not minutes.
* **Scale:** thousands of projects per account, which rules out one AWS resource per project that has a low quota.
* **Security:** once routing is in place, endpoints should accept only CloudFront (`IamAuth` + OAC), so nobody bypasses app2it's edge. Since December 2026 the control plane's role may also call the live endpoint, for [scheduled jobs](long-jobs.md).
* **VPC-connected apps are limited to their home region**, because network connectors force `HomeRegion` endpoints. So routing doesn't need multi-region origins for database-backed apps.

## Options

### A. One wildcard distribution that chooses the origin per request (recommended, pending a prototype)

* **The distribution:** alternate domain `*.apps.example.com`, a wildcard ACM certificate (us-east-1), and Route 53 `*.apps.example.com` as an alias to it.
* **A CloudFront KeyValueStore** maps `slug → endpoint domain`. app2it's router writes it when a project's endpoint is created or its slug changes. KeyValueStore updates propagate in seconds.
* **A viewer-request CloudFront Function:**
  1. read `Host`
  2. extract the slug
  3. look it up in the KeyValueStore
  4. call `cf.updateRequestOrigin({domainName, originAccessControlConfig: {…}})` to target that project's endpoint
  5. return 404 for unknown slugs
* **Endpoints switch to `IamAuth`**, and each function gets a resource policy allowing `cloudfront.amazonaws.com` to call `lambda:InvokeWebFunctionEndpoint`, scoped to this distribution's ARN.
* **Caveat:** the `cf.updateRequestOrigin` helper and its `originAccessControlConfig` parameter are cited from general knowledge of CloudFront features released in 2024–2025, not from a source checked for this document. Confirm the current API names and limits against AWS documentation during the prototype.
* **Advantages:** one distribution, one certificate, no per-project CloudFront resources, and fast updates.
* **Risks to prototype:**
  * whether OAC signing (type `lambda`) applies to an origin selected by `updateRequestOrigin`
  * whether the signed request's `Host` and SigV4 scope match what the endpoint expects
  * caching behavior with per-request origins (`Host` must be part of the cache key)
  * KeyValueStore size and key limits at app2it's scale
* **If the CloudFront Function can't apply OAC:** fall back to a single origin that is a small Lambda@Edge router signing requests itself (more latency and cost), or to option D.

### B. One distribution per project

* A static origin with OAC for each project.
* Simple and fully supported, but distributions take minutes to create and update, the default quota is 200 per account, and every project adds certificate and DNS work.
* **Rejected** for scale and rollout speed.

### C. DNS CNAME straight to the endpoint

* `myapp.apps.example.com → <endpoint>.on.aws`
* **Doesn't work:** the endpoint presents a `*.on.aws` certificate, so browsers reject `myapp.apps.example.com`. **Rejected.**

### D. app2it-operated reverse proxy

* A fleet (for example on Fargate behind an NLB) that terminates TLS for `*.apps.example.com`, then proxies to endpoints with SigV4.
* Works with any endpoint auth, and gives full control over headers and logging.
* But it adds a network hop, always-on infrastructure, and certificate automation app2it must run. **Fallback only.**

## Why no custom domains simplifies this

With every app under `*.apps.example.com`, one distribution, one wildcard certificate, and one Route 53 wildcard record make up the entire front door. There's no per-customer certificate issuance, DNS validation, or CNAME onboarding, and no CloudFront multi-tenant distributions. Adding an app only means writing one KeyValueStore entry and one resource policy.

## Prototype plan (before Phase 6 implementation)

1. Create one Web Function with an `IamAuth` endpoint and a resource policy for a test distribution.
2. Create the distribution with a placeholder origin, an OAC of type `lambda` (sign always), a KeyValueStore, and a viewer-request function that calls `updateRequestOrigin` with the OAC config.
3. Check:
   * a request through CloudFront returns 200
   * a direct request to the endpoint returns 403
   * a second function served through the same distribution under a different hostname works
   * how long a KeyValueStore update takes to apply
4. Record the results here, then implement `pkg/router` around the chosen option.

## Effect on app2it until then

* Endpoints stay `ApplicationManaged`, so apps are reachable directly at their `on.aws` URL, which `app2it deployments` shows.
* Phase 6 switches existing endpoints to `IamAuth` and backfills resource policies and KeyValueStore entries for all projects.

## Live prototype checkpoint

The wildcard apps.example.com front door is now provisioned and the live AWS test passed
for two revisions on one function. Expected app bodies returned through CloudFront;
unsigned direct endpoint requests returned403; unknown platform slugs returned404.
The first missing-route response showed edge propagation before the app response;
the deployer now waits for that specific marker before measuring the cold request.

The working origin rewrite changes only domainName and inherit attached OAC/HTTPS
settings. Explicit host/SNI/custom connection overrides caused FunctionValidationError
in this live WebFunction setup. The cache policy must exclude viewer Host from
forwarding. Tenant separation uses X-Forwarded-Host, overwritten by the viewer
function, together with Authorization/cookies/query in the cache key. Cache TTL
defaults0 and app-explicit caching is capped1second.

This does not yet prove simultaneous multi-project routing, viewer authentication,
POST bodies or cache isolation under explicit app caching. Those live checks, and
startup deployment-URL reconciliation, remain before Phase6 completion.

Expanded live verification passed: two concurrently deployed projects returned
their own fixture identities. Viewer Authorization (alpha/beta/alpha), cookies,
query strings and POST bodies survived OAC. Explicit app caching did not mix
projects or authorization tokens, and forged X-Forwarded-Host was overwritten.
Both primary revisions, unsigned-origin403 and unknownslug404 checks passed;
temporary routes/functions/bundleversions were cleaned up.

Startup backfill now reconciles READY deployment URLs without changing revision
ARNs, statuses or completion timestamps. Memory and real Postgres conformance
tests cover that invariant; routing backfill integration test covers the URL update.
Slug-rename route synchronization is still an explicit outstanding requirement
in implementation-plan.md and must be handled before marking Phase6 complete.

## Slug synchronization

Startup backfill publishes current project slugs and reconciles deployment URLs,
then prunes stale aliases. Deletion rechecks the current store owner and endpoint
using a global KeyValueStore ETag obtained before the checks. Concurrent route
publication invalidates the deletion's ETag and forces a fresh retry, preserving
a route whose slug has been reclaimed by another project. Unknown metadata keys
and non-origin values are outside the pruning scope.

The control-plane background loop compares project-ID/slug snapshots every30s.
It contacts AWS only when the slug set changes, retries failed convergence on
the next tick, and cancels on shutdown. New projects without endpoints retain404
until first deployment; the deployer publishes their first route. Store-level
rename tests cover old-alias removal, reclaimed-slug preservation, automatic
change detection, prompt shutdown and metadata-URL preservation. Live rename
verification is in progress; Phase6 completion remains gated on its result.

Phase6 verification complete: live test99397 passed (144.86s), including rename
and metadata backfill. Full make test/build37767 passed after the final read
optimization. The control plane implements startup and background synchronization;
store-level rename convergence is verified in tests and on the live distribution.
Historical proposed approaches above remain as design context; the live checkpoint
and current code describe the adopted implementation.
