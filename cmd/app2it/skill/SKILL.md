---
name: app2it
description: Build, check and deploy web apps and single HTML pages on app2it, the company's private app platform. Use when asked to deploy, publish, host or ship an app here, to fix a failed app2it deployment, to read its logs, or when a repository has an app2it.toml or an app2it Git remote.
---

# Deploying to app2it

Production hosting is app2it, through the `app2it` CLI. You are signed in with `APP2IT_API_URL` and `APP2IT_TOKEN`, or
with the person's own login. **Never print, log or commit a token.** If `app2it info` says you aren't signed in, ask
the person. Don't create a token yourself.

## Make the app something app2it can run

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

## Deploy

1. Run `app2it check`. It reads the files and runs nothing. Fix every `problem:` line, and read each `warning:`. It can't see
   whether the build passes or the app starts.
2. If the repository has no `app2it` remote, create the project:
   `app2it init --name "<Name>" --slug <slug>`. If the project exists, `app2it init` links it.
3. Commit, then `git push app2it main`. The push queues a deployment.
4. Run `app2it deployments --watch`. It follows the newest deployment until it's `READY`, and exits
   non-zero if it ends `FAILED` or `CHECKS_FAILED`. A build and release usually take one to two minutes. Read the build log with `app2it logs <deployment-id>`.
5. When it is `READY`, the URL is in `app2it deployments`. Request it once and confirm it answers.

## When a deployment fails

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
- To put an earlier release back, run `app2it rollback --yes`. Ask the person first. It doesn't undo database changes.

## Publish a single HTML file

- For one self-contained HTML file, such as a report, a diagram or slides, don't create an app. Run
  `app2it publish <file.html> --name <name>`. Run it again with the same name to update it.
  Its address ends in `-pg`, and other commands need that full name, such as `--project <name>-pg`.
- Put styles, scripts and images inside the file, or load them from full `https://` addresses. The limit is 10 MB.
- A new page is private to the token's owner. Don't add `--public` unless the person asks for it.
- If it is refused, the message says why. Fix the file and publish again.

## Settings and data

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
- `app2it maintenance on` and `app2it disable` take the app away from its visitors. Run them only if the person asks for it. Visitors
  read the maintenance reason, so put nothing private in it.
- Don't turn sign-in on or off, or change access. Ask the person.
