# Build-only secrets

**Status:** approved December 31, 2026, with the recommended decisions. Built, and tested on a
real installation the same day ([results](#results-on-aws)). The registry recipes below were tested on a Mac against small
test registries, not on AWS.

## Problem

Every project variable goes to both the build and the running app:

- **A token that only `npm ci` needs is also in the running app.** Anyone who finds a hole in the app can read it.
- **The build gets every runtime secret.** Install scripts of every package can read the payment key, and hosted builds have open
  internet access by default.
- **Nothing hides a secret in the build log.** If a build script prints one, project viewers can read it there.

## Proposal

Each variable says where it goes:

```bash
app2it env set --secret --for build NPM_TOKEN
```

| `--for` | Build | Running app | Default for |
|---|---|---|---|
| `build` | Yes | No | |
| `app` | No | Yes | New secrets |
| `both` | Yes | Yes | Plain variables, such as `VITE_API_URL` |

- **Existing variables stay `both`,** so nothing that runs today changes. Setting a variable again without `--for` keeps its place, and
  `env set --for both NAME` moves one without needing its value.
- `app2it env list`, the console, the export and the audit log show where each variable goes. Secret values stay hidden.
- **The build log names the secrets that the build didn't get.** Some frameworks check settings while building and fail without
  them. The line ends with the fix: `--for both`.

### Require a secret

```toml
[build]
secrets = ["NPM_TOKEN"]
```

If one is missing, or is for `app` only, the build stops before installing, and prints the command to set it. Without this, npm says
only `401 Unauthorized`. It's optional.

### Keep the value out of sight

1. **Build log:** each secret value given to the build is replaced with `[NPM_TOKEN]`, also when it's split across writes. Values
   shorter than 8 characters aren't replaced, because that would garble ordinary text; `env set` warns about those. This
   happens on the build machine, because CodeBuild also keeps the output in the account's own logs, and again in the control plane.
2. **Release:** before uploading, app2it searches the release's files for each build-only secret. If it finds one, the build fails and
   names the file and the variable, not the value. A bundler can copy a value into browser code this way.

Both find the exact value only. A script that encodes a secret first gets past them. **Anyone who can push can read a build secret,**
because their code runs in the build. The guide will say to use tokens that can only read packages.

### Where secrets go

- Previews' builds get build secrets, since they install the same packages. Pull requests from forks don't build.
- A rollback or promote reuses the release and needs no build secret.
- `DATABASE_URL` can't be for the build when app2it supplies the database, as today.
- Values are encrypted in the metadata database, as other variables are.

## Private registries

| Tool | In the repository | Variables for the build |
|---|---|---|
| npm, Yarn 1 | `.npmrc` with `_authToken=${NPM_TOKEN}` | `NPM_TOKEN` |
| pnpm 10 and 12 | The same `.npmrc` | `NPM_TOKEN`, and `NPM_CONFIG_USERCONFIG=.npmrc` |
| Yarn 4 | `.yarnrc.yml` with `npmAuthToken: "${NPM_TOKEN}"` | `NPM_TOKEN` |
| uv | An index named `acme` in `pyproject.toml` | `UV_INDEX_ACME_USERNAME`, `UV_INDEX_ACME_PASSWORD` |

Two findings from testing them:

- **Current pnpm ignores the token in a repository's `.npmrc`,** on purpose. Naming that file as the user's settings makes it work,
  so app2it needs no special case.
- **A `uv.lock` with an `explicit` index fails in app2it today.** app2it exports the lock to a requirements file, which loses the
  index, and uv then looks for the package on the public index. Exporting to `pylock.toml` keeps it. This is fixed as part of the work.

Disposable EC2 builds reach only approved registries, so an administrator must add a private one there. CodeBuild builds reach it
unless its network is private.

## Changes

- **Store:** a `target` column on `env_vars`, `both` for existing rows.
- **API and CLI:** `for` on each variable, checked against the three values.
- **Builder and build agent:** separate lists for the build and the release, the required-secret check, the log filter and the release search. All
  build types already receive one list of variables. The agent also gets the names to hide.
- **Console:** a "Used by" choice on the variable form, and a column in the list.
- **Guides:** a private packages guide, and the configuration and agent guides.

## Not included

- **Secrets for one branch or for previews only.** That needs its own design, and comes before copying production data to previews.
- **Fetching secrets from AWS Secrets Manager or a vault.**
- **Finding a leaked secret and turning it off.** That's a later item.

## Test plan

- **Automated:** where each kind goes, for first deploys, previews, rollbacks and redeploys; a value split across log writes; a value
  inside a bundled file; missing and app-only required secrets; and existing rows after the upgrade.
- **On AWS:** a temporary app acts as a private npm registry that needs a token, and a second app installs from it. Check that the
  running app doesn't have the token, that the log hides it, and that a copy in the release stops the deploy. Delete both afterwards.

## Decisions to make

| Decision | Recommendation |
|---|---|
| Do new secrets go to the build? | No, only to the app, unless `--for` says otherwise |
| What if a build-only secret is in the release? | Stop the deploy |
| How is it written? | `--for build`, one option with three values, instead of the plan's `--build` |
| When a required secret is missing? | Stop before installing, for names listed in `app2it.toml` |

## Results on AWS

Tested December 31, 2026, on a small installation with CodeBuild builds. One temporary app was a private npm registry that asks for a
token, and another installed from it. Both were deleted afterwards.

| Case | Result |
|---|---|
| A required secret is missing, or for the app only | The build stopped before installing, with the command that fixes it |
| `env set --for build NPM_TOKEN`, without a value | Moved the secret and kept its value |
| `npm ci` from the private registry | Installed. With a wrong token, npm got `401` |
| The running app | Had its own secret and the plain variable, not the token |
| The build | Had the token and the plain variable, not the app's secret |
| The build printed the token, whole and in two parts | Showed `[NPM_TOKEN]` both times |
| CodeBuild's own log in CloudWatch, deploy logs and audit log | No copy of the token |
| The build wrote the token to `public.js` | The deploy stopped and named the file and the variable |
| The same with `--for both` | Deployed |
| A branch preview | Its build got the token too |

Not tested on AWS: a rollback, which an automated test covers; disposable EC2 builds; and pnpm, Yarn and uv, whose recipes were tested
on a Mac.
