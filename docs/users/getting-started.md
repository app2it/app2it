---
title: Getting started
description: Install the CLI, log in, create a project, push, and open the app.
sidebar:
  order: 1
---

You need git, the `app2it` command on your `PATH`, and an API token from the person who runs the platform. Check the CLI with `app2it version`. `app2it --help` lists every command.

## Install the CLI

On macOS or Linux, with [Homebrew](https://brew.sh):

```bash
brew install app2it/tap/app2it
```

Or with the install script. It checks the download against the release's checksums, and installs to `/usr/local/bin`, or to `~/.local/bin` if that isn't writable:

```bash
curl -fsSL https://app2it.com/install.sh | sh
```

You can [read the script](https://app2it.com/install.sh) first. Set `APP2IT_VERSION` to install a particular version, or `APP2IT_INSTALL_DIR` to choose the folder.

### Install by hand

Download the CLI from the [releases page](https://github.com/app2it/app2it/releases). There are builds for macOS and Linux, on both arm64 and amd64. These commands pick the right one, check it against the release's checksums, and install it:

```bash
version=v0.4.1
os=$(uname -s | tr '[:upper:]' '[:lower:]')
arch=$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')
base=https://github.com/app2it/app2it/releases/download/$version

curl -fLO "$base/app2it-$os-$arch"
curl -fLO "$base/SHA256SUMS"
grep " app2it-$os-$arch\$" SHA256SUMS | shasum -a 256 -c - &&
  sudo install -m 0755 "app2it-$os-$arch" /usr/local/bin/app2it
app2it version
```

The checksum line must say `OK`. On Linux without `shasum`, use `sha256sum -c -`.

**To check who made the release too,** install [cosign](https://docs.sigstore.dev/cosign/system_config/installation/) 2.6 or later, download `SHA256SUMS.sigstore.json` from the same release, and run:

```bash
curl -fLO "$base/SHA256SUMS.sigstore.json"
cosign verify-blob --new-bundle-format --bundle SHA256SUMS.sigstore.json \
  --certificate-identity "https://github.com/app2it/app2it/.github/workflows/release.yml@refs/tags/$version" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com SHA256SUMS
```

You can also build it from a checkout of the source, with Go 1.27.5 or later: `CGO_ENABLED=0 go build -trimpath -o app2it ./cmd/app2it`.

To upgrade, run `brew upgrade app2it` or install the newer version the same way. To uninstall, run `brew uninstall app2it` or delete the binary, then delete `credentials.json` (below), and on macOS the `app2it` entry in the Keychain. The CLI talks only to the API URL you log in to; it sends no telemetry.

## Log in

Log in with your platform domain, the one your apps use. Your platform team can tell you what it is. With the example domain `apps.example.com`:

```bash
app2it login apps.example.com
```

The CLI finds the API at `api.apps.example.com`, confirms it's app2it, and remembers it. You can also give the full API address, such as `https://api.apps.example.com`. The console's **Connect the CLI** page shows the exact command for your instance.

If the instance uses single sign-on, login uses it: the CLI prints a link and a code, and you open the link, sign in, check that the code matches, and approve. That login lasts 12 hours; run `app2it login` again when it expires. With single sign-on, the same identity opens the web console at `https://api.<platform domain>/console/`. See [Web console](console.md).

Otherwise, or with `--token`, paste an API token when asked. The CLI checks the token and saves it.

**Where the token goes.** On macOS, the CLI keeps the token in the Keychain. On Linux, it uses the
Secret Service when `secret-tool` is installed and a desktop session is running. Otherwise, such as
on servers and in containers, it keeps the token in `credentials.json`, readable only by you:

* macOS: `~/Library/Application Support/app2it/credentials.json`
* Linux: `~/.config/app2it/credentials.json`

That file always holds the instance's address. A token already saved in the file moves into the
Keychain or Secret Service the next time you run a command. Set `APP2IT_TOKEN_STORE=file` to keep it in
the file.

**Checking where you are.** `app2it info` shows the instance, who you're signed in as and until when, and
the project this folder deploys to. It exits non-zero if you aren't signed in.

**Logging out.** `app2it logout` revokes the token, so it stops working everywhere, and removes it from
this machine. `--keep-token` removes it without revoking it. If you haven't logged in anywhere, commands say so, and tell you to run `app2it login <your platform domain>`.

### Agents and CI

An agent or a CI job can't approve a browser sign-in. Give it its own token, and set two environment variables, which override the saved login:

```bash
app2it tokens create my-agent --expires 720h     # prints the token once
export APP2IT_API_URL=https://api.apps.example.com
export APP2IT_TOKEN=<the token>
```

`app2it tokens revoke <id>` stops a token immediately. Revoke anything that might have leaked.

## Create a project

From a git repository (run `git init` first if you do not have one):

```bash
app2it init
```

`app2it init` creates the project, adds a remote named `app2it`, and points git at the credential helper for that host. The slug comes from the directory name. Override it with `--name` and `--slug`.

A slug is the subdomain. It is lowercase letters, digits, and hyphens, from 1 to 63 characters, and cannot start or end with a hyphen. `app2it init` rejects an empty slug, a slug that does not match that pattern, and these reserved names: `www`, `api`, `app`, `git`, `admin`, `dashboard`, `docs`, `status`, `mail`, `static`, `assets`, `cdn`, `internal`. It also rejects a slug that ends in `-pg`, which is for [single pages](pages.md).

The project's default branch is `main`.

To see whether an app can deploy before you push it, run `app2it check`. It reads the files and changes nothing.

To work on an existing project from another computer, clone it with your app2it sign-in. Git remembers it for that clone:

```bash
git clone -o app2it -c credential.helper= -c 'credential.helper=!app2it git-credential' \
  https://api.<domain>/git/<slug>.git
```

**Only you can open a new app** until you share it, on installations with single sign-on:

```bash
app2it protect grant --user ada@example.com        # one person
app2it protect grant --team support                # a team
app2it protect off --reason "public status page"   # anyone with the link
```

Your installation may require an administrator to approve a public app. The last command then sends the request. See
[App sign-in](app-sign-in.md).

## Deploy

Commit, then push the default branch:

```bash
git push app2it main
```

That push stores the commit and queues a deploy. The reply includes the deployment id. It does not wait for the build, so a push that
succeeds can still fail to deploy. Follow it until it's live:

```bash
app2it deployments --watch     # follow the newest deploy; fails if the deploy fails
app2it deployments              # recent deploys
app2it logs                     # build log of the latest deploy; add an id for another
app2it logs -f --source all     # follow the latest deploy; Ctrl-C stops following
```

`app2it deploy` releases a commit that is already pushed. With no arguments that is the tip of `main`. It does not upload uncommitted files. In a terminal it shows progress until the app is live. Press `q`, Esc, or Ctrl-C to leave the view. The deploy keeps running. Outside a terminal the command returns once the deploy is queued. Pass `--wait` in CI so a failed deploy exits non-zero. `--detach` always returns once the deploy is queued.

`--source build` is the build log. `--source runtime` is what the app prints while it is serving, and it is the default for `app2it logs -f`. `--source all` is both. Each line starts with its time, in your time zone, and the build log says who started the deploy.

A finished deploy is `READY`, and the deployments list includes its URL. `FAILED` leaves the current release in place. That includes a release that builds but doesn't start: if its first request fails (for example, it doesn't listen within about nine seconds), app2it puts the previous release back and the deploy ends `FAILED` with the reason. If the project has never gone live, nothing is served yet. `SKIPPED` means a newer push was already waiting, so this push was not built.

The first deploy of a new project waits until its new address answers reliably, for up to two minutes. Visitors elsewhere can still see `Application not found` for a short time after `READY`, while the address reaches the rest of CloudFront. Later deploys of the same project switch over without that gap.

## Deploy a specific commit

Any commit you have pushed can be deployed, including a branch that is not `main`:

```bash
git push app2it feature
app2it deploy feature
app2it deploy a1b2c3d    # a short SHA works inside the git checkout
```

Pushing a branch other than `main` deploys a private preview of it; see [Previews](previews.md). Only `main` deploys to the live address on push, and only while auto-deploy is on. See [Configuration](configuration.md).

## Roll back

```bash
app2it rollback             # the release before the current one
app2it rollback dep_abc123  # a specific READY deployment (from app2it deployments)
```

Rollback puts an earlier release's bundle back live without rebuilding, usually within a minute. It runs with the project's **current** environment variables and secrets, not the ones it was first deployed with. Running it again keeps going back one release at a time. It asks for confirmation in a terminal; pass `--yes` in scripts.

Rollback turns auto-deploy off, so a push can't put the release you just undid straight back. When the fix is pushed, deploy it with `app2it deploy`, or turn auto-deploy back on with `app2it auto-deploy on`.

Rollback does not undo database changes. A release that migrated the schema stays migrated, so keep migrations backward compatible: add columns and tables first, and remove old ones only in a later release. A rollback doesn't run [deploy tasks](deploy-tasks.md).

A deployment made before rollback support recorded its entry file is rebuilt from its commit instead, which takes as long as a normal deploy.

## What you will see while it builds

One deploy per project runs at a time. The states are `QUEUED`, `BUILDING`, `DEPLOYING`, then `READY` or `FAILED`.

The platform builds on Linux arm64 with the same Node version as production: 24, or [26 if you choose it](your-app.md#node-version). Native addons need a linux-arm64 prebuild. Don't count on a compiler being there.

A warning in the build log does not fail the deploy. The line about `process.env.PORT` means the scanner did not find that string in the source you pushed. The app still has to listen on that port. Details are in [Your app](your-app.md).

## Delete a project

```bash
app2it db destroy --project my-app --confirm my-app   # first, if it has a database
app2it projects delete my-app --confirm my-app --reason "replaced by my-app-v2"
```

Only the project's owner (or an admin) can delete it. Cleanup takes about ten
minutes, and then the name can be used again. To keep a copy first, and to see
what stays in backups, read [Export or delete a project](export-delete.md).
