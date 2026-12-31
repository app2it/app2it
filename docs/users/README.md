---
title: Using app2it
description: Guides for people who build and deploy apps on app2it.
sidebar:
  order: 0
---

These pages are for people who deploy applications. They assume someone else runs the platform and has given you an API token. To install and run the platform, see [the administrator guides](../operators/README.md).

| Guide | What it covers |
| --- | --- |
| [Getting started](getting-started.md) | Install the CLI, log in, create a project, push, and open the app |
| [Deploying with your agent](agents.md) | Letting an AI coding agent deploy with a token, the app2it skill, checking an app before you deploy, and what an agent can't do |
| [Web console](console.md) | Sign in with SSO and manage projects, deploys, access, and administration in the browser |
| [Single pages](pages.md) | Putting one HTML file online with one command, without Git or a build |
| [Python apps](python.md) | FastAPI, Flask and Django: entry point, packages and database |
| [Your app](your-app.md) | The Node server the platform runs, `package.json`, and `app2it.toml` |
| [Databases](databases.md) | The project Postgres database, TLS, and how to migrate and seed |
| [Configuration](configuration.md) | Environment variables, tokens, and when a push deploys |
| [Private packages](private-packages.md) | Installing from a private npm or Python registry, with a token that only the build gets |
| [Previews](previews.md) | Branch previews, private links, and verify-before-switch with `app2it promote` |
| [Sample data for previews](sample-data.md) | Filling a branch preview's empty database with made-up data |
| [Cold starts and cost](cold-starts.md) | What happens to a quiet app, the cold and warm timings app2it reports, and idle cost |
| [Deploy tasks](deploy-tasks.md) | Running a migration on a new release before visitors reach it |
| [One-off runs](one-off-runs.md) | Running a backfill or a repair by hand, and following it |
| [Scheduled jobs](jobs.md) | Cron schedules that call your app, signature checks, and run history |
| [Maintenance and turning an app off](out-of-service.md) | Showing a holding page during planned work, or turning an app off without deleting it |
| [GitHub](github.md) | Deploying from a connected GitHub repository, commit statuses and pull request comments |
| [Replit](replit.md) | Building in Replit and publishing to app2it through GitHub |
| [Usage](usage.md) | Requests, errors, people, deployments and estimated cost for a deployed app |
| [Export or delete a project](export-delete.md) | Taking a copy of the code, database and settings, and what deleting removes |
| [App sign-in](app-sign-in.md) | Requiring single sign-on in front of an app, granting access, and reading the signed-in user with the SDK |

## If a deploy check stops your deploy

Your platform team can require checks before an app goes live. If one fails, the deployment shows `CHECKS_FAILED`, and its log says what to fix. For example, a key in your code should move to `app2it env set --secret`, and it should be replaced if it was ever shared. For a vulnerable package, update it, for example with `npm update <package>` or `uv lock --upgrade-package <package>`, and commit the lockfile. Push again once it's fixed. If you think the check is wrong, ask a platform admin.

## If your live app has a vulnerable package

app2it also checks the packages of live apps every day, because most problems become known after a deploy. It never stops
your app. If it finds a known malicious package, or a critical vulnerability that has a fix, the project's page shows it, and so does:

```bash
app2it checks
```

Update the package as above, commit the lockfile and deploy. The notice goes within about 10 minutes of the deploy.
app2it doesn't send you a message, so look now and then.

## What a deploy does

You push a git commit. app2it installs dependencies, runs your build, and publishes one Node process. That process is an ordinary HTTP server. It listens on the port in `PORT`, which the platform sets to `3000`.

The public address is `https://<slug>.<platform domain>`, where the platform domain is the one your platform team installed app2it with (these guides use `apps.example.com`). There is one public address per project; branch previews and releases awaiting `app2it promote` get private addresses ([Previews](previews.md)). Custom domains are not available. `app2it deployments` prints the URL after a deploy is live.

Git is HTTPS only. `app2it init` stores your token in a credential helper, so `git push app2it main` does not use an SSH key.
