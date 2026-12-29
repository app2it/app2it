# A separate AWS role for each app

**Status:** built December 29, 2026, for v0.3.0. Not yet tried on AWS as the default.

## Problem

By default every app ran with the same AWS role (S5 and D6 in the [security review](security-review-2026-12.md)). That role
can write to every CloudWatch log group in the account, so one app's code could write to another app's log group, create log
groups, and add to the bill. It can't read logs, and it has no other permissions.

app2it could already give each app its own role, limited to that app's log groups, but the setting was off by default.

## Decision

**Each app gets its own role, by default, and no shared role is created.** `enable_project_execution_roles = false` still
creates one shared role instead, for two cases:

- a customer whose AWS account doesn't allow the control plane to create roles
- test environments where the control plane doesn't run in AWS, which the real-AWS test scripts use

The first design also had a command to move existing apps, a database column recording each app's role, and warnings about
apps that hadn't moved. **Those were dropped on December 29, 2026:** app2it is early and has no outside installations, so
there are no apps to move.

## How it works

- The control plane creates the role at an app's first deployment and removes it when the project is deleted. The code
  existed and didn't change.
- It may create roles only under `/app2it/<name>-runtime-*`, and only with the project permissions boundary, which it can't
  change. The [bootstrap's platform boundary](bootstrap-terraform.md) enforces the same limits.
- **A failure never falls back to a shared role.** The deployment fails, and the live version keeps running.
- **The installer's first Terraform apply creates neither kind of role.** That apply runs before the control plane's server
  exists, and a restricted installer role can't delete roles, so a shared role created then couldn't be removed.

## What it doesn't do

- It doesn't hide an app's settings from people with access to the AWS account (D11).
- It doesn't limit the internet addresses an app can reach (D10).

## Changing an installation

Nothing moves apps automatically. When an installation with a shared role gets this version:

1. The next Terraform apply deletes the shared role. A restricted installer role can't, so an AWS administrator must.
2. Apps still using that role must be deployed again.

## Limits

- AWS allows 1,000 roles in an account by default, and raises that on request.
- A new role isn't usable for a few seconds. The deployer retries for 30 seconds.
