# Deploy tasks

**Status:** approved December 31, 2026, with the recommended decisions. Built, and tested on a real
installation the same day ([results](#results-on-aws)).

## Problem

An app has no safe moment to change its database. The [database guide](../users/databases.md#or-migrate-after-listen) used to tell
it to start listening and then migrate, so the new release may already have visitors when the migration fails. Every copy
of the app also has to take a lock and check for work each time it starts.

The aim is to run the migration once for each release, before visitors reach it. If it fails, the old release keeps serving.

## Proposal

A project lists its tasks in `app2it.toml`:

```toml
[[tasks]]
name = "migrate"            # lowercase letters, digits, dashes
trigger = "deploy"
path = "/tasks/migrate"     # app2it POSTs here on the new release
timeout = "2m"              # optional; default 1m
```

app2it already starts a new release at a private address before it moves visitors. Tasks run at that point:

```text
build ──► start at the private address ──► run tasks ──► move visitors
                                               │
                                               └─ failed: stop. The old release keeps serving
```

A task is a signed `POST` to the app, exactly like a [scheduled job](../users/jobs.md). The app checks the signature with
the same SDK call, so the SDKs don't change:

```js
app.post('/tasks/migrate', async (req, res) => {
  if (!verifyJob(req.headers, req.originalUrl)) return res.sendStatus(401);
  const applied = await migrate();
  res.send(`applied ${applied.length} migrations`);
});
```

The deploy log shows what happened:

```text
# running task migrate (POST /tasks/migrate, up to 2m)
# task migrate succeeded in 3.4s: applied 2 migrations
```

## Decisions

| | Recommended | Instead of | Why |
|---|---|---|---|
| 1. How a task runs | A signed web call to the new release | Starting a second file, such as `node migrate.js` | Lambda Web Functions import one file and run no commands. Jobs already work this way |
| 2. Verify-first releases | Tasks run when the release reaches its private address, **so before anyone promotes it** | At promotion | The new code needs the new schema to be tested. See [below](#verify-first-changes-production-early) |
| 3. Time limit | 5 minutes for all of a release's tasks together | 15 minutes, as for jobs | A task holds a build slot and the project's next release. Longer work belongs in a [one-off run](#not-included) |
| 4. Previews | Tasks don't run | Running them | Previews share the production database today. They will run once a preview can have its own database |
| 5. Rollback | Tasks don't run | Running the old release's tasks | The database has already moved forward |
| 6. Retries | None | Trying again | app2it can't tell whether half the work was done. Deploy again instead |

### Verify-first changes production early

With `verify-first on` or `app2it deploy --no-traffic`, the private release uses the production database. Its tasks
therefore change that database while the old release is still serving, perhaps for days. That is safe only if the old
release works with the new schema, which every deploy needs for a short time anyway.

Promotion runs no tasks. Only a release whose tasks succeeded can be promoted.

## When tasks run

| Deployment | Tasks |
|---|---|
| Live: a push, or `app2it deploy` | Run at the private address, before visitors move |
| First live deploy of a project | The same. The release goes to the private address first, which today's first deploy skips |
| Verify-first | Run at the private address. The deployment then waits for promotion |
| Promotion | Don't run. They ran before |
| Rollback | Don't run |
| Preview | Don't run. The log says so |

Tasks run one after another, in the order in the file. The first failure stops the rest.

## Success and failure

A 2xx answer within the time limit is success. Anything else fails the deployment:

| What happened | What the log says |
|---|---|
| 401 or 403 | The app refused the signature. Check the path and the SDK call |
| 404 or 405 | The app has no `POST` route at that path |
| Another status | The status, and the start of the answer |
| Too slow | The time limit. **The task may still be running,** because app2it can't stop it |
| app2it restarted | Interrupted. The task may have finished |

After a failure:

- Visitors never reach the new release.
- The private address goes back to the release it had before, so a release waiting for promotion can still be promoted.
- **app2it doesn't undo what the task did.** The guide tells builders to run each migration in a transaction.

A task can run again after a failure, or at the same time as one that timed out. Tasks must therefore be safe to repeat and
must take a lock. The migration example in the database guide already does both.

## Rules for `app2it.toml`

- At most 5 tasks. Names follow the rules for jobs, and a task and a job can't share a name, because the name is signed.
- `trigger` must be `"deploy"`. One-off runs add `"manual"` later.
- `timeout` is from 1 second to 5 minutes, and all deploy tasks together may take 5 minutes.
- Static sites and binaries: a static site can't answer a `POST`, so tasks are refused there. A binary can use them, and
  checks the signature itself.
- A mistake fails the build with a message, before anything is deployed.

An app without tasks behaves as it does today.

## What changes in app2it

- **Access policy.** app2it may call only an app's live address directly. It adds the private `next` address to the policy that
  it already writes for each app. This needs no Terraform change and no new permission in AWS. The call skips CloudFront, so
  its 60-second limit doesn't apply, and neither does app sign-in.
- **Deployer.** A step between warming the release and moving visitors, for live and verify-first targets. On failure it puts
  the previous revision back at the private address.
- **Time limits.** Today one 10-minute limit covers waiting for the project's other release and the deploy itself. Waiting and
  tasks get their own limits, or a slow migration would make the next release time out. The cleanup of deployments
  whose worker died must wait longer too, or it would mark a running one as failed.
- **Request limit.** A release's Lambda timeout covers its longest job. It must cover its longest task as well.
- **Records.** A `task_runs` table holds the deployment, task, start, end, status, error and the first 2 KB of the answer.
  The deployment page shows each task's result, and `app2it deployments` names the tasks that ran. Each run is also an audit
  event, without the answer. Like build logs and job runs, the table's rows go when a deleted project is cleaned up; the
  audit events stay.
- **A project's first release.** app2it used to create the live address in AWS with a project's first release, even for one
  that waits for promotion. Route syncing could then publish it after a restart. The function is now created with the address
  where the release is served first, so a failed task or a waiting release has no live address.
- **Answers are visible.** Everyone who can read the deploy log sees the answer, so the guide says not to put secrets or
  personal data in it.

## Costs

- A deploy takes as long as its tasks. A project without tasks pays nothing.
- **A first deploy with tasks can take about a minute longer,** because the private address is also new to CloudFront.
- A running task holds one of the installation's build slots: one of four with CodeBuild, or the only one otherwise.

## Tests

- **Unit:** the rules above. Order, and stopping at the first failure. Each failure message. No tasks on promotion,
  rollback or a preview. A first deploy. The private address restored after a failure. Time limits while another release
  waits. A restart during a task.
- **The main one:** when a task fails, live traffic never moves.
- **On a real installation,** recorded here: a migration that succeeds, one that fails, one that runs for 4 minutes, a
  verify-first release and its promotion, an unsigned call, and the same with app sign-in turned on. Node and Python.

## Not included

- **One-off runs,** such as a backfill. They are planned next, use the same table, and allow 15 minutes.
- Tasks on previews, until a preview can have its own database.
- Cancelling a running task, or undoing a migration.
- A task that runs after visitors move.

## Results on AWS

Tested December 31, 2026, on a small installation, with temporary Node and Python apps that were deleted afterwards.

| Case | Result |
|---|---|
| First deploy, migration fails | Deploy failed with the app's error in the log. No live address was created: the app's public address answered 404 |
| Next deploy, migration succeeds | Ran in 0.1 s, then the live address was created |
| Migration fails over a live release | The live address kept its revision, and the private address got back the one it had |
| Verify-first, then promote | The task ran at the private address. Promotion moved the same revision and ran no task |
| Rollback | Ran no task |
| A task that takes 4 minutes | Succeeded after 4m0s, so the release's request limit was raised for it |
| Preview as a project's first deploy | Ran no task, and created only the preview's address |
| Remove that only preview, then push the default branch | Lambda allows a function with no endpoints. The private and live addresses were created and the task ran |
| Unsigned calls | 401 from the app at its public address, and 403 from AWS at the endpoints' own addresses |
| App sign-in on | Visitors got 401 and the task still ran |
| Audit log | One event for each of the 8 runs, without the app's answer |

The app sees two leftover signing headers, `x-amz-date` and `x-amz-content-sha256`. AWS removes `Authorization`, and neither header is
secret. Upgrading added the private address to the access policy of each existing app.
