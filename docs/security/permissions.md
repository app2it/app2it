---
title: AWS permissions
description: The identities app2it uses in your AWS account, what each can do, and how the least-privilege install works.
sidebar:
  order: 3
---

app2it doesn't need account administrator credentials for normal operation. Installing can use a restricted role that can't change its own permissions.

## Who can do what

| Identity | Used for | Scope |
|---|---|---|
| Your security admin | Applying the bootstrap: the roles, boundaries, state and keys | Yours. Never given to builders or stored in app2it |
| Installer role | Reviewed Terraform changes and upgrades | This install's resource names, Region, network, buckets and hosted zone |
| Control-plane role | Deploying apps, creating databases, moving bundles, publishing pages, launching build VMs or CodeBuild builds | app2it's own functions, buckets, secrets and keys |
| Project runtime role | Running one app | Its own log groups, with no ability to create resources |
| Build VM, on EC2 | Untrusted build scripts | No instance profile or platform AWS credentials |
| Build VM, on CodeBuild | Untrusted build scripts | A role that can only write build logs. Build steps are blocked from reaching it |
| Filtering proxy | Registry access for build VMs | No instance profile; network access limited separately |

## The least-privilege install

1. **Your security team applies the bootstrap.** A small Terraform module creates the installer role, its grant and two permissions boundaries. You review generated JSON before applying it.
2. **The restricted installer installs the platform.** It can launch only the approved image, subnet and instance profile. It can't delete data or edit its own role.
3. **The running platform stays inside a boundary.** Runtime roles are created under the project boundary and can't be widened.

You can also run Terraform only through your own pipeline, so that app2it receives just the resulting control-plane role. Ending the installer's session after an upgrade doesn't stop deployments.

## How to verify it yourself

With the [source](https://github.com/app2it/app2it):

1. Review the actions, resources and conditions in the generated policies, and the trust policy on the installer role.
2. Validate them with IAM Access Analyzer. That checks syntax and best practices, not whether they work.
3. Rerun the simulator checks against your account.
4. As the restricted role, try actions that must fail: another image, subnet, role or Region, an oversized instance, removing a boundary, and writing outside the install.
5. Keep the CloudTrail records.

## Known limits

- **IAM isn't a spending cap.** Allowed resources can still be created in volume, until quotas or your own controls stop them.
- **Some AWS services allow only request-tag checks,** so the installer could adopt an existing untagged resource in a few cases.
- **CloudFormation stacks are limited by the installer's own grant,** rather than by what's in the template.
- **Usage metrics read across the account.** `cloudwatch:GetMetricData` has no resource-level permissions, so the read-only grant covers every metric in the account.
- **Brand-new AWS accounts haven't been tested end to end.** Our tests ran in an account that already had the required service-linked roles.

Results are on the [evidence](/docs/security/evidence/) page.
