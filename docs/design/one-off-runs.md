# One-off runs

**Status:** built for v0.5.0 (December 31, 2026) and [tested on AWS](#aws-results) the same day. The maintainer asked for the rest of
v0.5.0 to be finished and hasn't reviewed this design separately.

## Problem

Some work should run once, when a person decides: a data fix, a backfill, rebuilding a search index. Today a builder can:

- **Add a job with a schedule that never comes,** and start it with `app2it jobs run`. It works, but it's a trick, and the
  history keeps no answer from the app.
- **Make it a [deploy task](deploy-tasks.md).** It then runs on every deploy, holds up the release, and has 5 minutes at most.
- **Run a script on their own computer** with the production database's address. app2it has no record of it, and the password leaves
  the platform.

## Proposal

A task with `trigger = "manual"` runs only when someone starts it:

```toml
[[tasks]]
name = "backfill"
trigger = "manual"
path = "/tasks/backfill"
timeout = "10m"          # default 1m, at most 15m
```

```bash
app2it tasks                          # the live release's tasks, and each one's last run
app2it tasks run backfill             # runs it on the live app and shows its progress
app2it tasks run backfill --branch new-prices    # the same on a branch's preview
app2it tasks runs [task]              # recent runs
app2it tasks cancel <run>
```

It's the same signed `POST` as a job or a deploy task, so apps check it with the same SDK call. The command is `tasks`, like `jobs`;
`task` works too.

### Progress

The app can write lines while it works. They appear in the terminal as they arrive:

```js
app.post('/tasks/backfill', async (req, res) => {
  if (!verifyJob(req.headers, req.originalUrl)) return res.sendStatus(401);
  for await (const batch of customers()) {
    if (res.closed) return;
    await fix(batch);
    res.write(`fixed ${batch.length} customers\n`);
  }
  res.end('done\n');
});
```

**Once the app writes its first line, its status is already sent as 200,** so an answer that breaks off looks like one that ended. A task
with `progress = true` must therefore end with the line `done`. Without it, app2it records the run as failed. An app that answers once
at the end can use a 500 as usual.

## Rules

- **Who:** the project's builders and owners, as for `jobs run`. A builder's token works too, including an agent's.
- **Which code:** the live release at the moment the run starts. A deploy during the run doesn't move it. With `--branch`, the
  preview's release, and only if the preview has its own database, as for deploy tasks.
- **Which tasks:** a deploy task can also be started by hand. A manual task never runs on a deploy.
- **One at a time:** a task that is still running can't be started again. Different tasks can run together.
- **It belongs to app2it, not the terminal.** Ctrl-C stops watching, and the run goes on. `--detach` doesn't watch at all.
- **`tasks run` fails if the task fails,** so a script can rely on it.
- **At most 10 tasks** in the file, instead of 5. The deploy tasks among them still share 5 minutes.

### Stopping a run

app2it can't stop code in a running app. `tasks cancel` ends the call and records who cancelled. Whether the app notices depends on
AWS, which the test below settles:

- **If the app sees the connection close,** the guide shows how to stop at the next batch.
- **If it doesn't,** the command says that the work may go on until the task's time limit.

The same is true when a run passes its time limit, or when app2it restarts, for example during an upgrade: the run is recorded as
interrupted and isn't started again. Tasks must therefore be safe to repeat, and take a lock.

## Records

Each run keeps who started it, the release, the branch, start, end, result, and the last 64 KB of the answer. The audit log gets an
event when a run starts, is cancelled and ends, without the answer. Project viewers can read answers, so the guide says to leave out
secrets and personal data. Nothing deletes these records, and they stay when the project is deleted.

## Changes

- **`app2it.toml`:** `manual` as a trigger, with its own time limit. A release's request limit covers its longest task, as today.
- **Store:** the declared tasks on each deployment, also after a rollback; who, branch and cancellation on `task_runs`.
- **Runner:** the scheduler's rule against overlap, and reading the answer as it arrives.
- **API and CLI:** list, start, read and cancel.
- **Console:** tasks and their runs on the Jobs tab, with a start button for builders.

There's no Terraform change, and no new permission.

## Prove first

On the demo, with a temporary app, before building the rest:

1. **Progress:** do lines arrive while the app works, for several minutes, or only at the end?
2. **Closing the call:** does the app notice, in Node and in Python?

If lines don't arrive, runs show the answer at the end, and the app's own log shows progress with `app2it logs -f`.

## AWS results

On the demo, December 31, 2026, with a Node app:

| Test | Result |
|---|---|
| A run of 5 minutes, one line every 5 seconds | Lines arrived as they were written. Succeeded |
| A deploy during that run | The new release went live, and the run went on in the old one until it ended |
| An answer of 500 | Failed, with the status and the app's message |
| The connection broken after two lines | Failed, because the last line isn't `done` |
| Starting a task that is still running | Refused |
| Cancelling | The run ended at once. The app noticed within about 4 seconds, by checking `res.closed` |
| Two tasks on a preview with its own database | One succeeded and one failed, as they should |

## Not included

- **Input for a run,** such as a customer number. It would need the signature to cover it, and it would stay in the records. Until
  then, put the values in the code, where a commit shows what ran.
- **Runs longer than 15 minutes,** which is Lambda's limit. Do the work in parts, and start it again until nothing is left.
- **A shell or a command in the running app.** The platform runs one web server and no commands.
- **Automatic retries.**

## Tests

- **Automated:** the rules above; a run that fails before and after its first line; overlap; cancel; a restart; a rollback; roles; a
  preview with a shared database.
- **On AWS:** a run of several minutes with progress, a failure, a cancel, a deploy during a run, and a run on a preview.

## Decisions to make

| Decision | Recommendation |
|---|---|
| Who may start a run? | Builders and owners, as for jobs |
| Longest run | 15 minutes |
| Input for a run | Not at first |
| Runs on previews | Yes, if the preview has its own database, so a backfill can be tried on sample data |
| Same task twice at once | Refuse the second |
| Cancel | Include it, and say plainly that the app may keep working |
