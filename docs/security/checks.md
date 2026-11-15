---
title: Deploy checks
description: The three checks that run before an app goes live, what they catch and miss, and how overrides are recorded.
sidebar:
  order: 5
---

Deploy checks stop three common mistakes before an app goes live. They run before any of the app's code, inside your account, with no external service. **A pass means these mistakes weren't found. It doesn't mean an app is secure or compliant.**

## The checks

| Check | Passes when | Runs on |
|---|---|---|
| Secrets | gitleaks finds nothing in the commit's files | Every build, previews included |
| Sign-in | The app uses app2it sign-in, or an admin exempted it | Live deploys and promotions |
| Owner | The project has an active owning user or organization | Every build and promotion |

## Modes

Each check is `off`, `report` or `block`, set for the whole install.

- `report` records the result and lets the deploy continue.
- `block` stops the deploy.

New installs start with secrets and owner in `block`. Sign-in starts in `block` if single sign-on is set up at install, and in `report` otherwise. Upgrades keep what you have. An administrator changes a mode with one command.

**Testing so far:** report and block modes have both been tested on AWS. In block mode, a live deploy of an app without sign-in was stopped with the message above, the previous release kept serving, and an admin override with a reason deployed it, with both recorded in the audit log (November 15, 2026).

## What they don't catch

- Vulnerable dependencies or insecure code.
- Secrets only in Git history, because the scan covers the commit being deployed.
- Secrets in formats gitleaks doesn't recognize. It also flags some things that aren't secrets.
- Whether an app handles its data properly.

## Why an agent can't turn them off

The settings belong to the install, not the repository. The scan ignores any `.gitleaks.toml`, `.gitleaksignore` and `gitleaks:allow` comment in the source.

## Overrides

- **One deployment:** a platform admin can run a stopped deployment past its checks. It needs a reason, covers that deployment only, and the next push is checked as normal.
- **A public app:** a platform admin can exempt an app from the sign-in check, with a reason. While that check is in `block`, turning sign-in off is refused without an exemption.
- **Rollbacks skip every check,** so a rollback always works during an incident. The audit log still records it.
- **A scanner failure:** in `block` it stops the deploy; in `report` it records "not run" and continues.

Overrides, exemptions and failed checks are all in the [audit log](/docs/security/audit/). Secret values are never stored or logged: results hold only the file, line and rule.

## The scanner

Releases include gitleaks 8.30.1, pinned by checksum, next to the control plane.
