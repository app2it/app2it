---
title: Maintenance and turning an app off
description: Show a holding page while you work on an app, or turn it off without deleting it.
sidebar:
  order: 9
---

| What changes | Maintenance | Disabled |
|---|---|---|
| For | A planned break, such as a big data change | An app that must stop: its owner left, or it leaks data |
| Live address | A holding page with your reason | "This app is turned off" |
| Previews and the private next address | Work | Off |
| Scheduled jobs and tasks | Run | Skipped and refused |
| Deploys, promotions and rollbacks | Work | Refused |
| Who sees the reason | **Anyone who opens the address** | The project's members |

Neither one deletes anything. You need the maintainer role. In the console, both are on a project's **Settings** tab, and on the
**Access** tab for a [page](pages.md).

## Maintenance

```sh
app2it maintenance on --reason "Moving to the new price list" --back-at 30m
app2it maintenance            # is it on?
app2it maintenance off
```

- **It stays on until you turn it off.** `--back-at` only tells visitors when to expect the app: `30m`, `2h`, `17:30` or
  `2027-01-05T09:00:00Z`.
- **Don't put anything private in the reason.** Visitors read it without signing in, even if the app needs sign-in.
- **You can deploy during maintenance.** app2it can't try the new release at its live address then. To look at a release first,
  deploy it with [no traffic](previews.md) and open its private address.
- **Jobs go on,** and so do tasks that you start. To stop them too, disable the app.

## Turn an app off

```sh
app2it disable --reason "Owner left, under review"
app2it enable
```

`enable` brings back the release that was live. If you push while the app is disabled, app2it keeps the code but doesn't deploy it.
Deploy it once the app is enabled.

If a platform admin disabled the app, only a platform admin can enable or delete it.

**What disabling doesn't stop:**

- a job or task that is already running
- anything outside app2it that uses the app's database address or its secrets. After a leak, replace those too

## What visitors and programs get

Status 503, never cached. A program that asks for JSON gets this instead of the page:

```json
{"error": "app2it_maintenance", "message": "Down for maintenance. Moving to the new price list", "back_at": "2027-01-05T09:00:00.000Z"}
```

For a disabled app, `error` is `app2it_disabled`. With a time given, and until that time, the answer also has a `Retry-After`
header. A change can take a minute to reach every visitor, and until then the old and the new answer can alternate.
