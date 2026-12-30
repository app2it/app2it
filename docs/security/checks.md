---
title: Deploy checks
description: The four checks that run before an app goes live, what they catch and miss, and how overrides are recorded.
sidebar:
  order: 5
---

Deploy checks stop four common mistakes before an app goes live. They run before any of the app's code, inside your account, and send nothing about your apps anywhere. **A pass means these mistakes weren't found. It doesn't mean an app is secure or compliant.**

## The checks

| Check | Passes when | Runs on |
|---|---|---|
| Secrets | gitleaks finds nothing in the commit's files | Every build, previews included |
| Packages | The lockfile lists no known malicious package, and no critical vulnerability that has a fix | Every build, previews included |
| Sign-in | The app uses app2it sign-in, or an admin exempted it | Live deploys and promotions |
| Owner | The project has an active owning user or organization | Every build and promotion |

## Modes

Each check is `off`, `report` or `block`, set for the whole install.

- `report` records the result and lets the deploy continue.
- `block` stops the deploy.

New installs start with secrets, packages and owner in `block`. Sign-in starts in `block` if single sign-on is set up at install, and in `report` otherwise. Upgrades keep what you have. An administrator changes a mode with one command.

**Testing so far:** on AWS, the packages check recorded a problem in report mode. In block mode it stopped deploys that listed a critically vulnerable or known malicious package, and let through an override and the updated packages (December 28, 2026). For the others, report and block modes have both been tested on AWS. In block mode, a live deploy of an app without sign-in was stopped with the message above, the previous release kept serving, and an admin override with a reason deployed it, with both recorded in the audit log (November 15, 2026).

## What they don't catch

- Insecure code in the app itself.
- Less severe vulnerabilities, or ones with no fix yet: the packages check records them but doesn't stop the deploy.
- Packages without an exact version. An app with no lockfile gets a warning and still deploys.
- Problems found after the last deploy don't stop an app. The packages of live apps are checked again every day, and serious problems are shown to the project's people and administrators, but app2it sends no message.
- Secrets only in Git history, because the scan covers the commit being deployed.
- Secrets in formats gitleaks doesn't recognize. It also flags some things that aren't secrets.
- Whether an app handles its data properly.

## Why an agent can't turn them off

The settings belong to the install, not the repository. The scans ignore any `.gitleaks.toml`, `.gitleaksignore`, `osv-scanner.toml` and `gitleaks:allow` comment in the source.

## Overrides

- **One deployment:** a platform admin can run a stopped deployment past its checks. It needs a reason, covers that deployment only, and the next push is checked as normal.
- **A public app:** a platform admin can exempt an app from the sign-in check, with a reason. While that check is in `block`, turning sign-in off is refused without an exemption, and the project's owner can ask for one.
- **Rollbacks skip every check,** so a rollback always works during an incident. The audit log still records it.
- **A scanner failure:** in `block` it stops the deploy; in `report` it records "not run" and continues.

Overrides, exemptions and failed checks are all in the [audit log](/docs/security/audit/). Secret values are never stored or logged: results hold only the file, line and rule, or the package, version and advisory.

## The scanners

Releases include gitleaks 8.30.1 and osv-scanner 2.8.1, pinned by checksum, next to the control plane. Once a day the control plane downloads the public [OSV](https://osv.dev) database of known vulnerabilities; packages are compared with that copy, inside your account.
