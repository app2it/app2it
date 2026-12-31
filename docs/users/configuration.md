---
title: Configuration
description: Environment variables, secrets, tokens, and when a push deploys.
sidebar:
  order: 3
---

Project settings travel with the project, not with a single deploy. Changing them does not affect the app that is already live. Run `app2it deploy` after a change. Most commands accept `--project <slug>`. From a checkout whose `app2it` remote points at the project, you can leave it off. `APP2IT_PROJECT` is the other way to choose a project.

## Environment variables

```bash
app2it env set API_BASE=https://example.com
app2it env set --secret STRIPE_KEY          # prompts, so the value stays out of shell history
app2it env set --secret --for build NPM_TOKEN   # only the build gets it
app2it env list                              # secret values are hidden
app2it env unset API_BASE
```

`list` is also `ls`. `unset` is also `rm`.

A secret is write-only. After `set --secret`, the platform will show the name and never the value.

### Where a variable goes

`--for` says who gets it:

| `--for` | Build | Running app | Default for |
|---|---|---|---|
| `build` | Yes | No | |
| `app` | No | Yes | New secrets |
| `both` | Yes | Yes | New plain variables |

- **Use `build` for a token that only installs packages.** See [private packages](private-packages.md).
- **Use `both` if your framework reads a secret while it builds.** The build log lists the secrets that the build didn't get.
- **To move a variable,** leave out the value: `app2it env set --for both STRIPE_KEY`. A new value without `--for` stays where the old one was.

app2it replaces a secret's value in the build log with its name, such as `[NPM_TOKEN]`. If a build-only secret ends up in the
release's files, the deploy stops. Both look for the exact value, so they miss one that your build encodes or splits, and they skip
values shorter than 8 characters. Your app's own log isn't filtered.

To stop a build when a variable is missing, list it in `app2it.toml`:

```toml
[build]
secrets = ["NPM_TOKEN"]
```

### Names and limits

Names are letters, digits, and underscores, and cannot start with a digit. Limits are 128 characters for a name, 32 KiB for a value, 200 variables, and 64 KiB across all values. A batch is checked as a whole. One bad entry writes nothing.

`PORT` is reserved. The platform sets it to `3000`. Names that start with `AWS_` are reserved for Lambda.

Names that start with `APP2IT_` are reserved too. app2it sets `APP2IT_PROJECT_ID`, `APP2IT_ISSUER` and `APP2IT_JWKS_URL` on every deployment, so an app using [app2it sign-in](app-sign-in.md) needs no configuration. A [branch preview](previews.md) also gets `APP2IT_PREVIEW`, the name of its branch.

`NODE_ENV` is set to `production` for you. Set it yourself only when you want a different value. That value replaces the default.

On the hosted platform, a managed database also sets `NODE_EXTRA_CA_CERTS` and `PGSSLROOTCERT`. Leave them unset unless you are supplying your own trust bundle. See [Databases](databases.md).

## When a push deploys

Auto-deploy is on by default. A push to `main` builds and releases.

```bash
app2it auto-deploy          # print the current setting
app2it auto-deploy off      # pushes store commits; nothing goes live
app2it auto-deploy on
```

With auto-deploy off, the push reply tells you to run `app2it deploy <sha>`. `app2it deploy` always deploys the commit you name, including when auto-deploy is off. Use that after `app2it env set` and after `app2it db create`. `app2it rollback` turns auto-deploy off; see [Roll back](getting-started.md#roll-back).

Pushing a branch other than `main` deploys a private preview of it, whatever the auto-deploy setting; see [Previews](previews.md). `app2it deploy <branch>` releases a branch you have already pushed to the live address.

With `app2it verify-first on`, every deploy, pushes to `main` included, waits at the private `<project>--next` host until `app2it promote`.

If several pushes to the same branch queue up, the platform builds the newest push and marks the older queued pushes of that branch `SKIPPED`. A deploy you started with `app2it deploy` is not skipped that way.

## Tokens

The token from `app2it login` is the one git uses. Create a separate token for CI or a second computer, and revoke it when that use is over.

```bash
app2it tokens list
app2it tokens create ci
app2it tokens revoke <id>
```

Give a token only what it needs. A **scoped** token works only with the
projects you name, at most with the role you give it, and cannot manage tokens
or anything outside those projects:

```bash
app2it tokens create ci --project my-app --role builder --expires 720h
```

**A new token lasts 90 days** unless you choose with `--expires`: up to 8784 hours (366 days), or `never`. Your
administrator can set a shorter limit, which also rules out `never`. `app2it tokens list` shows when each one expires.
Replace a token used by CI before then, because its jobs start to fail when it stops working.

If your installation has no single sign-on, an unscoped token is how you sign in, so it doesn't expire unless you ask.

For a team's shared pipeline, ask an organization owner for a **service
account** instead of using a personal token ([Organizations, teams and access](../operators/access.md#tokens-for-ci)).

In CI, export the token instead of writing the credentials file:

```bash
export APP2IT_API_URL=https://api.apps.example.com
export APP2IT_TOKEN=app2it_...
app2it deploy --wait
```

Git still needs the credential helper, or a username (any value) and the token as the password, on that machine.

## Monorepos

A project can build from a subdirectory of its repository, so several projects
can share one repository:

```bash
app2it init --name web --root apps/web      # a new project
app2it root-dir apps/web                     # an existing one
app2it root-dir --clear                      # back to the repository root
```

- The directory must be self-contained: its own `package.json` and lockfile.
  Workspace packages from elsewhere in the repository (`workspace:*`) are not
  available to the build.
- A push that changes nothing under the directory, compared with the last
  deployment of the same branch, is not redeployed. The push reply says so.
- With the app2it git remote, each project has its own remote, so push the
  repository to each project that uses it. With [GitHub](github.md), connect
  every project to the same repository and one push reaches them all.
