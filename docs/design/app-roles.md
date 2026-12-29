# A separate AWS role for each app

**Status:** proposed December 28, 2026. Not approved, nothing built.

## Problem

Every app runs with the same AWS role by default (S5 and D6 in the [security review](security-review-2026-12.md)). That role
can write to every CloudWatch log group in the account, so one app's code could write to another app's log group, create log
groups, and add to the bill. It can't read logs, and it has no other permissions.

app2it can already give each app its own role, limited to that app's log groups. The setting,
`enable_project_execution_roles`, is off by default, few people will find it, and turning it on has three gaps:

1. **Apps move only when someone deploys them.** An internal tool may not be deployed for months.
2. **Nobody can see which apps have moved.** One app still on the shared role can still write to every other app's logs.
3. **Turning it off again leaves roles behind.** Project deletion removes a project's role only while the setting is on.

## Proposal

New installations use a role for each app from the start. An existing installation turns it on, moves its live apps with one
command, and sees in the app inventory when all of them have moved.

```text
$ app2it admin apps --attention
shop      live   needs attention: uses the shared AWS role
$ app2it admin move-roles
Moving 7 apps, one at a time. Each gets a new version of the same release, without a new build.
```

## Decision 1: how to turn it on

| Option | For | Against |
|---|---|---|
| **A. On in the example settings that new installations copy, with the variable's default still off (recommended)** | An existing installation changes only when its administrator decides. CodeBuild builds were introduced this way | Existing installations must read the upgrade notes |
| B. Change the variable's default to on | Reaches everyone | The next Terraform apply adds IAM permissions to a running controller unannounced. It can fail, or make deploys fail, where a customer's own boundary doesn't allow them |

## Decision 2: how existing apps move

| Option | For | Against |
|---|---|---|
| A. On each app's next deploy, as now | Nothing to build | Some apps never move |
| **B. An administrator's command that re-releases each live version (recommended)** | No build, so no new code or packages. It uses the path a rollback uses: the new version starts at a private address first, and a failure leaves the current one serving | Each app has one more entry in its deployment list |
| C. Automatically at startup | No step to forget | Changes every live app at once, at a time nobody chose |

The command would:

- **Move one app at a time,** and stop after two failures in a row, so a problem with the permissions doesn't reach every app.
- **Keep the same release:** its bundle, runtime and jobs, with the project's current settings.
- **Not pause deploys from Git,** which a rollback does.
- **Skip deploy checks,** as a rollback does, because the code doesn't change. The audit log records it.
- **Skip** apps that have moved, apps with no live version, and apps with a deployment in progress. Running it again continues.
- **Not move previews.** They get the new role at their next push, and the inventory counts those that haven't.

## What else changes

- **Each deployment records which kind of role it used,** so the inventory doesn't need to ask AWS. This is one database
  column. Deployments from before the upgrade count as shared, unless the installation already had the setting on; there,
  the first check reads each live version's role from AWS once.
- **Deleting a project always tries to remove its role,** also after the setting is turned off.
- **Platform status warns** when the setting is on and live apps still use the shared role.
- **The shared role stays.** Terraform still creates it, because previews and apps that haven't moved run with it. A rollback
  doesn't need it: it creates a new version, which gets the app's own role. Removing the shared role is a later step.

## What it doesn't do

- It doesn't change what an app may do in AWS. Apps still get no AWS permissions besides writing their own logs.
- It doesn't hide an app's settings from people with access to the AWS account (D11).
- It doesn't limit the internet addresses an app can reach (D10).

## Risks

| Risk | Answer |
|---|---|
| The controller gains permission to create IAM roles | Only under `/app2it/<name>-runtime-*`, only with the project boundary, and it can't change that boundary. The [bootstrap's platform boundary](bootstrap-terraform.md) already enforces the same limits |
| A customer's security team doesn't allow role creation | They leave the setting off. Nothing else depends on it, and the inventory then doesn't list the shared role |
| A new role isn't usable for a few seconds after it's created | The deployer already retries for 30 seconds |
| AWS's limit on roles in an account, 1,000 by default | Far above the expected number of apps, and AWS raises it on request. The guide will say so |

## Testing

- **Without AWS:** moving one app and several; a failed start keeps the old version; stopping after two failures; continuing
  after an interruption; deletion with the setting off; and the inventory at each stage.
- **On the demo, with separate approval:** turn it on with Terraform, move the live apps, and check that an app can write its
  own logs, can't write to another app's log group, and that a rollback works. The demo already has the project boundary.
- **Not planned:** a new installation from the changed example settings, because fresh AWS installs are on hold. The release
  notes must say that this wasn't tested.

## Size

Medium: one database column, a command with its API endpoint, the inventory, deletion, the example settings, and the guides.
The roles, their boundary and the controller's permissions exist and don't change.

## Decisions needed

1. **How to turn it on:** A, only for new installations by default.
2. **How existing apps move:** B, with an administrator's command.
