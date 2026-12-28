---
title: Cold starts and idle cost
description: What happens to a quiet app, the timings app2it reports, and idle cost.
sidebar:
  order: 11
---

Most app2it apps serve a handful of people at a time, so how a quiet app wakes
up matters more than peak throughput.

## What happens to a quiet app

- Web Functions run your app in **environments** (2 vCPU / 2 GB, Node 24 or 26). An
  environment that gets no requests for about **5 minutes** is stopped.
- The next request then waits for a **cold start**: a new environment imports
  your entry file and your app starts listening. For a small Node app this is
  usually under a second; large dependency trees or work done at startup make
  it longer. The platform gives up after about 9 seconds.
- Requests while an environment is running are **warm**.

## What app2it does

- Every live deploy first serves the new release at the private next host and
  sends it one request there, so a release that fails to start never reaches
  users. In app2it's own measurements the first live request afterwards was a
  little faster than the cold one (30–80 ms for a small app); a large app may
  gain more, but this is not guaranteed.
- `app2it deployments` shows both timings for each release: **cold** (that first
  request) and **warm** (the first live request after the switch). Previews
  show their cold time.
- No keep-warm pings, so an app with no visitors costs very little.

## Keeping cold starts short

- Import only what the server needs at startup; load rarely used modules
  inside the route that needs them (`await import(...)`).
- Don't do network calls or migrations before `listen`. Run migrations from a
  [job](jobs.md) or a separate step, and open database connections lazily.
- Keep the bundle small: `devDependencies` are removed on npm and pnpm, so put
  build-only tools there.
- Static sites use app2it's built-in server and start fastest.

## Idle cost

Web Functions bill for requests, **active** CPU time, and memory for as long as
an environment exists, in 1 ms steps. Published US East (Arm) rates, reported by
third parties at launch and **to be checked on the AWS pricing page**:
$0.30 per million requests, $0.0000276944 per vCPU-second of active CPU, and
$0.0000036667 per GB-second of memory.

So for a quiet app:

- A visit followed by silence keeps one environment for about 5 more minutes:
  at most about **$0.002** of memory (2 GB × 300 s), and usually less, since
  memory is billed on what the environment uses.
- An app busy enough to keep one environment running all month pays roughly
  **$5–20** for memory, plus active CPU for the work it does.
- Previews and the next host are separate endpoints of the same function. They
  cost nothing while nobody opens them.

The database (Aurora Serverless v2, shared by all projects) and the platform
itself are fixed installation costs; see your platform team.
