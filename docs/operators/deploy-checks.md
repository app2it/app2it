---
title: Deploy checks
description: The secrets, packages, sign-in and owner checks, their modes, limits and overrides.
sidebar:
  order: 7
---

Deploy checks stop common mistakes before an app goes live. They
run before any of the app's code, inside your own account, and send nothing about your apps anywhere.

These are basic checks. A pass means these specific mistakes weren't found. It doesn't
mean an app is secure or compliant.

| Check | Passes when | Runs on | Setting |
|---|---|---|---|
| Secrets | gitleaks finds nothing in the commit's files | Every build, previews included | `APP2IT_CHECK_SECRETS` |
| Packages | The app's lockfile lists no known malicious package, and no critical vulnerability that has a fix | Every build, previews included | `APP2IT_CHECK_DEPENDENCIES` |
| Sign-in | The app uses app2it sign-in, or an admin exempted it | Live deploys and promotions | `APP2IT_CHECK_SIGNIN` |
| Owner | The project has an active owning user or organization | Every build and promotion | `APP2IT_CHECK_OWNER` |

## Modes

Each setting is `off`, `report` or `block`, for the whole installation.

- `report` records the result and lets the deploy continue.
- `block` stops the deploy with the status `CHECKS_FAILED`.

**New installs** start with secrets, packages and owner in `block`. Sign-in starts in `block` if single sign-on
is set up at install, and in `report` otherwise; connecting single sign-on later leaves it in `report`.

**Changing a mode:** run `scripts/configure.sh` with `--check-secrets`, `--check-dependencies`,
`--check-signin` or `--check-owner`, each `off`, `report` or `block`. It applies the change and restarts the control plane:

```bash
APP2IT_ENV=prod scripts/configure.sh --check-signin block
```

Sign-in can only be `block` with single sign-on configured; `configure.sh` refuses otherwise.

**Upgrades** keep what you have. With no setting, a check runs in `report`, so upgrading never
starts blocking deploys. Look at what `report` finds before switching to `block`.

`APP2IT_CHECK_SIGNIN=block` without single sign-on stops the control plane at startup.

## Packages

app2it compares the exact versions in the app's lockfile with [OSV](https://osv.dev), a public database of known
vulnerabilities and malicious packages.

| Finding | In `block` |
|---|---|
| Known malicious package, even one used only in development | Stops the deploy |
| Critical vulnerability with a fixed version | Stops the deploy |
| Any other known vulnerability | Recorded only |
| No lockfile, or a version that isn't exact | Reported as not checked; the deploy continues |

- **Files it reads:** `package-lock.json`, `npm-shrinkwrap.json`, `pnpm-lock.yaml`, `yarn.lock`, `uv.lock`, and
  `requirements.txt` with the files it includes. In `requirements.txt` only `==` versions count, and packages that those
  bring in aren't checked unless they're listed too.
- **Development packages:** a vulnerability in one is only recorded. npm and pnpm lockfiles mark them; with yarn and uv
  every package counts as one the app ships.
- **A new advisory can stop an app that deployed yesterday.** Update the package, or override that deployment.
- **Live apps are checked again every day.** See the next section.

**The database** is copied to the control plane once a day from `osv-vulnerabilities.storage.googleapis.com`, about 265 MB.
The host needs outbound HTTPS to that address. If a download fails, checks use the last copy. After 7 days, results and
**Platform status** say it's old; that never stops a deploy by itself. With the check `off`, nothing is downloaded.

## Live apps, every day

Most problems become known after an app was deployed. So when the day's data arrives, app2it checks the packages of every
live app again, and each new live version within about 10 minutes. It reads the lockfile from the live version's commit,
and runs none of the app's code. Previews aren't checked.

**It only reports.** It never stops or changes a running app, in any mode. It shows the findings that would stop a deploy
in `block`: known malicious packages, and critical vulnerabilities with a fixed version.

| Who | Where |
|---|---|
| People with a role on the project | A notice on the project's page, and `app2it checks` |
| Platform admins | [App inventory](app-inventory.md), and `app2it admin apps --attention` |
| Your monitoring | The audit log: `app.vulnerable` for each new problem, and `app.vulnerable.cleared` when it's gone |

- **To fix one,** the app's builders update the lockfile and deploy again.
- **If a check fails,** the last result stays, with its date, and app2it tries again the next day. After 3 days without a
  result, the inventory says "packages not checked since" that day.
- **An app with no lockfile** shows that it can't be checked, and how to add one.
- **There's no setting of its own.** It runs when the packages check is `report` or `block`. `off` stops both.
- A deploy may wait a few seconds for a daily check that is already running.

**app2it sends no email or chat messages.** To be told, set an alarm on the exported [audit log](users.md). This
example uses an SNS topic that you already have; replace the log group with your installation's:

```bash
aws logs put-metric-filter --log-group-name /app2it-prod/audit \
  --filter-name app2it-vulnerable-apps \
  --filter-pattern '{ $.action = "app.vulnerable" }' \
  --metric-transformations metricName=VulnerableApps,metricNamespace=app2it,metricValue=1

aws cloudwatch put-metric-alarm --alarm-name app2it-vulnerable-apps \
  --namespace app2it --metric-name VulnerableApps --statistic Sum \
  --period 300 --evaluation-periods 1 --threshold 1 \
  --comparison-operator GreaterThanOrEqualToThreshold \
  --treat-missing-data notBreaching --alarm-actions <SNS topic ARN>
```

## Limits

- **Current files only.** The scan covers the commit being deployed, not Git history. An old
  secret that was removed from the code isn't detected, and it should still be rotated.
- **Common secret patterns only.** gitleaks finds known formats and likely keys. It misses some
  secrets and sometimes flags things that aren't secrets.
- **Known problems only.** The packages check doesn't tell whether an app uses the vulnerable part of a package, and
  doesn't look at binaries or at packages copied into the repository.
- **Rollbacks skip every check,** so a rollback always works during an incident. The audit log
  still records it.
- **A failed scanner:** in `block` it stops the deploy; in `report` it records "not run" and
  continues.
- **The repository can't turn them off.** The scans ignore any `.gitleaks.toml`, `.gitleaksignore`,
  `osv-scanner.toml` and `gitleaks:allow` comment in the source.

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

## The scanners

Releases include [gitleaks](https://github.com/gitleaks/gitleaks) 8.30.1 (MIT) and
[osv-scanner](https://github.com/google/osv-scanner) 2.8.1 (Apache-2.0), pinned by checksum, next to the control plane.
`APP2IT_GITLEAKS_PATH` and `APP2IT_OSV_SCANNER_PATH` override them; without either, the control plane uses `gitleaks` and
`osv-scanner` from `PATH`. `APP2IT_VULNERABILITY_DIR` changes where the vulnerability data is kept.
