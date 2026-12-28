---
title: Scheduled jobs
description: Schedules that call your app, how to check their signatures, and run history.
sidebar:
  order: 7
---

app2it can call your app on a schedule, for nightly reports, syncs or cleanup.
Declare jobs in `app2it.toml`:

```toml
[[jobs]]
name = "nightly-report"        # lowercase letters, digits, dashes
schedule = "0 3 * * *"         # cron: minute hour day month weekday, UTC
path = "/jobs/nightly-report"  # app2it POSTs here on the live app
timeout = "5m"                 # optional; default 1m, at most 15m

[[jobs]]
name = "sync"
schedule = "*/15 * * * *"
path = "/jobs/sync"
```

Schedules also accept `@hourly`, `@daily`, `@weekly`, `@monthly` and `@yearly`.

- Jobs take effect when a release goes **live** (deploy, promote or rollback);
  previews and releases waiting at the next host never run jobs.
- At each scheduled time app2it sends `POST <path>` to the live address. A 2xx
  answer counts as success. The work must finish within the timeout and the
  platform's request limit.
- **Jobs don't work yet on an app that uses [app sign-in](app-sign-in.md).** The call has no signed-in user, so it
  stops at the sign-in with a 401 and never reaches your app.
- A job never overlaps itself: if the previous run is still going, the next is
  skipped. If app2it's control plane was down at the scheduled time, the job runs
  once when it is back, then follows its schedule.

## Check that the call comes from app2it

Your app's job paths are public URLs, so verify each call. app2it sets
`APP2IT_JOB_SECRET` for every release and signs each call:

```
X-App2it-Job: nightly-report
X-App2it-Job-Signature: t=1792360000,v1=<hex HMAC-SHA256(APP2IT_JOB_SECRET, "<t>.<job>.<path>")>
```

In Node:

```js
import { createHmac, timingSafeEqual } from 'node:crypto';

export function fromApp2it(req, path) {
  const job = req.headers['x-app2it-job'] || '';
  const sig = Object.fromEntries((req.headers['x-app2it-job-signature'] || '').split(',').map((p) => p.split('=')));
  const t = Number(sig.t);
  if (!t || Math.abs(Date.now() / 1000 - t) > 300) return false;
  const want = createHmac('sha256', process.env.APP2IT_JOB_SECRET).update(`${sig.t}.${job}.${path}`).digest('hex');
  return want.length === (sig.v1 || '').length && timingSafeEqual(Buffer.from(want), Buffer.from(sig.v1));
}
```

Answer `401` when it returns false.

## Commands

```bash
app2it jobs                 # jobs, next and last run
app2it jobs runs [job]      # recent runs: trigger, duration, HTTP status, error
app2it jobs run <job>       # run one now (builder role); audited as job.run
```
