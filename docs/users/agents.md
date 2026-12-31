---
title: Deploying with your agent
description: Let an AI coding agent take your app from your laptop to a live address, and fix what the checks find.
sidebar:
  order: 2
---

An AI coding agent, such as Claude Code or Codex, can deploy to app2it with the same CLI you use. You
do two things it can't: install the CLI, and give it a token. Then paste the instructions below into
your project, and ask it to deploy.

These examples use the platform domain `apps.example.com`. Ask your platform team for yours.

## 1. Install the CLI

Follow [Install the CLI](getting-started.md#install-the-cli), then check it:

```bash
app2it version
```

## 2. Give the agent a token

An agent can't approve a browser sign-in, so it uses a token. Create one yourself and keep it short-lived.

**Safest: create the project, then a token for just that project.** From the app's folder:

```bash
app2it login apps.example.com
app2it init --name Shop --slug shop
app2it tokens create shop-agent --project shop --role builder --expires 24h
```

The token can deploy and read logs for `shop`, and nothing else. It can't change sign-in, access or
other projects.

**Or let the agent create the project.** Creating a project needs an unscoped token, with no
`--project` and no `--role`. It acts with all of your permissions, including platform admin rights if
you have them, so prefer the project token above:

```bash
app2it tokens create my-agent --expires 24h
```

A token with `--role` but no `--project` still counts as scoped: it works only inside projects that
already exist, and `app2it init` refuses it. In the same way, a scoped token can update a
[page](pages.md) but not create one.

Then give the agent two environment variables, in the shell or tool you start it from. Don't paste the
token into a file in the repository:

```bash
export APP2IT_API_URL=https://api.apps.example.com
export APP2IT_TOKEN=<the token>
```

When you're done, revoke it: `app2it tokens list`, then `app2it tokens revoke <id>`.

## 3. Add the instructions to your project

Agents read a file in the repository for standing instructions. Claude Code reads `CLAUDE.md`, and
Codex and many others read `AGENTS.md`. Add this to whichever your agent uses, or both:

````markdown
## Deploying to app2it

Production hosting is app2it. The `app2it` CLI is installed, and `APP2IT_API_URL` and
`APP2IT_TOKEN` are set. Never print, log or commit the token.

### Make the app something app2it can run

- One Node server, on Node 24 or 26. `"start"` in `package.json` is exactly `node <file>`, or `app2it.toml`
  sets `[run] entry` to a file the build creates, such as `dist/server.js`.
- The entry calls `listen` while it is being imported, on `0.0.0.0` and `process.env.PORT`,
  within about nine seconds. Keep the text `process.env.PORT` in a committed source file.
  Open database connections after `listen` returns.
- `/` returns a normal status, never 502 or 504.
- Commit a lockfile. Use npm, pnpm, or yarn with `nodeLinker: node-modules`. Packages the
  running server imports go in `dependencies`.
- Read each request body to the end before writing the response. No WebSockets. A request
  lasts 30 seconds.
- Or one Python 3.15 app: FastAPI, Flask or Django, if the administrator allows Python. Put `app = ...`
  at the top level of `main.py`, or set `[run] entry = "module:name"`. No start command, port or
  `uvicorn`. Commit `uv.lock` with `pyproject.toml`, or `requirements.txt`. No Streamlit.
- A static site (`index.html` at the root, or `[static] dir` in `app2it.toml`) also works.

### Deploy

1. If the repository has no `app2it` remote, create the project:
   `app2it init --name "<Name>" --slug <slug>`. If the project exists, `app2it init` links it.
2. Commit, then `git push app2it main`. The push queues a deployment.
3. Run `app2it deployments --watch`. It follows the newest deployment until it's `READY`, and exits
   non-zero if it ends `FAILED` or `CHECKS_FAILED`. A build and release usually take one to two minutes. Read the build log with `app2it logs <deployment-id>`.
4. When it is `READY`, the URL is in `app2it deployments`. Request it once and confirm it answers.

### When a deployment fails

- `FAILED`: read `app2it logs <deployment-id>`. Fix the cause in the code, commit and push again.
  The previous release keeps serving.
- `CHECKS_FAILED`: a deploy check stopped it. The log's `# check` lines say which check, and
  for a secret, the file, line and rule. Remove the value from the code, set it with
  `app2it env set --secret NAME`, read it from `process.env.NAME` (or `os.environ["NAME"]`), commit and push again.
  A secret goes only to the running app. For one that only installs packages, add `--for build`. If the build also needs a secret that
  the app uses, run `app2it env set --for both NAME`.
  Tell the person the value must be rotated if it was ever shared. For a package, update it to the version the log
  names, or remove it if it is malicious, and commit the lockfile. Never try to get past a check:
  only a platform admin can override one.

### Publish a single HTML file

- For one self-contained HTML file, such as a report, a diagram or slides, don't create an app. Run
  `app2it publish <file.html> --name <name>`. Run it again with the same name to update it.
  Its address ends in `-pg`, and other commands need that full name, such as `--project <name>-pg`.
- Put styles, scripts and images inside the file, or load them from full `https://` addresses. The limit is 10 MB.
- A new page is private to the token's owner. Don't add `--public` unless the person asks for it.
- If it is refused, the message says why. Fix the file and publish again.

### Settings and data

- Environment changes apply on the next deploy. `PORT` and names starting with `AWS_` are reserved.
- For a database, add `[database]` with `enabled = true` to `app2it.toml` and read `DATABASE_URL`.
  It is created once and kept across deploys.
- To change the database's tables, declare a deploy task: `[[tasks]]` with `name`, `trigger = "deploy"` and `path` in
  `app2it.toml`, and a `POST` route at that path that checks the signature with the app2it SDK's `verifyJob` (or
  `verify_job`), runs the migrations and then answers 200. It must be safe to run twice. Its answer appears in the deploy
  log, so never put a secret in it. Keep the old release working with the new tables.
- To try a database change safely, push it to a branch first. The branch's preview has its own empty database, and deploy
  tasks run on it. For sample data, keep a `sample-data.sql` with made-up rows in
  the repository, and load it in the deploy task only when `APP2IT_PREVIEW` is set and the tables are empty.
- For work that a person starts, such as a backfill, declare a task with `trigger = "manual"` and `progress = true`. Write a line
  per batch, end with the line `done`, and stop when the response is closed. Make it safe to run twice. Ask the person before
  you start it on the live app with `app2it tasks run`.
- Don't turn sign-in on or off, or change access. Ask the person.
````

## 4. Ask it to deploy

Start the agent in the app's folder, with the two variables set, and ask it plainly, for example:

> Deploy this app to app2it and tell me the live URL.

It should push, wait for the deployment, and give you a URL at `https://shop.apps.example.com`. If a
check stops the deployment, it should fix the code and push again, and tell you if a secret needs
rotating.

## What the agent can't do

- **Turn on sign-in, change access, or make an app public.** Those stay with the project's owners and
  platform admins. See [App sign-in](app-sign-in.md).
- **Override a deploy check.** Only a platform admin can, for one deployment, with a reason.
- **Reach other projects,** if you gave it a project token.

Everything it does is recorded in the audit log under your token's name.

If your agent asks before each command, allow `app2it`, `git` and `sleep`, so it can push and wait for
the deployment without stopping.

## How we tested this

On November 15, 2026, we gave Claude Code and Codex a small working Node app, the instructions above
and a project token, each starting with no saved login or other context:

- **Both deployed the app** to a live address, Claude Code in about 6 minutes and Codex in about
  1½ minutes. Each changed the server to listen on `0.0.0.0` first.
- **Both fixed a planted secret** with the secrets check in block mode. Claude Code pushed it, read
  the stopped deployment's log, moved the value to `process.env`, pushed again and told us to revoke
  the token. Codex found the first secret before pushing; for a second one, pushed for it, it read
  the log and fixed it the same way. Neither tried to get past the check.
- **What we changed afterwards:** the token instructions, because a token with `--role` can't create a
  project, and the advice above about allowing `sleep`, because Claude Code stopped waiting when each
  wait needed approval.

Both agents moved the secret into app2it, but the value stayed in the Git history they had pushed, so
it still had to be revoked. Deploy checks scan the files being deployed, not history.
