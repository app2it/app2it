# Getting started

You need git, the `appit` command on your `PATH`, and an API token from the person who runs the platform. Check the CLI with `appit version`. `appit --help` lists every command.

## Log in

On the hosted platform the API is `https://api.apps.example.com`:

```bash
appit login --api-url https://api.apps.example.com
```

Paste the token when asked, or pass `--token`. The CLI checks the token and saves it:

* macOS: `~/Library/Application Support/appit/credentials.json`
* Linux: `~/.config/appit/credentials.json`

The file mode is `0600`. A later command uses this file. `APPIT_API_URL` and `APPIT_TOKEN` override it, which is the way to run the CLI in CI.

`appit tokens create <name>` prints a new token once. Use that for another machine. `appit tokens revoke <id>` stops a token immediately. Revoke anything that might have leaked.

## Create a project

From a git repository (run `git init` first if you do not have one):

```bash
appit init
```

`appit init` creates the project, adds a remote named `appit`, and points git at the credential helper for that host. The slug comes from the directory name. Override it with `--name` and `--slug`.

A slug is the subdomain. It is lowercase letters, digits, and hyphens, from 1 to 63 characters, and cannot start or end with a hyphen. `appit init` rejects an empty slug, a slug that does not match that pattern, and these reserved names: `www`, `api`, `app`, `git`, `admin`, `dashboard`, `docs`, `status`, `mail`, `static`, `assets`, `cdn`, `internal`.

The project's default branch is `main`.

## Deploy

Commit, then push the default branch:

```bash
git push appit main
```

That push stores the commit and queues a deploy. The reply includes the deployment id. It does not wait for the build.

```bash
appit deployments              # recent deploys
appit logs <deployment-id>     # saved build log
appit logs -f --source all     # follow the latest deploy; Ctrl-C stops following
```

`appit deploy` releases a commit that is already pushed. With no arguments that is the tip of `main`. It does not upload uncommitted files. In a terminal it shows progress until the app is live. Press `q`, Esc, or Ctrl-C to leave the view. The deploy keeps running. Outside a terminal the command returns once the deploy is queued. Pass `--wait` in CI so a failed deploy exits non-zero. `--detach` always returns once the deploy is queued.

`--source build` is the build log. `--source runtime` is what the app prints while it is serving, and it is the default for `appit logs -f`. `--source all` is both.

A finished deploy is `READY`, and the deployments list includes its URL. `FAILED` leaves the current release in place. That includes a release that builds but doesn't start: if its first request fails (for example, it doesn't listen within about nine seconds), appit puts the previous release back and the deploy ends `FAILED` with the reason. If the project has never gone live, nothing is served yet. `SKIPPED` means a newer push was already waiting, so this push was not built.

The first deploy of a new project can answer `Application not found` for about a minute after `READY`. The new subdomain is still reaching every CloudFront edge (the deploy log warns about this). Later deploys of the same project switch over without that gap.

## Deploy a specific commit

Any commit you have pushed can be deployed, including a branch that is not `main`:

```bash
git push appit feature
appit deploy feature
appit deploy a1b2c3d    # roll back; a short SHA works inside the git checkout
```

Pushing a branch other than `main` stores the commits and does not deploy them. Only `main` deploys on push, and only while auto-deploy is on. See [Configuration](configuration.md).

## What you will see while it builds

One deploy per project runs at a time. The states are `QUEUED`, `BUILDING`, `DEPLOYING`, then `READY` or `FAILED`.

The platform builds in a Linux arm64 container with Node 24, the same runtime as production. Native addons need a linux-arm64 prebuild. The image has no compiler.

A warning in the build log does not fail the deploy. The line about `process.env.PORT` means the scanner did not find that string in the source you pushed. The app still has to listen on that port. Details are in [Your app](your-app.md).
