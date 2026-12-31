---
title: Deploy tasks
description: Run a database migration, or other work, on a new release before visitors reach it.
sidebar:
  order: 5
---

A deploy task is work that must succeed before a new release goes live, such as a database migration. app2it starts the
new release at a private address, runs the task there, and then moves visitors to it. **If the task fails, the old release
keeps serving.**

Declare tasks in `app2it.toml`:

```toml
[[tasks]]
name = "migrate"            # lowercase letters, digits, dashes
trigger = "deploy"
path = "/tasks/migrate"     # app2it POSTs here on the new release
timeout = "2m"              # optional; default 1m
```

The deploy log shows each task and the start of your app's answer:

```text
# running task migrate (POST /tasks/migrate, up to 2m0s)
# task migrate succeeded in 3.4s
  applied 2 migrations
```

The console shows the same on the deployment's page. Everyone who can open the project sees the answer, so **don't put secrets
or personal data in it**.

To run a task again without a deploy, use [`app2it tasks run`](one-off-runs.md). For a slow one, `progress = true` shows its lines in
the deploy log [as they arrive](one-off-runs.md#show-progress).

## Write the task

A task is a route in your app. It is a public URL, so check that the call comes from app2it, in the same way as for a
[scheduled job](jobs.md#check-that-the-call-comes-from-app2it). The app2it SDK does it for you.

In Node, with the `migrate` function from [Databases](databases.md#migrate-with-a-deploy-task):

```js
import { verifyJob } from './vendor/app2it-auth/index.js';

app.post('/tasks/migrate', async (req, res) => {
  if (!verifyJob(req.headers, req.originalUrl)) return res.sendStatus(401);
  try {
    const applied = await migrate(pool);
    res.send(`applied ${applied.length} migrations`);
  } catch (err) {
    res.status(500).send(err.message);   // the deploy log shows why it failed
  }
});
```

In Python:

```python
from app2it_auth import verify_job

@app.post("/tasks/migrate")
def run_migrations(request: Request):
    if not verify_job(request.headers, "/tasks/migrate"):
        raise HTTPException(401)
    try:
        return f"applied {migrate()} migrations"
    except Exception as err:
        raise HTTPException(500, str(err))
```

In Django, mark the view `@csrf_exempt`. With [app sign-in](app-sign-in.md), the SDK's middleware lets the call through as it does
for a job. Nobody is signed in during a task.

**Answer after the work is done.** Any 2xx answer means success. If the work fails, answer 500 with the reason, as
above. Otherwise the deploy log shows only your framework's "Internal Server Error", and the reason is in the app's own log.

## Make it safe

- **It must be safe to run twice.** After a failure, the next deploy runs it again. A task that timed out may still be
  running, so take a lock as well.
- **app2it can't undo a task.** Run each migration in a transaction, so a failed one changes nothing.
- **The old release must work with the new schema.** It keeps serving during the task, and it's what a rollback brings back.
  Add columns and tables first, and remove old ones in a later deploy.
- **The new release must start with the old schema.** app2it starts it before the task runs, so don't read new columns
  before `listen`.

## When tasks run

| Deploy | Tasks |
|---|---|
| A push to the default branch, or `app2it deploy` | Run before visitors reach the release |
| [Verify-first](previews.md), or `--no-traffic` | Run when the release reaches its private address. **They change the production database before you promote** |
| `app2it promote` | Don't run again |
| `app2it rollback` | Don't run. The database has already moved forward |
| A branch preview | Run on the preview's own database, so you can test a migration there. They don't run if the preview [shares the production database](previews.md#what-a-preview-shares-with-the-live-app) or has none. A task can also load [sample data](sample-data.md) |

## Limits

- A project can have 10 tasks, including those you [run by hand](one-off-runs.md). Deploy tasks run in the order in the file, and
  the first failure stops the rest.
- All deploy tasks together may take 5 minutes. Add up their `timeout` values.
- A task and a scheduled job can't have the same name.
- Static sites can't have tasks.
- app2it doesn't try a failed task again. Deploy again with `app2it deploy`.

## If a task fails

On a branch preview, the preview goes back to its previous release.

`app2it deployments` shows the deployment as failed, and `app2it logs` shows why:

| Message | What to do |
|---|---|
| `it refused the signature` | Pass the exact path from `app2it.toml` to the SDK's check |
| `it has no POST route at the task's path` | Add the route, or correct `path` |
| `the app answered 500` | Read the answer below the message, and the app's own log with `app2it logs --source runtime` |
| `the answer's last line isn't "done"` | The task has `progress = true` and stopped halfway, or doesn't [end with `done`](one-off-runs.md#show-progress) |
| `was started by hand and is still running` | Wait for that run, or cancel it, and deploy again |
| `no answer within its timeout` | Raise `timeout`, or split the work. The task may still be running |
