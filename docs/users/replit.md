---
title: Building in Replit
description: Build an app in Replit and publish it to app2it through GitHub.
sidebar:
  order: 12
---

Build the app in Replit. Publish it by pushing to GitHub. app2it builds that
repository and serves the result at `https://<slug>.<platform domain>`.

GitHub is the bridge. Replit already commits and pushes there, and a connected
app2it project deploys from those pushes. Replit's own Deploy button publishes
a separate app on a `*.replit.app` address. Leave that button unused for the
app you want on app2it.

Your platform team has to enable the [GitHub App](github.md) before any of
this works. These examples use the repository `acme/shop` and the platform
domain `apps.example.com`.

## Connect the repository

You need a GitHub repository the Replit workspace can push to, and the
maintainer role on the app2it project.

1. In Replit, connect GitHub from the Git pane, or ask Agent to connect your
   GitHub account and import the repository. Agent pushes through Replit's
   GitHub connection. Give it repository access in that connection. A personal
   access token in the repl is unnecessary.
2. Create the app2it project if it does not exist yet, from a checkout of the
   same repository:

   ```bash
   app2it login apps.example.com
   app2it init --name Shop --slug shop
   ```

3. Point the project at GitHub. `app2it github` prints two lines to add to
   `app2it.toml`; push them to the default branch first:

   ```bash
   app2it github
   app2it github connect acme/shop
   ```

   A maintainer can manage the same connection in the console when this
   installation has a GitHub App.

After this, a push to GitHub is the deploy:

- The default branch deploys to the live address, or waits for
  `app2it promote` when verify-before-switch is on. See
  [Previews](previews.md).
- Every other branch builds a private preview. Deleting the branch removes
  the preview. Pull requests from forks get no preview.
- GitHub shows a commit status (`app2it`, `app2it/next`, or `app2it/preview`)
  and one pull-request comment naming the preview host. Open it with
  `app2it preview url <branch>`.

`git push app2it` is refused while the project is connected.
`app2it github disconnect` returns the project to the app2it remote.

Several projects can connect to one repository. For a monorepo, set each
project's subdirectory with `app2it root-dir` before connecting. See
[Configuration](configuration.md#monorepos).

## Make the app something app2it can run

Replit will happily build an app that only runs inside Replit. app2it runs
one Node 24 or 26 process on linux/arm64, or a [Python app](python.md), a static site, or a linux/arm64
binary. The full contract is in [Your app](your-app.md). The rules that
Replit projects miss most often:

- The platform imports one file. It does not run a shell command. `"start"`
  in `package.json` is exactly `node <file>`, or `app2it.toml` sets
  `[run] entry` to a file the build creates, such as `dist/server.js`.
- That file calls `listen` while it is being imported, on `0.0.0.0` and
  `process.env.PORT`. The committed source contains the text
  `process.env.PORT`. The import has about nine seconds. Connect to the
  database after `listen` returns.
- `/` answers, and it does not return 502 or 504.
- The repository has a lockfile. The package manager is npm, pnpm, or yarn
  with `nodeLinker: node-modules`. Packages the running server imports are
  in `dependencies`.
- The server reads each request body to the end before it writes the
  response. WebSockets are unavailable. A long response can stream,
  including server-sent events. A request lasts 30 seconds unless your
  platform team has raised that limit.
- `.replit` can stay, so Run still works in Replit. app2it does not read it.

Flask, FastAPI and Django programs can deploy as [Python apps](python.md), if
your platform team allows them. Streamlit programs can't: they need
WebSockets. Nix packages, Replit DB, Replit Auth, and Replit Object Storage
exist only in Replit. On app2it, data is the [project database](databases.md),
sign-in is [app sign-in](app-sign-in.md), files that must survive a restart
go in the database or in object storage your app reaches over HTTPS, and
repeating work is a [scheduled job](jobs.md).

### Tell Agent the rules

A one-off chat prompt applies to that conversation. Put the standing rule in
the Replit workspace, and the detail in a skill.

In **Workspace Settings → Customization**, add a custom instruction:

```text
Production hosting is app2it. When creating, changing, or publishing an app, follow the app2it skill. Publish by pushing to GitHub. Leave Replit Deploy unused.
```

Then add a workspace skill and set members to **Required**, so every project
in the workspace can load it. Agent reads the name and description on each
turn and loads the body when the task matches, so the description has to say
when it applies. Save this as `/.agents/skills/app2it/SKILL.md` in the
repository too. Replit brings skills in the repo along with the code.

```markdown
---
name: app2it
description: Build and change a Node app that app2it can deploy from GitHub. Use when creating an app, adding a server, a database, sign-in, or a background task, or when the user asks to publish, deploy, or ship.
---

# Deploy this app on app2it

The production host is app2it. GitHub is the bridge. Pushing the connected
repository's default branch publishes to the live app2it address. Other
branches publish private previews. Replit Deploy publishes a different host.
Do not run it, and do not add an `app2it` git remote while GitHub is connected.

## The process

Ship one of these:

- A Node 24 or 26 server. `"start"` is exactly `node <file>`, or `app2it.toml`
  sets `[run] entry` to a file the build creates.
- A static site: `index.html` at the root, or a build with
  `[static] dir` (and `spa = true` for client-side routing).
- A linux/arm64 binary named by `[run] binary`, listening on
  `0.0.0.0` and `PORT`. The build image contains Node only, so commit
  the binary from CI.

The Node entry calls `listen` during import, on `0.0.0.0` and
`process.env.PORT`. Keep the text `process.env.PORT` in a committed
source file. Finish the import within about nine seconds. Open database
connections after `listen` returns. `/` returns a normal status, never
502 or 504. Read a request body to the end before writing the response.

Commit a lockfile. Use npm, pnpm, or yarn with `nodeLinker: node-modules`.
Runtime imports belong in `dependencies`. Unknown keys in `app2it.toml`
fail the build. Leave `PORT` and names starting with `AWS_` out of the
environment.

## Data, people, and secrets

- Persistence is Postgres. Set `[database] enabled = true` and read
  `DATABASE_URL` at runtime. The database is created once and kept
  across deploys. Migrate in a [deploy task](deploy-tasks.md).
- Company sign-in uses `@app2it/auth`. Turning protection on is a
  separate step in app2it.
- Put secrets in app2it with `app2it env set --secret`. Replit Secrets
  stay in Replit. Never commit a key.
- Call model providers over HTTPS from a route. Stream with
  server-sent events. Each chat turn is its own request.
- Repeating work is a `[[jobs]]` entry: app2it POSTs to a path on the
  live app. There is no worker process.
- WebSockets are unavailable. The disk does not keep writes.

## Stay inside this shape

The running app does not use Replit DB, Replit Auth, Replit Object
Storage, Nix, bun, or Yarn Plug'n'Play. A Flask or Streamlit server can
exist for the Replit preview. It is not the process app2it imports.
`.replit` may keep the Replit Run button working. app2it ignores it.
```

Start new apps from a repository that already contains this skill, a
`server.js` that listens as above, a `package.json`, and a lockfile. Agent
keeps an existing shape more reliably than it invents one.

## Publish

Commit in Replit and push the default branch to GitHub. Ask Agent to open
the pull request when the change should be reviewed first. Merging that
request to the default branch is the production push.

Watch the `app2it` commit status on GitHub, or run `app2it deployments` and
`app2it logs -f`. A failed build leaves the previous release in place. A
`CHECKS_FAILED` status means a deploy check found something to fix, often a
secret in the source. Move it to `app2it env set --secret` and push again.

The live URL is `https://<slug>.<platform domain>`. `app2it deployments`
prints it once the deployment is ready.

## Secrets, the database, and sign-in

Replit Secrets are available in the repl. They are not copied to app2it.
Set the same keys on the project:

```bash
app2it env set --secret OPENAI_API_KEY
app2it deploy
```

Environment changes apply on the next deploy. `PORT` is reserved. The
platform sets it to `3000`.

To give the app a database, add this and push:

```toml
[database]
enabled = true
```

The first build that contains it creates the database. Later builds keep
the data. Details, TLS, and migrations are in [Databases](databases.md).

To require company sign-in, a project owner turns on protection and grants
access. The app reads the signed-in user with `@app2it/auth`. See
[App sign-in](app-sign-in.md).

## A project that is not on GitHub

`app2it init` adds a remote named `app2it`. Pushing its default branch
deploys the same way. From a shell that cannot complete a browser login,
including a repl, set `APP2IT_API_URL` and `APP2IT_TOKEN` from
`app2it tokens create`. See [Getting started](getting-started.md#agents-and-ci).

Use that path when the app has no GitHub repository. For a Replit app,
connect GitHub and use `app2it github connect`.
