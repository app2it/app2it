# Hosting Alternatives and Cold Starts

> **As of October 13, 2026.** Why app2it targets Lambda Web Functions, what it would take without them, and how cold starts affect the product. Facts about Web Functions are sourced in [`lambda-web-functions.md`](lambda-web-functions.md). Cost figures are rough orders of magnitude for comparison, not quotes.

## What app2it needs from compute

* **Scale to zero.** A PaaS hosts many idle hobby apps, so an always-on cost per app hurts.
* **An ordinary HTTP server.** No framework adapters, so `git push` works for existing Express, Fastify, or Hono apps.
* **One code bundle per deploy, with instant rollback.**
* **Private network access** to the tenant databases (RDS Proxy, Aurora).
* **Little infrastructure for app2it to operate.**

## Option 1: Lambda Web Functions (chosen; D9)

* **Fit:** port-listening apps; up to 128 concurrent requests per environment; billing on active CPU plus memory while an environment exists; immutable revisions with weighted endpoints, which give rollback and canaries for free; VPC access through a network connector.
* **Costs:**
  * Node 24 on arm64 only, in 5 regions
  * a 9-second import timeout
  * no WebSockets
  * a week-old service with thin documentation and no free emulator
  * serving apps under `*.apps.example.com` needs CloudFront in front ([`phase6-routing.md`](../design/phase6-routing.md))
* **app2it impact:** the builder must produce Linux arm64 output (D10), artifacts must be versioned in S3 (D9), and an entry file replaces the start command (D11).

## Option 2: Classic Lambda (Event Functions) with the Lambda Web Adapter

The [AWS Lambda Web Adapter](https://github.com/awslabs/aws-lambda-web-adapter) is a Lambda extension, added as a layer, that turns invoke events into HTTP requests to the app's port. This is how Vercel-style platforms on Lambda worked before (OpenNext, SST).

* **Infrastructure per project:** a Lambda function with the adapter layer, a Function URL (`RESPONSE_STREAM` mode for streaming) or an API Gateway HTTP API, CloudFront in front, an IAM role, and a VPC config for database access.
* **Advantages:** mature and well documented; any runtime, x86 or arm64; Floci and LocalStack emulate it; standard VPC config; SnapStart and provisioned concurrency are available to soften cold starts.
* **Disadvantages:**
  * **one request per execution environment**, so concurrency means more environments, more cold starts, and more cost under load
  * payload limits (6 MB buffered, 20 MB streamed)
  * a 15-minute maximum per invocation
  * an extra translation layer that some frameworks trip over
* **app2it impact:** small. The deployer is behind an interface (`builder.Releaser`), so a `LambdaEventDeployer` could sit beside the Web Functions one. The builder already makes zips, and only the start-up contract (the adapter's `AWS_LWA_PORT`, the run command) differs. **This is the fallback if Web Functions don't work out.**

## Option 3: Containers on ECS Fargate (or EKS)

* **Infrastructure:**
  * ECR for images, with the builder producing OCI images instead of zips
  * an ECS cluster with one service and task definition per project
  * one ALB with a host-header rule per project (rules are capped per ALB, about 100 by default, so large fleets need several ALBs)
  * autoscaling policies, VPC subnets, security groups, and a NAT gateway or VPC endpoints for egress
* **Advantages:** no cold starts, any language, WebSockets, long requests, mature tooling.
* **Disadvantages:** **no scale to zero.** Every app pays for at least one always-on task (very roughly $10–15 a month for a small arm64 task, before the ALB and NAT). Deploys are slower (image push plus rolling update), and app2it operates much more.
* **app2it impact:** large. A new artifact type (images), a new deployer, ALB rule management in place of CloudFront routing, and a different cost model.

## Option 4: Our own Firecracker fleet (the Fly.io model)

Run microVMs directly, as Lambda does internally.
* **Infrastructure:**
  * KVM-capable hosts (EC2 bare-metal instances, or instances that support nested virtualization)
  * a host agent driving Firecracker
  * a scheduler and placement service
  * a rootfs or image builder
  * per-VM networking (TAP devices, IP allocation, egress filtering)
  * an edge proxy that routes by hostname, wakes stopped VMs on request, and holds the connection while they boot
  * snapshot and restore for fast starts
  * log, metric, and health collection
  * fleet upgrades and host failure handling
* **Advantages:** full control: scale to zero with snapshot-restore starts in tens of milliseconds, any runtime, WebSockets, custom pricing.
* **Disadvantages:** a distributed-systems product larger than all of app2it today, plus 24/7 operational responsibility.
* **app2it impact:** a new platform layer. Only worth it if app2it's differentiation became the runtime itself.

## Comparison

| | Web Functions | Lambda + Web Adapter | Fargate | Own Firecracker |
|---|---|---|---|---|
| Scale to zero | Yes | Yes | No | Yes (if built) |
| Concurrent requests per instance | Up to 128 | 1 | Many | Many |
| Cold starts | After idle or a new revision | Frequent under concurrency | None | Snapshot restore |
| Runtimes | Node 24, arm64 | Any | Any | Any |
| WebSockets | No | No | Yes | Yes |
| Local emulation | None free | Floci, LocalStack | Docker | Own |
| app2it work beyond today | Small (done) | Small | Large | Very large |
| Maturity | Days old | Years | Years | N/A |

## Cold starts

Every option that scales to zero pays a cold start when a request arrives with no warm environment.

### Where the time goes
1. **Placing and booting the microVM:** Firecracker boots in about 125 ms, and AWS keeps pools warm, so this is rarely dominant.
2. **Fetching and unpacking the bundle:** this grows with bundle size. That's why app2it prunes dev dependencies (`npm prune --omit=dev`, `pnpm prune --prod`); yarn bundles keep dev dependencies (D12).
3. **Starting Node and importing the app:** usually the biggest part. Tens of milliseconds for a small Express or Hono app; often 1–3 s or more for Next.js or anything that loads large dependency trees at import. Web Functions also fail an import that takes longer than **9 seconds**.
4. **App initialization before listening:** database connections, config fetches, and so on.

### When it happens on Web Functions
* **After about 5 minutes without traffic**, environments are reclaimed (reported). Low-traffic apps, the typical hobby app, will often take a cold start on their first request after a quiet spell.
* **After every deploy:** a new revision starts with no warm environments. app2it switches traffic first and then times the first request (D14), so users see that cold start unless someone else's request takes it first.
* **During scale-out:** a burst beyond the current environments' concurrency starts new ones. With up to 128 requests per environment, this is far rarer than on classic Lambda.

### Mitigations
| Mitigation | Effect | Cost or caveat | Status |
|---|---|---|---|
| Smaller bundles (prune; optionally bundle with esbuild) | Faster fetch and import | esbuild can break dynamic requires | Pruning done; bundling not yet |
| Lazy-load heavy modules in app code | Faster import | App changes, so it's documentation and guidance | — |
| Warm a new revision before switching traffic | Users never see deploy cold starts | Needs a second endpoint or weighted routing, since there's no per-revision URL | Deferred until real numbers exist |
| Keep-warm pings | Avoid idle cold starts | Memory is billed while an environment exists (2 GB fixed), so warm is not free; per-app opt-in at most | Not planned |
| Higher `MaxConcurrencyPerEnvironment` | Fewer scale-out starts | Noisy-neighbor risk inside one environment | Default 64 |

### Measuring
The deployer writes `first request (cold start): HTTP <code> in <duration>` to each deployment's log. The opt-in real-AWS test (`pkg/deployer/aws_test.go`) logs cold and warm times. Collect numbers for a minimal app, an Express app with common dependencies, and a framework app before deciding on warm-before-switch or bundling.
