# Changelog

All notable changes to app2it. Versions follow [Semantic Versioning](https://semver.org/);
`scripts/release.sh vX.Y.Z` publishes the section with that heading as the
release notes. Add entries under **Unreleased** as changes merge, and rename it
to the version when releasing.

## Unreleased

## v0.5.0 — 2026-12-31

Safer deploys: tasks before a release goes live, a database for each preview, secrets for the build only, one-off runs, a check before
you deploy, and maintenance mode.

**Administrators:** upgrade the server, then apply Terraform. The CloudFront function changes, and the control plane loses its
permission to delete logs. Apps keep running and don't need to be deployed again.

### For builders
- **Deploy tasks** run a database migration, or other work, on a new release before visitors reach it. If a task fails, the
  old release keeps serving. Declare `[[tasks]]` in `app2it.toml`. See the
  [deploy tasks guide](https://app2it.com/docs/users/deploy-tasks/).
- **One-off runs:** `app2it tasks run <task>` runs a backfill, an import or a repair on the live app or a preview, for up to
  15 minutes, and shows its lines as they arrive. Declare it with `trigger = "manual"`. The console's Jobs tab shows the runs
  too. See the [one-off runs guide](https://app2it.com/docs/users/one-off-runs/).
- **Maintenance mode:** `app2it maintenance on --reason "…"` shows a holding page at the live address while you work. Previews, jobs and
  deploys go on. Visitors see the reason. See
  [maintenance and turning an app off](https://app2it.com/docs/users/out-of-service/).
- **`app2it disable`** turns an app off without deleting it: nobody can open it, its jobs are skipped, and it gets no deploys.
  `app2it enable` brings it back as it was. The console has both, on the Settings tab.
- **`app2it check`** reads your app's files and says what would stop a deploy, such as a start command that app2it can't run or a
  missing lockfile. It runs none of your code. `app2it init` shows the same.
- **`app2it skill install`** gives Claude Code and Codex the app2it instructions, so you no longer paste them into your repository.
  See [deploying with your agent](https://app2it.com/docs/users/agents/).
- **Each branch preview gets its own empty database,** so a branch can change tables without touching production. Deploy tasks run
  on it. Previews also get `APP2IT_PREVIEW`, so an app can load sample data. To keep using the production database in previews,
  set `preview = "shared"` under `[database]`. See the [previews guide](https://app2it.com/docs/users/previews/) and
  [sample data for previews](https://app2it.com/docs/users/sample-data/).
- **Secrets for the build only:** `app2it env set --secret --for build NPM_TOKEN` keeps a token out of the running app. See
  [private packages](https://app2it.com/docs/users/private-packages/).
- **New secrets now go only to the running app,** so packages' install scripts can't read them. For one that the build needs too,
  use `--for both`. Variables you already set still go to both.
- Build logs show `[NAME]` instead of a secret's value, and a deploy stops if a build-only secret is in the release's files.
- `[build] secrets` in `app2it.toml` stops a build early when a variable it needs is missing.
- Python apps can install from a private index marked `explicit` in `uv.lock`. Before, the build looked for those packages on the
  public index and failed.

### For administrators
- **Builds on disposable EC2 machines:** make a new build image with this release's `build-agent`, so secrets are hidden on the build
  machine too. With an older image, app2it still hides them in the logs it keeps.
- **Apply Terraform for maintenance and disabling.** The CloudFront function changes. Until you apply it, an app in maintenance or
  disabled answers "Application not found" instead of the new page.
- **If a platform admin disables an app, its owner can't enable or delete it.** The app inventory shows apps that are out of service, and flags
  maintenance that is past the time given. The audit log records `project.disable`, `project.enable`, `project.maintenance.on` and
  `project.maintenance.off`.
- Preview databases are on the same Postgres server, with 5 connections each. A project can have 8 previews.
- A push that arrived while its branch's old preview was being removed could lose the new preview. That is fixed.
- **Deleting a project no longer deletes its logs.** App logs stay in CloudWatch until your retention ends, and build logs and
  run records stay in app2it's database. The control plane loses its permission to delete log groups, so apply Terraform after
  you upgrade.
- **A platform admin's scoped token no longer overrides deploy checks.** Before, it could, on any project.
- `app2it admin audit` shows the newest 100 events, not the oldest.
- The audit log records who started or cancelled a task (`task.run`, `task.cancel`) and how it ended (`task.finish`), without the
  app's answer.
- Upgrading the server is enough for deploy tasks. app2it adds itself to the access policy of each app's private address when it starts.
- A project's first release has no public address until it goes live. Before, a first release that waited for
  `app2it promote` could appear at its live address after the server restarted.
- A release that waits for another release of its project no longer uses up its own time limit while it waits.

## v0.4.1 — 2026-12-31

Marks page addresses with `-pg`, and shows a new page's address without waiting.

**Administrators:** upgrade the server. There's no Terraform change since v0.4.0. If you have v0.3.1 or earlier, follow the
steps for v0.4.0 first.

### For builders
- A page's address now ends in `-pg`, such as `report-pg.<your domain>`, so you can tell a page from an app. app2it adds
  the ending. App names can't end in `-pg`. A page published with v0.4.0 keeps its address but can't be updated: publish
  it again, share the new address, and delete the old page.
- `app2it publish` shows a new page's address at once, then waits up to a minute until it works everywhere. The page is
  already saved, so you can stop waiting with Ctrl+C.

### For administrators
- A new guide, [How far it scales](https://app2it.com/docs/evaluate/scaling/), lists the hard limits on apps and pages, the
  limits you can raise, and how to run several installations.

## v0.4.0 — 2026-12-31

Puts a single HTML file online with one command, or from the console.

**Administrators, read the first item under "For administrators" below.** Pages need a new S3 bucket, so apply Terraform
before you upgrade the server. Apps keep running, and don't need to be deployed again.

### For builders
- `app2it publish page.html` puts one HTML file of up to 10 MB online at its own address, without Git or a build. Run it
  again to update the page. Only you can open a new page until you share it, and `app2it rollback` puts an earlier
  version back. In the console, choose **New page**.
- Every attempt to update a page has a report, with the reason if it was refused: `app2it logs --project <name>`, or the
  page's Versions tab. The CLI refuses a wrong file before uploading it, and warns about images, styles and scripts that
  the page needs but doesn't include.
- A new app's first deploy waits until its address answers reliably, so fewer visitors see "Application not found".
- `app2it init` says when an app will be public because the installation has no single sign-on.
- The getting-started guide shows how to clone an existing project.

### For administrators
- Single pages need a new private S3 bucket and a second CloudFront origin. When you upgrade, first create the restricted
  installer's policies again and apply Terraform, then run `scripts/configure.sh` and upgrade the server. Until then,
  publishing a page is refused.
- Each member may own 100 pages, counted apart from projects. Change it with the `user_pages` limit.
- The restricted installer guide covers small installations, and names every setting each step needs.
- The guides say plainly that every app is public until you connect single sign-on, and that older apps stay public after.
- `scripts/install.sh <env> --check` no longer reports the host as done before it exists.
- Adding, renaming or changing sign-in on one app no longer rechecks every app's address. AWS bills those checks, at $1
  per 1,000 calls, so installations with many apps save the most. A restart now writes only the addresses that differ,
  and the check for changes made outside app2it runs once a day instead of every hour.

## v0.3.1 — 2026-12-30

Fixes signing in again from the CLI, and adds `app2it info`. Only the CLI changed: it works with a v0.3.0 installation,
and administrators don't need to upgrade anything. With Homebrew, run `brew update && brew upgrade app2it`.

### For builders
- `app2it login` with no domain signs in through the browser when the instance you used before has single sign-on. It used
  to ask for an API token.
- When your sign-in has expired, commands say so and give the login command to run, instead of "invalid or revoked token".
- `app2it info` shows your instance, who you're signed in as and until when, and this folder's project with its latest
  deployment.
- `app2it logs` with no ID shows the latest deployment's build log.

## v0.3.0 — 2026-12-29

New apps are private until you share them. Python apps as a preview, much tighter security, and small installations for
about $41 a month.

**Administrators, read "Upgrade in this order" and "When upgrading" below first.** This upgrade needs steps before and
after the new release is installed, and every app has to be deployed again.

### For builders
- **Python apps, as a preview.** FastAPI, Flask, Django and other ASGI or WSGI apps deploy on Python 3.15, installed
  with uv from `uv.lock`, `requirements.txt` or `pyproject.toml`. An administrator must allow it first. Projects with a
  `package.json` or `index.html` keep the type they have. See
  [Python apps](https://github.com/app2it/app2it/blob/main/docs/users/python.md).
- A Python version of the app sign-in SDK, `sdk/python/app2it_auth.py`.
- **Scheduled jobs work on apps that use app sign-in.** They used to stop at the sign-in with a 401. If your app uses
  the SDK's middleware, copy the new SDK too. `verifyJob` and `verify_job` check a job's signature.
- **Scheduled jobs can run for up to 15 minutes,** as the guide always said. Until now every job was cut off after 30
  seconds. **Deploy your app again** after the upgrade to get the longer limit.
- A job that was running when app2it restarted is recorded as interrupted, not left open.
- **The console's Jobs tab shows schedules, next runs, last results and recent runs,** with why a run failed. It used to
  list only names.
- `app2it jobs` shows a job's last run even when another job runs much more often.
- The console's top bar wraps when text is enlarged, instead of making the page scroll sideways.
- `app2it jobs runs` prints why a run failed once, on one line.
- **New apps are private to their owner until you share them,** on installations with single sign-on. They used to start
  public. Share with `app2it protect grant`, or make the app public with `app2it protect off`. Existing projects keep
  their setting.
- **`app2it protect off --reason "..."` asks for a public app** where the installation requires sign-in. The app becomes
  public when an administrator approves, or at once if you are one.
- **Platform admins and organization owners can't open other people's private apps by default.** They can still manage
  them, and give themselves access, which is recorded.
- **`app2it deployments --watch` follows the newest deploy until it's live,** and exits non-zero if it fails. `git push`
  prints it as the next step.
- **Log lines start with their time,** in your time zone, in the CLI and the console.
- **Deployments say who started them,** in `app2it deployments`, the build log and the console.
- `app2it protect on` and `off` say that a change can take about a minute to reach every visitor.
- **Approving `app2it login` in the browser works.** The approval page always said "This form expired".
- **Deploys are checked for known malicious and vulnerable packages.** The log names the package and the version to
  update to. Commit a lockfile so that yours can be checked.
- **`app2it projects export` saves a project to a folder:** its code, database, settings and history. Values of
  environment variables are left out. See
  [Export or delete a project](https://github.com/app2it/app2it/blob/main/docs/users/export-delete.md).
- **Connecting a GitHub repository takes one more step:** the repository's `app2it.toml` must name the project.
  `app2it github` prints the lines to add. Existing connections keep working. See
  [Deploying from GitHub](https://github.com/app2it/app2it/blob/main/docs/users/github.md).
- **New API tokens last 90 days** unless you ask for something else with `--expires`, and `app2it tokens create` prints
  the date. **If CI uses a token, plan to replace it.** Tokens you already have don't change. Where there's no single
  sign-on, your own sign-in token still doesn't expire. See
  [Tokens](https://github.com/app2it/app2it/blob/main/docs/users/configuration.md#tokens).
- **Apps send browser security headers** once your administrator has applied the upgrade. Your app's own headers win,
  with one exception. **An app shown inside a page on another site needs a header to allow it.** See
  [Security headers](https://github.com/app2it/app2it/blob/main/docs/users/your-app.md#security-headers).
- **Live apps' packages are checked every day.** If a serious problem becomes known after your deploy, the project's page
  and `app2it checks` name the package and the version to update to. Your app keeps running.
- **A deleted project's name can be used again once cleanup has finished,** in about 10 minutes. It used to be free at
  once, and a new project that took it too early got the old project's repository and then lost it.
- **One file in a push can be up to 100 MB.** A push with a larger file is refused, and the message says so.

### For administrators
- **Small installations can cost about $41 a month,** instead of about $213. `database_engine = "postgres"` uses one
  small Amazon RDS for PostgreSQL instance. `api_entry = "cloudfront"` replaces the load balancer.
  `control_plane_disk_gib` sets the server's disk size. Choose them before you install. See
  [Install](https://github.com/app2it/app2it/blob/main/docs/operators/install.md).
- **Large files no longer fill the Git server's memory.** With a 104 MB file, the most it used for a push, clone and
  deploy fell from about 1,390 MB to 220 MB. Large pushes are stored one at a time, and the Git service may use at most
  half of the server's memory.
- `api_firewall = false` turns off the firewall in front of the API, which saves about $7 a month.
- **Upgrade in this order:** apply Terraform, run `scripts/configure.sh --no-restart`, then install the new release. The
  setting `AURORA_MASTER_SECRET_ARN` is now `TENANT_DB_SECRET_ARN`, and the new release won't install without it.
- **After a database restore, a script lists the security changes to repeat,** such as revoked tokens and deleted users,
  with a command for each. `scripts/security-changes.py` reads the audit log's copy in CloudWatch and changes nothing. See
  [Recovering a database](https://github.com/app2it/app2it/blob/main/docs/design/database-recovery.md).
- **A script puts one app's database back to an earlier time,** from a temporary restored copy, without touching other
  apps. It rehearses first and can be undone. See
  [Recovering a database](https://github.com/app2it/app2it/blob/main/docs/design/database-recovery.md).
- **People who can read functions in your AWS account no longer see apps' secrets.** Apps' settings are encrypted with a
  new KMS key that only app2it and Lambda may use, and so are builds' files. The key costs $1 to $3 a month. **When
  upgrading:** apply the bootstrap first, which creates the key. Put its `apps_key_arn` output in your `.tfvars` as
  `apps_kms_key_arn`, apply Terraform, and run `scripts/configure.sh --no-restart`. Then upgrade, because the new release
  won't start without that setting, and deploy every app again. Versions from before stay readable in AWS until 10 newer
  ones replace them. **Never disable or delete the key: apps stop starting without it.** See
  [Security settings](https://github.com/app2it/app2it/blob/main/docs/operators/security.md#the-key-for-apps-settings).
- **Python is off until you allow it,** with `scripts/configure.sh --preview-runtimes allow`, because AWS still calls
  its Python runtime a preview. It isn't available with EC2 builds. See
  [Preview runtimes](https://github.com/app2it/app2it/blob/main/docs/operators/preview-runtimes.md).
- **app2it calls live apps directly for scheduled jobs,** not through CloudFront. At startup it adds its own role to
  each app's access policy, for the live endpoint only. No Terraform change is needed.
- **New deploy check: packages.** It compares each app's lockfile with the public OSV database. In `block` it stops only
  malicious packages and critical vulnerabilities that have a fix. New installs start in `block`; **an upgrade starts in
  `report`**. Change it with `scripts/configure.sh --check-dependencies`. The control plane downloads about 265 MB a
  day from `osv-vulnerabilities.storage.googleapis.com`; use `off` to stop that. See
  [Deploy checks](https://github.com/app2it/app2it/blob/main/docs/operators/deploy-checks.md#packages).
- **Live apps are checked every day too, and only reported.** Serious problems are in the app inventory, and the audit log
  gets `app.vulnerable` and `app.vulnerable.cleared`. app2it sends no messages; the guide has a CloudWatch alarm to copy.
  See [Live apps, every day](https://github.com/app2it/app2it/blob/main/docs/operators/deploy-checks.md#live-apps-every-day).
- **The console's App inventory page opens again.** In v0.1.0 and v0.2.0 it showed "Unable to display this page" if any
  app needed no attention. `app2it admin apps` was not affected.
- **`app2it admin projects --deleted` lists deleted projects** and when their backup copies expire, and the audit log
  records when cleanup finished. `scripts/purge-project.py` removes the S3 copies sooner, with your own AWS access. See
  [Deleted projects](https://github.com/app2it/app2it/blob/main/docs/operators/deleted-projects.md).
- The upgrade installs Amazon Linux's `postgresql18` package on the server, for database exports.
- **Security: a maximum lifetime for API tokens,** with `scripts/configure.sh --token-max-lifetime 720h`, and
  `app2it admin tokens` to list everyone's tokens, find those that never expire or go unused, and revoke one. See
  [How long tokens last](https://github.com/app2it/app2it/blob/main/docs/operators/access.md#how-long-tokens-last).
- **Security: each app has its own AWS role,** which can only write that app's logs. Until now all apps shared one unless
  you set `enable_project_execution_roles`, so one app could write to another's logs. If your AWS account can't let app2it
  create roles, set it to `false`. **There's no automatic change for apps deployed before this:** the shared role goes at
  the next Terraform apply, so deploy them again.
- **Security: the role for our database tests is no longer created.** It could read the database administrator's password,
  and nothing but our tests used it. A restricted installer role can't delete roles, so an AWS administrator deletes
  `app2it-<environment>-aurora-test` before the next Terraform apply.
- **Security: ready-made alarms** for a vulnerable live app, a new administrator, overridden checks and repeated refused
  sign-ins. Set `security_alarm_topic_arn` to an SNS topic you have. A restricted installer role needs its policies
  regenerated first. See [Security alarms](https://github.com/app2it/app2it/blob/main/docs/operators/security.md#security-alarms).
- **Security: a web firewall in front of apps, at the next Terraform apply.** It limits each address to 10,000 requests in
  5 minutes to one app, and blocks known attackers and exploits. It costs about $8 a month; `app_firewall = false` turns
  it off. A restricted installer role needs its policies regenerated first. See
  [The apps' firewall](https://github.com/app2it/app2it/blob/main/docs/operators/security.md#the-apps-firewall).
- **Security: apps get browser security headers at the next Terraform apply.** To keep them off, set
  `app_security_headers = false`. See
  [Browser security headers](https://github.com/app2it/app2it/blob/main/docs/operators/security.md#browser-security-headers).
- **Security: a GitHub repository must name the project that connects to it.** Until now, connecting checked only that the
  GitHub App was installed on the repository, not that the person could use it. Older connections keep working. **If you use
  the GitHub App, review them** with `app2it admin apps --attention`. See
  [GitHub integration](https://github.com/app2it/app2it/blob/main/docs/operators/github.md#connect-a-project).
- **Security: console sign-in.** An app on the platform's domain can no longer set the console's session cookie, and a
  sign-in finishes only in the browser that started it. **Everyone signs in to the console once more after the upgrade.**
- **Security: scoped tokens can't change app sign-in,** as the guide always said. They could turn it off or grant access
  to an app if their owner could. Use an unscoped token to change it.
- Security: the Git server's request size limits also apply to compressed requests and to clones, and if the server
  runs out of memory, Linux stops the Git server before the control plane.
- Deleting a project finishes even if app2it restarts during the cleanup. It could stay at "running" and keep the
  project's name in use, because AWS refuses to delete a role that is already gone.
- **Erase a deleted user's name and email address,** with `app2it admin erase` or on the console's Users page. No log is
  changed. See [Erasing personal data](https://github.com/app2it/app2it/blob/main/docs/operators/users.md#erasing-personal-data).
- **The audit log names people by user ID, no longer by email address.** The console and CLI still show the address. **If a
  SIEM reads the CloudWatch copy,** events no longer have `actor_email`; use `actor_id`, and `app2it admin users --all --json`
  to see whose it is. Events from before the upgrade keep their addresses.
- Deleting a project now also removes its sign-in setting and the list of who could use its app. The upgrade removes
  them for projects deleted earlier.

## v0.2.0 — 2026-12-28

Node 26, and a separate VM for every build in new installations.

### For builders
- **Node 26.** A project can run on Node 26 with `node = "26"` under `[run]` in `app2it.toml`, or an
  `engines.node` range that rules out Node 24. Node 24 stays the default, and a rollback keeps the
  version a release was built for. **This can change an existing app:** if its `engines.node` already
  rules out Node 24, such as `">=26"`, its next deploy moves to Node 26. Until now that setting was ignored.
- Apps built with pnpm no longer include pnpm's package store, a second copy of their packages, in the
  deployed bundle.

### For administrators
- **CodeBuild builds, on in new installations.** Each build runs in its own CodeBuild MicroVM instead of a
  container on the control-plane host, with no build image or proxy to manage, and four at once. Build code
  can reach the public internet, as in containers. It passed its acceptance tests on one
  existing installation, and a new installation was tested on AWS. **Existing installations don't change
  when they upgrade.** The restricted installer role and permissions boundary need an update before you turn
  it on there. See [CodeBuild builds](https://github.com/app2it/app2it/blob/main/docs/operators/builds-codebuild.md).
- Installations that build on disposable EC2 instances need a new build image before projects can use
  Node 26. See [Disposable EC2 builds](https://github.com/app2it/app2it/blob/main/docs/operators/builds.md).
- The database gains one column, `deployments.runtime`, added automatically at startup.
- Deleting a project no longer leaves small log groups behind. Lambda could recreate them with an app's last
  lines after cleanup, with no expiry. Projects deleted before this release may have left some, named
  `/aws/lambda/web/<prefix>prj-…`.

## v0.1.0 — 2026-12-27

The first public release. app2it takes internal tools from a laptop to a production address inside
your own AWS account, behind the sign-in you already use. Expect changes before 1.0.

**Before you install,** read [what it is and isn't](https://github.com/app2it/app2it/blob/main/docs/evaluate/what-it-is.md)
and the [known limits](https://github.com/app2it/app2it/blob/main/docs/security/limits.md). There has been no independent
security audit.

### For builders
- `git push app2it main`, or a connected GitHub repository, deploys Node apps, static sites and
  binaries to AWS Lambda Web Functions at `https://<slug>.<domain>`.
- Private previews, deployment history, redeploys and rollback, including automatic rollback of a
  release that fails its first request.
- An optional Aurora PostgreSQL database per project, encrypted settings and scheduled jobs.
- Live and past logs, and usage for each app.
- The `app2it` CLI for macOS and Linux. It signs in through the browser and keeps its token in the
  system's credential store where there is one.
- A web console.

### For administrators
- Installation in any AWS account with Terraform and `scripts/install.sh`, using a restricted
  installer role whose permissions are generated for you to review.
- Single sign-on with OpenID Connect, and SCIM 2.0 provisioning of people and groups.
- App sign-in: apps can require the company sign-in and see who the user is and their role.
- Organizations, teams, project roles (viewer, builder, maintainer, owner), quotas, scoped tokens
  and service accounts.
- Deploy checks for secrets, required sign-in and an active owner. Each is off, report or block.
- An app inventory, platform health, usage, and an append-only, hash-chained audit log exported to
  CloudWatch Logs.
- Optional customer-managed KMS keys, per-project runtime roles, and builds on disposable EC2
  instances behind a filtering proxy.
- Lower-cost options for small installations: a NAT instance, smaller build memory, and
  `scripts/idle.sh` to stop an installation between uses.

### Releases
- Every release has checksums, a CycloneDX SBOM and a keyless Sigstore signature. See
  [Releases](https://github.com/app2it/app2it/blob/main/docs/operators/releases.md).
