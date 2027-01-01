---
title: One-off runs
description: Run a backfill, an import or a repair by hand, follow it, and see who ran it.
sidebar:
  order: 6
---

A one-off run is work that you start yourself: filling a new column, importing a file, repairing some rows. It runs in your live
app, with the app's own code, database and variables.

Declare it in `app2it.toml` and deploy:

```toml
[[tasks]]
name = "backfill"
trigger = "manual"          # runs only when someone starts it
path = "/tasks/backfill"    # app2it POSTs here
timeout = "10m"             # optional; default 1m, at most 15m
progress = true             # optional; shows lines as they arrive
```

Then run it:

```sh
app2it tasks                          # the live release's tasks, and each one's last run
app2it tasks run backfill             # run it and follow it
app2it tasks run backfill --branch b  # run it on a branch's preview
app2it tasks run backfill --detach    # start it and don't wait
app2it tasks runs [task]              # recent runs: who, when, how long, result
app2it tasks cancel <run>             # end a run
```

`tasks run` exits with an error if the task fails, so a script can use it. **Ctrl-C only stops following.** The task goes on. You
need the builder role. The [console](console.md) has the same on a project's **Jobs** tab.

## Write the task

A task is a route in your app, as for a [deploy task](deploy-tasks.md#write-the-task). It is a public URL, so check that the call
comes from app2it. Without `progress`, any 2xx answer means success, and the answer appears when the task ends.

### Show progress

With `progress = true`, app2it shows each line that your app writes while it works. **End with the line `done`:**

```js
import { verifyJob } from './vendor/app2it-auth/index.js';

app.post('/tasks/backfill', async (req, res) => {
  if (!verifyJob(req.headers, req.originalUrl)) return res.sendStatus(401);
  try {
    for await (const batch of customersWithoutRegion()) {
      if (res.closed) return;                     // cancelled, or out of time
      await fillRegion(batch);
      res.write(`fixed ${batch.length} customers\n`);
    }
    res.end('done\n');
  } catch (err) {
    res.end(`failed: ${err.message}\n`);          // no "done", so the run counts as failed
  }
});
```

In Python, with FastAPI:

```python
from app2it_auth import verify_job
from fastapi.responses import StreamingResponse

@app.post("/tasks/backfill")
def backfill(request: Request):
    if not verify_job(request.headers, "/tasks/backfill"):
        raise HTTPException(401)

    def work():
        for batch in customers_without_region():
            fill_region(batch)
            yield f"fixed {len(batch)} customers\n"
        yield "done\n"

    return StreamingResponse(work(), media_type="text/plain")
```

Why `done`? The first line sends the status, 200, before the work is finished. If the app then crashes, the answer simply ends, and
nothing else shows that it broke off. A run without `done` as its last line counts as failed.

## Make it safe

- **Work in small batches, each in its own transaction,** and skip rows that are already done. Then you can start the task again
  after a failure, and it carries on.
- **Take a lock.** app2it doesn't start a task that is still running, but a cancelled or interrupted one may still be at work in
  your app.
- **Try it on a preview first.** A preview with its own database has no production data, so load
  [sample data](sample-data.md).
- **Don't write secrets or personal data in the answer.** Everyone who can open the project sees it.

## Cancel a run

app2it can't stop code in your app. `app2it tasks cancel` ends the call, and your app sees that within seconds. Node goes on unless
you check `res.closed`, as above. In Python, a streaming answer stops at its next line. **What the task already did stays done.**

## What happens when

| If | Then |
|---|---|
| You deploy during a run | The run goes on in the old release |
| A deploy needs a deploy task that you started by hand | The deploy fails. Deploy again when the run has ended |
| app2it itself restarts, for example for an upgrade | The run is marked as interrupted and isn't started again. The app may go on with it |
| The run passes its `timeout` | It counts as failed. The app may go on with it |
| You run a task on a preview that shares the production database | app2it refuses |

## Limits

- One run can take 15 minutes. For more work, stop after a while, end with `done`, and run the task again. Or split the work over a
  [scheduled job](jobs.md).
- The same task runs once at a time on the live app, and once on each preview. Different tasks can run at the same time.
- You can't pass input to a run. Declare a second task, or read what to do from your database.
- app2it keeps the last 64 KB of the answer if the task shows progress, and otherwise the first 64 KB.
- A project can have 10 tasks, including deploy tasks. You can also run a deploy task by hand.
- app2it doesn't try a failed run again.

The [audit log](../operators/README.md) records who started and cancelled each run, and how it ended.
