---
title: Deploy checks
description: The secrets, sign-in and owner checks, their modes, limits and overrides.
sidebar:
  order: 7
---

Deploy checks stop common mistakes before an app goes live. They
run before any of the app's code, inside your own account, with no external service.

These are basic checks. A pass means these specific mistakes weren't found. It doesn't
mean an app is secure or compliant.

| Check | Passes when | Runs on | Setting |
|---|---|---|---|
| Secrets | gitleaks finds nothing in the commit's files | Every build, previews included | `APP2IT_CHECK_SECRETS` |
| Sign-in | The app uses app2it sign-in, or an admin exempted it | Live deploys and promotions | `APP2IT_CHECK_SIGNIN` |
| Owner | The project has an active owning user or organization | Every build and promotion | `APP2IT_CHECK_OWNER` |

## Modes

Each setting is `off`, `report` or `block`, for the whole installation.

- `report` records the result and lets the deploy continue.
- `block` stops the deploy with the status `CHECKS_FAILED`.

**New installs** start with secrets and owner in `block`. Sign-in starts in `block` if single sign-on
is set up at install, and in `report` otherwise; connecting single sign-on later leaves it in `report`.

**Changing a mode:** run `scripts/configure.sh` with `--check-secrets`, `--check-signin` or
`--check-owner`, each `off`, `report` or `block`. It applies the change and restarts the control plane:

```bash
APP2IT_ENV=prod scripts/configure.sh --check-signin block
```

Sign-in can only be `block` with single sign-on configured; `configure.sh` refuses otherwise.

**Upgrades** keep what you have. With no setting, a check runs in `report`, so upgrading never
starts blocking deploys. Look at what `report` finds before switching to `block`.

`APP2IT_CHECK_SIGNIN=block` without single sign-on stops the control plane at startup.

## Limits

- **Current files only.** The scan covers the commit being deployed, not Git history. An old
  secret that was removed from the code isn't detected, and it should still be rotated.
- **Common secret patterns only.** gitleaks finds known formats and likely keys. It misses some
  secrets and sometimes flags things that aren't secrets.
- **Rollbacks skip every check,** so a rollback always works during an incident. The audit log
  still records it.
- **A failed scanner:** in `block` it stops the deploy; in `report` it records "not run" and
  continues.
- **The repository can't turn it off.** The scan ignores any `.gitleaks.toml`, `.gitleaksignore`
  and `gitleaks:allow` comment in the source.

## When a check is wrong

A platform admin can run one stopped deployment past its checks. It needs a reason and covers
that deployment only, and the next push is checked as normal:

```bash
app2it deploy <deployment-id> --override-checks --reason "test key, not a real credential"
```

In the console, the deployment's page lists each check's result and findings, and shows platform
admins an **Override checks** button that asks for the same reason.

To let an app be public under the sign-in check:

```bash
app2it admin allow-public <project> --reason "public status page"
app2it admin allow-public <project> --revoke
```

While the sign-in check is in `block`, `app2it protect off` is refused for a project without this
exemption.

Overrides, exemptions and failed checks are all in the audit log (`app2it admin audit`), as
`deploy.checks_overridden`, `project.public_allow`, `project.public_revoke` and
`deploy.checks_failed`. Secret values are never stored or logged: results hold only the file, line
and rule.

## The scanner

Releases include gitleaks 8.30.1, pinned by checksum, next to the control plane.
`APP2IT_GITLEAKS_PATH` overrides it; without either, the control plane uses `gitleaks` from `PATH`.
