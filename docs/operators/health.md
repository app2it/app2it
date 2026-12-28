---
title: Platform health
description: What the platform checks about itself, and how to monitor it.
sidebar:
  order: 10
---

The control plane checks its own components every 30 seconds and keeps the
latest result in memory. Nothing is stored, and app2it sends
no alerts: point your monitoring at `/readyz`.

## Components

| Component | Healthy when |
|---|---|
| Control-plane API | Always, while the process answers. Shows uptime. |
| Metadata database | A round trip through the connection pool succeeds. Shows latency and connections in use. |
| Git server | `GET <GIT_SERVER_URL>/healthz` returns 200. |
| Build executor | A build worker polled the queue (or is building) within two poll intervals plus 10 seconds, and the executor is ready: the container runtime answers, the CodeBuild project can be read, or EC2 accepts a `DescribeInstances` for this installation's build instances. Shows queued and running builds and the oldest wait. |
| Runtime log history | A one-event CloudWatch read of the latest release's log group succeeds. Shown only when log history is configured. "Last batch" is for information: idle apps send no logs. |
| Vulnerability data | The copy used by the [packages check](deploy-checks.md#packages) is at most 7 days old. Shown only when that check is on. It doesn't affect `ready` or `/readyz`: apps keep running and deploying. |

Each check has a 5-second timeout. A component is **Healthy**, **Degraded**
(with the reason) or **Unknown**: not checked yet, or no result for more than
90 seconds.

## Where to see it

- **Console:** Administration → Platform status (platform admins).
- **API:** `GET /api/admin/status` (platform admins) returns `components` and
  `ready`. `POST /api/admin/status/refresh` re-runs the checks, at most once
  every 10 seconds.
- **Monitors:** `GET https://api.<domain>/readyz`, without authentication
  (`HEAD /readyz` works too):
  - when every component but the vulnerability data is healthy and fresh: 200 `{"status":"ok"}`;
  - otherwise: 503 `{"status":"degraded"}`.

  It never names components. Right after start, `/readyz` can answer 503 for
  a few seconds while the first checks run (and a component that starts after
  the control plane is rechecked 5 seconds later). Configure monitors to
  require two consecutive failures or allow a 30-second grace period.

The load balancer's target health check stays on `/healthz`, which only says
the process is up. A degraded `/readyz` never takes app2it out of service.
