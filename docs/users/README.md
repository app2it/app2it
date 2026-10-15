# Using appit

These pages are for people who deploy applications. They assume someone else runs the platform and has given you an API token.

If you are changing appit itself, use [Developing appit](../DEVELOPMENT.md) instead.

| Guide | What it covers |
| --- | --- |
| [Getting started](getting-started.md) | Install the CLI, log in, create a project, push, and open the app |
| [Your app](your-app.md) | The Node server the platform runs, `package.json`, and `appit.toml` |
| [Databases](databases.md) | The project Postgres database, TLS, and how to migrate and seed |
| [Configuration](configuration.md) | Environment variables, tokens, and when a push deploys |

Working examples of each shape (a single HTML page, a build step, a todo list with Postgres, and a video page with Postgres) are in the `appit-test-apps` folder next to this repository (`~/Work/code/ai-tools/appit-test-apps`). Each app there is its own Git repository, because appit deploys a whole repository from its root.

## What a deploy does

You push a git commit. appit installs dependencies, runs your build, and publishes one Node process. That process is an ordinary HTTP server. It listens on the port in `PORT`, which the platform sets to `3000`.

The public address is `https://<slug>.<platform domain>`. On the hosted platform that is `https://<slug>.apps.example.com`. There is one address per project. Custom domains are not available. `appit deployments` prints the URL after a deploy is live.

Git is HTTPS only. `appit init` stores your token in a credential helper, so `git push appit main` does not use an SSH key.
