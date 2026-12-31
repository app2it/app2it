---
title: Private packages
description: Give the build a token for a private npm or Python registry, without giving it to the running app.
sidebar:
  order: 4
---

To install packages from a private registry, the build needs a token. The running app doesn't. Set the token for the build only:

```bash
app2it env set --secret --for build NPM_TOKEN     # asks for the value
```

**Use a token that can only read packages.** Anyone who can push to the project can read it, because their code runs in the build.

Then require it in `app2it.toml`, so a missing token stops the build with a clear message instead of `401 Unauthorized`:

```toml
[build]
secrets = ["NPM_TOKEN"]
```

## npm and Yarn 1

Commit an `.npmrc` that names the variable, never the token:

```ini
@acme:registry=https://npm.acme.example/
//npm.acme.example/:_authToken=${NPM_TOKEN}
```

For private packages on npmjs.com, only the second kind of line is needed: `//registry.npmjs.org/:_authToken=${NPM_TOKEN}`.

## pnpm

Commit the same `.npmrc`, and also set this:

```bash
app2it env set --for build NPM_CONFIG_USERCONFIG=.npmrc
```

pnpm doesn't fill in variables in a repository's own `.npmrc`. This tells it to read the file as your personal settings, where it
does.

## Yarn 2 and later

In `.yarnrc.yml`:

```yaml
npmScopes:
  acme:
    npmRegistryServer: "https://npm.acme.example"
    npmAuthToken: "${NPM_TOKEN}"
```

## Python

Name the index in `pyproject.toml`, and commit `uv.lock`:

```toml
[[tool.uv.index]]
name = "acme"
url = "https://pypi.acme.example/simple"
explicit = true

[tool.uv.sources]
acme-tools = { index = "acme" }
```

uv reads the sign-in from two variables that contain the index's name in capitals:

```bash
app2it env set --for build UV_INDEX_ACME_USERNAME=ci
app2it env set --secret --for build UV_INDEX_ACME_PASSWORD
```

`explicit = true` means that uv takes only the packages you list from that index, and never looks for them on the public one.

## If it doesn't install

- **`401` or `403`:** check the token with `npm view <package>` on your computer. Tokens expire.
- **The host can't be reached:** your platform team may limit which hosts builds can reach. Ask them to allow the registry.
- **"contains the value of NPM_TOKEN":** a file in the release holds the token, so app2it stopped the deploy. Usually a build tool copied
  it into the app's code. Stop using the variable there, and replace the token if an earlier release had it.
