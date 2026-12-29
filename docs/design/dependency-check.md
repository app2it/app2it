# Dependency check at deploy

**Status:** approved December 28, 2026, with all four recommendations. Built, and tested on the demo the same day.

## Problem

AI tools often pick old package versions, and sometimes a package made to look like a real one. app2it's
[deploy checks](../operators/deploy-checks.md) look for secrets, sign-in and an owner, but not at the packages an app uses.

## Proposal

Add a fourth check, `dependencies`. Before any of the app's code runs, app2it compares the exact package versions in the
app's lockfile with the public [OSV](https://osv.dev) database of known vulnerabilities and malicious packages. It has the
same modes, override, audit log entries and console panel as the other checks.

```text
# check failed: dependencies: lodash 4.17.15 has a critical vulnerability (GHSA-…). Update to 4.17.21 or later.
```

## Options

| Option | For | Against |
|---|---|---|
| **A. osv-scanner on the control plane, with a local copy of the database (recommended)** | One tool for every lockfile app2it supports. Finds malicious packages. Sends nothing about your apps outside your account | A 60 MB program in each release, and about 265 MB downloaded a day |
| B. Ask the OSV service on each deploy | No database to keep | Sends every app's package list to a Google service. Deploys depend on it |
| C. `npm audit` and similar tools | Already installed | A different tool and result for each package manager. Also sends the package list out |

## What stops a deploy

| Finding | `report` | `block` |
|---|---|---|
| Known malicious package | Recorded | **Stops** |
| Critical vulnerability with a fixed version | Recorded | **Stops** |
| Critical vulnerability with no fix yet | Recorded | Recorded |
| High, moderate or low vulnerability | Recorded | Recorded |
| No lockfile, or versions that aren't exact | "Not run" or "partly checked", with the command that fixes it | The same: doesn't stop |
| No copy of the database, or the scan fails | "Not run" | **Stops**, like the secrets check |

- **Why so narrow:** most older apps have some high or moderate finding. A check that stops everything gets turned off.
- **Development packages:** a vulnerability in one is recorded but doesn't stop a deploy; a malicious one does, because it
  runs during the build. Only npm and pnpm lockfiles mark development packages. With yarn and uv, every
  package counts as a production one.
- **Default:** `block` on new installs and `report` after an upgrade, as for the secrets check. The setting is
  `APP2IT_CHECK_DEPENDENCIES`, or `configure.sh --check-dependencies`.
- **A new advisory can stop an app that deployed yesterday.** A platform admin can override that deployment. Rollbacks and
  promotions skip the check.

## How it works

1. **Database.** Once a day the control plane downloads the npm and PyPI files from OSV's public storage, checks that they
   open, then swaps them in. If a download fails it keeps the last copy. Once that is 7 days old, results say
   so and Platform status shows a warning. An old copy never stops a deploy by itself.
2. **Scan.** It runs beside the secrets scan, on the lockfile the build will use. One scan runs at a time, with a 60-second
   limit. Apps with no packages, such as plain static sites, pass at once.
3. **The repository can't turn it off.** app2it passes its own settings and names the lockfile itself.
4. **Results.** Each finding holds the package, version, advisory, severity and fixed version. The build log,
   `app2it` and the console show the ones that stop a deploy first, then the count of the others.

## What the trial showed

osv-scanner 2.8.1 (Apache-2.0) on a Mac, December 28, 2026, with small sample apps:

| Test | Result |
|---|---|
| Offline scan of a 52-package npm app | 5.5 seconds, 180 MB of memory, 9 vulnerable packages |
| The same scan by the Linux arm64 program, in a container with one processor and 1 GB | 6.3 seconds, 167 MB of memory |
| Database size | 263 MB: 234,932 npm entries (226,467 of them malicious packages) and 27,487 PyPI entries |
| npm, pnpm, yarn, bun and uv lockfiles, `requirements.txt` | All read (app2it doesn't build bun apps) |
| A known malicious package | Found |
| An `osv-scanner.toml` in the repository | **Hid every finding** by default. With our own settings passed, it had no effect |
| A lockfile listed in `.gitignore` | **Skipped** by default. Scanned when named directly |
| `flask>=1.0` in `requirements.txt` | Read as exactly 1.0, a false alarm. So only `==` versions will count |
| No lockfile, or no database | An error, not a pass |

## Demo test, December 28, 2026

An upgraded installation, with a Node app, a Python app and one without a lockfile:

| Test | Result |
|---|---|
| After the upgrade, with no setting | The check ran in `report`: the finding was recorded and the app went live |
| First database download | Done by the time the upgrade had finished |
| `block`: minimist 1.2.0 and PyYAML 5.3 | Stopped, naming the fixed versions. The previous release kept serving |
| `block`: a lockfile entry for a known malicious package | Stopped |
| `block`: no lockfile | A warning, and deployed |
| An admin's override | Deployed, with the finding and the reason in the log |
| The packages updated | Passed and deployed |
| Time for a stopped deploy, all checks included | 9 seconds for the Node app, 3 for the Python app |

**Not measured there:** the scanner's memory on the control plane's own server. The second day's download and a failed
one are covered by unit tests only.

## Limits

- It finds known problems only, and doesn't tell whether the app uses the vulnerable part.
- It doesn't check binaries, or packages copied into the repository.
- `requirements.txt` often lists only direct packages. The ones they bring in aren't checked unless they're listed too.
- **It looks only when an app is deployed.** An app that isn't deployed again won't show a problem found later. Checking
  live apps daily against the new database is the natural next step; it needs a stored package list and somewhere to
  show the results, so it isn't in this version.

## Not included

Code analysis, scans of running apps, software inventories (SBOMs), license checks, per-project settings, and ignoring a
single finding.

## Cost and upgrade

No new AWS resources and no Terraform change. The download is about 8 GB a month: under $0.40 through a NAT gateway. An
upgrade adds the program to the release; the first download starts when the control plane does.

## Decisions, approved December 28, 2026

1. Option A, with a local copy of the database.
2. `block` stops only malicious packages and critical vulnerabilities that have a fix.
3. New installs start in `block`; upgrades start in `report`.
4. An app without a lockfile gets a warning and still deploys. The alternative is to stop it: stricter, but it would refuse
   many first deploys, and `requirements.txt` files without exact versions.
