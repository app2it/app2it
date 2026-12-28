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
- At each scheduled time app2it sends `POST <path>` to the live app. A 2xx
  answer counts as success. The work must finish within the timeout.
- **A job can run for up to 15 minutes.** Set `timeout` to more than the job needs, then deploy. A job that runs past
  it is recorded as failed, but the app may keep working for a while, so make jobs safe to run twice.
- If app2it restarts during a job, the run is recorded as interrupted and isn't started again.
- app2it calls the app's own address in AWS, not its public one. The app gets the public name in `X-Forwarded-Host`.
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

The app2it SDKs check it for you. Copy the one for your app as described in
[App sign-in](app-sign-in.md#reading-the-user-in-your-app). They work with or without app sign-in.

In Node:

```js
import { verifyJob } from './vendor/app2it-auth/index.js';

app.post('/jobs/nightly-report', async (req, res) => {
  if (!verifyJob(req.headers, req.originalUrl)) return res.sendStatus(401);
  await sendReport();
  res.sendStatus(204);
});
```

In Python:

```python
from app2it_auth import verify_job

@app.post("/jobs/nightly-report")
def nightly_report(request: Request):
    if not verify_job(request.headers, "/jobs/nightly-report"):
        raise HTTPException(401)
    send_report()
```

In Django, mark the view `@csrf_exempt`, because the call has no CSRF token.

In another language, compute the HMAC as above, compare it in constant time, and refuse a time more than five
minutes away. `<path>` is the `path` from `app2it.toml`, including any query.

## Apps that use app sign-in

Jobs reach the app without anyone signing in, and only app2it can make those calls.
There is **no signed-in user** during a job, so its handler must not expect one.

The SDK's middleware lets a job through when app2it signed it for that exact path. It sets the job's name:
`req.app2itJob` in Node, `request.state.app2it_job` in FastAPI, and `request.environ["app2it.job"]` in Flask and Django.
Other requests still need a user.

If you copied the SDK before December 28, 2026, copy it again. The older middleware answers `401` to jobs.

## Commands

```bash
app2it jobs                 # jobs, next and last run
app2it jobs runs [job]      # recent runs: trigger, duration, HTTP status, error
app2it jobs run <job>       # run one now (builder role); audited as job.run
```

The [console](console.md) shows the same on a project's **Jobs** tab.
