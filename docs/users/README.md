# Using app2it

These pages are for people who deploy applications. They assume someone else runs the platform and has given you an API token.

If you are changing app2it itself, use [Developing app2it](../DEVELOPMENT.md) instead. To install and run the platform, see [Installing app2it](../operators/install.md).

| Guide | What it covers |
| --- | --- |
| [Getting started](getting-started.md) | Install the CLI, log in, create a project, push, and open the app |
| [Web console](console.md) | Sign in with SSO and manage projects, deploys, access, and administration in the browser |
| [Your app](your-app.md) | The Node server the platform runs, `package.json`, and `app2it.toml` |
| [Databases](databases.md) | The project Postgres database, TLS, and how to migrate and seed |
| [Configuration](configuration.md) | Environment variables, tokens, and when a push deploys |
| [Previews](previews.md) | Branch previews, private links, and verify-before-switch with `app2it promote` |
| [Cold starts and cost](cold-starts.md) | What happens to a quiet app, the cold and warm timings app2it reports, and idle cost |
| [Scheduled jobs](jobs.md) | Cron schedules that call your app, signature checks, and run history |
| [GitHub](github.md) | Deploying from a connected GitHub repository, commit statuses and pull request comments |
| [Usage](usage.md) | Requests, errors, people, deployments and estimated cost for a deployed app |
| [App2it sign-in](app-sign-in.md) | Requiring single sign-on in front of an app, granting access, and reading the signed-in user with the SDK |

Working examples of each shape (a single HTML page, a build step, a todo list with Postgres, and a video page with Postgres) are in the `appit-test-apps` folder next to this repository (`~/Work/code/ai-tools/appit-test-apps`). Each app there is its own Git repository, because app2it deploys a whole repository from its root.

## If a deploy check stops your deploy

Your platform team can require checks before an app goes live. If one fails, the deployment shows `CHECKS_FAILED`, and its log says what to fix. For example, a key in your code should move to `app2it env set --secret`, and it should be replaced if it was ever shared. Push again once it's fixed. If you think the check is wrong, ask a platform admin.

## What a deploy does

You push a git commit. app2it installs dependencies, runs your build, and publishes one Node process. That process is an ordinary HTTP server. It listens on the port in `PORT`, which the platform sets to `3000`.

The public address is `https://<slug>.<platform domain>`, where the platform domain is the one your platform team installed app2it with (these guides use `apps.example.com`). There is one public address per project; branch previews and releases awaiting `app2it promote` get private addresses ([Previews](previews.md)). Custom domains are not available. `app2it deployments` prints the URL after a deploy is live.

Git is HTTPS only. `app2it init` stores your token in a credential helper, so `git push app2it main` does not use an SSH key.
