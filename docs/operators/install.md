---
title: Installing app2it in your AWS account
description: Install app2it in your AWS account, with a restricted installer, then operate and uninstall it.
sidebar:
  order: 1
---

This guide is for the platform team that runs app2it. app2it is single-tenant:
each installation lives in your own AWS account, and nothing depends on a
service run by anyone else. Builders who deploy apps should read
[Using app2it](../users/README.md) instead.

One run of `scripts/install.sh` takes an empty account to a working platform.
Every step is safe to rerun, so an interrupted install continues where it
stopped.

## Before you start

**AWS**
- An AWS account per environment (`dev`, `stage`, `prod`) is recommended.
  Separate environments in one account also work: each has its own resources,
  state key and name prefix (`app2it-<env>-…` by default).
- Credentials with administrator access to that account (for example
  `aws sso login` and `AWS_PROFILE`). The installer creates IAM roles, a VPC,
  Aurora, CloudFront, an ALB and an EC2 host.
- A **supported region**. Lambda Web Functions are available only in
  `us-east-1`, `us-east-2`, `us-west-2`, `ap-northeast-1` and `eu-west-1`
  (October 2026). The CloudFront certificate is always issued in `us-east-1`.
- A **platform domain** with a Route 53 public hosted zone, delegated by the
  registrar. The API is served at `api.<domain>` and every app at
  `<slug>.<domain>`. Custom domains per app are not supported.

**Tools on the machine that runs the install**
- Terraform 1.10 or newer, the AWS CLI v2, Go (the version in `go.mod`),
  Python 3 and `curl`.
- A clone of this repository. The installer builds the control-plane release
  and the log forwarder from it.

**Cost.** A minimal installation costs as little as about $7 a day (about $213 a
month) before usage: an `m7g.large` host, an ALB, WAF, a NAT gateway, a VPC
endpoint and Aurora Serverless v2 at 0.5 ACU minimum. The
[cost page](https://app2it.com/cost/) lists every resource and price.

### A small installation

These settings in `<env>.tfvars` bring the fixed cost to about $41 a month. **Set them before the first apply.**

```hcl
database_engine             = "postgres"
api_entry                   = "cloudfront"
control_plane_instance_type = "t4g.small"
control_plane_disk_gib      = 30
database_nat_instance_type  = "t4g.nano"
enable_secrets_endpoint     = false
app_firewall                = false
```

Keep `enable_codebuild_builds = true`: the server is too small to run builds itself.

| Setting | What you give up |
|---|---|
| `database_engine` | Growth. One small Amazon RDS for PostgreSQL instance doesn't scale by itself, and each app may open 10 connections instead of 20. **Changing it later makes a new, empty database** |
| `api_entry` | The API's rate limit, unless you add `api_firewall = true` for about $7 a month. CloudFront reaches the private server directly, with no load balancer |
| `control_plane_disk_gib` | Space for Git repositories. The disk can grow later but never shrink |
| `database_nat_instance_type` | Outbound traffic that recovers by itself. See [the cost page](https://app2it.com/docs/evaluate/cost/) |
| `app_firewall` | The rate limit and exploit rules in front of apps |

**Status:** tested from scratch on December 30, 2026 with v0.3.1, as an administrator and with the restricted
installer. Each took about half an hour.

## Bootstrap with Terraform (restricted installer)

Do this if the person or pipeline running the install shouldn't hold
administrator access. Your security team applies a small separate module once.
It creates a restricted installer role, its reviewed grant and the permissions
boundaries, and the installer can't change any of them. The module's reference is `infra/bootstrap/README.md` in the repository.

> **Status:** passed a live test on December 30, 2026, for a small installation with CodeBuild builds, in an account
> that already had the service-linked roles.

As the **admin**:

1. Create the state bucket:

   ```bash
   scripts/bootstrap-state.sh --region us-east-1 --environment prod
   ```

2. Copy [`examples/installer.json`](examples/installer.json) to
   `infra/aws/prod.installer.json` and fill it in, using the names the module
   will create (listed in the module README), and `state_bucket` from
   `infra/aws/prod.tfbackend`. Two values may not exist yet:
   - `controller_instance_id`: use a placeholder such as `i-00000000` until the
     main stack creates the host (step 8).
   - `hosted_zone_id`, with `create_zone`: use a placeholder such as
     `ZPLACEHOLDER` until the first apply creates the zone.

   **Remove the example's `compute_profiles` and `database_kms_key_arn`.** Their IDs are made up. You add
   `compute_profiles` in step 9, and `database_kms_key_arn` is only for a database key of your own.

   The example allows [CodeBuild builds](builds-codebuild.md), like the example Terraform settings. If you
   turn them off, set `"codebuild_builds": false` here too. For [a small installation](#a-small-installation), add
   `"database_engine": "postgres"` and `"api_entry": "cloudfront"`, to match the Terraform settings.

   Then generate the policies:

   ```bash
   make installer-policies ENV=prod
   ```

3. Review `platform-boundary.json` and `project-boundary.json` in
   `infra/bootstrap/prod.installer-policies/` with your security team.

4. Write `infra/bootstrap/prod.tfvars` with the trusted principals,
   `policy_dir = "prod.installer-policies"`, `accept_default_boundaries = true`
   and the data key and zone settings. The plan fails until the boundaries are
   accepted or you supply your own.

   Check which service-linked roles the account already has:

   ```bash
   aws iam list-roles --path-prefix /aws-service-role/ --query 'Roles[].RoleName'
   ```

   The install needs four: `AWSServiceRoleForElasticLoadBalancing`,
   `AWSServiceRoleForRDS`, `AWSServiceRoleForLambda` and
   `AWSServiceRoleForCloudFrontLogger`. Set `service_linked_roles` to only the
   ones missing, from `elasticloadbalancing`, `rds`, `lambda` and
   `cloudfront-logger`. With `api_entry = "cloudfront"`, the install needs
   `AWSServiceRoleForCloudFrontVPCOrigin` (`cloudfront-vpc`) instead of the load
   balancer's. If you have them all, leave it out. Naming one that exists
   fails the apply, and the installer can't create a missing one itself. Creating
   them hasn't been tested in a live account yet.

5. Plan, review and apply:

   ```bash
   scripts/tf.sh prod-bootstrap plan -out=bootstrap.tfplan
   scripts/tf.sh prod-bootstrap apply bootstrap.tfplan
   ```

   With `create_zone`, set `hosted_zone_id` to the `zone_id` output, rerun
   `make installer-policies ENV=prod`, and plan and apply again.

6. Copy the `next_steps` output into `infra/aws/prod.tfvars`, including
   `data_kms_key_arn` and `apps_kms_key_arn`. Without them, the main stack tries
   to create those keys itself, which the installer may not do. Wait five minutes for the new KMS alias to take effect.

As the **installer**, follow the steps of `scripts/install.sh` in order:

7. Assume the installer role. Turn on databases, routing and the log forwarder in `infra/aws/prod.tfvars`, and leave
   the host off:

   ```hcl
   enable_databases     = true
   enable_routing       = true
   enable_log_forwarder = true
   log_ingest_url       = "https://api.<domain>/internal/logs"
   ```

   Then apply the base stack:

   ```bash
   scripts/build-log-forwarder.sh
   scripts/tf.sh prod plan -out=prod.tfplan
   scripts/tf.sh prod apply prod.tfplan
   ```

   If an apply times out on the private route table's NAT route, check the plan
   again and rerun it. This happened once in testing, with no permission
   error.

   **With `database_nat_instance_type`** (a small installation), this step creates a server too:
   - Set `control_plane_ami_id` before you plan. The installer may not look up Amazon's current image. As the admin:

     ```bash
     aws ssm get-parameter --query Parameter.Value --output text \
       --name /aws/service/ami-amazon-linux-latest/al2023-ami-kernel-default-arm64
     ```

   - **Expect the apply to stop at `aws_instance.nat`.** Do step 9 now, with both profiles, then plan and apply this
     step again. The host in step 8 then launches without stopping.

8. Upload the release (`APP2IT_ENV=prod scripts/upload-control-plane-release.sh`).
   Set its digests, `enable_control_plane_host = true` and
   `control_plane_ami_id` in `infra/aws/prod.tfvars`, then apply. Unless you already did step 9, **expect this
   to stop at the host launch** with `ec2:DescribeImages` denied. The grant can't
   name the host's subnet and security group until they exist.

As the **admin**:

9. Add `compute_profiles` to `infra/aws/prod.installer.json` with the real AMI,
   subnet (`aws_subnet.private[0]`) and security group
   (`aws_security_group.control_plane[0]`), rerun
   `make installer-policies ENV=prod`, and plan and apply the bootstrap again.
   Only the grant changes.

   The instance type and `disk_gib` must match the Terraform settings: `t4g.small` and 30 for a small installation,
   not the example's `m7g.large` and 100. A small installation also needs a second profile, for its network server:

   ```json
   "nat": {
     "ami_id": "<the same AMI>",
     "instance_type": "t4g.nano",
     "subnet_id": "<aws_subnet.public[0]>",
     "security_group_ids": ["<aws_security_group.nat[0]>"],
     "disk_gib": 8
   }
   ```

As the **installer**:

10. Apply the main stack again. The host launches.

As the **admin**:

11. Set `controller_instance_id` to the real instance ID, rerun
    `make installer-policies ENV=prod`, and plan and apply the bootstrap again.
    Only the grant changes. Until then the installer can't send the host upgrade
    command, because that permission names this one instance.

As the **installer**:

12. Finish with the install script. It finds the earlier steps done, then configures the host and gives the first admin
    their token:

    ```bash
    APP2IT_STATE_BUCKET=<state bucket> scripts/install.sh prod --admin-email you@example.com
    ```

    `APP2IT_STATE_BUCKET` is needed because the installer may not change the state bucket's settings. Add the `--oidc-…`
    options to connect single sign-on now. If you installed a published release, set `APP2IT_RELEASE_DIR` and
    `APP2IT_RELEASE_VERSION` again.

**Teardown:** run all of it as the **admin**. The installer deliberately can't
delete data. Follow [Uninstall](#uninstall), then run
`scripts/tf.sh prod-bootstrap destroy`. The zone must be empty first. The data
key enters its deletion window.

**Without Terraform:** see [AWS permissions](aws-permissions.md#assemble-the-complete-installer-grant)
to generate the grant and create the same resources with your own tooling.

## Install

1. Create the environment's settings from the example. The file is ignored by
   Git; keep it with your other private operations files.

   ```bash
   cp infra/aws/example.tfvars infra/aws/prod.tfvars
   ```

   Set `account_id`, `region`, `environment`, `app_domain` and
   `app_hosted_zone_id`. For production, also set `force_destroy = false`.

   Each build runs in its own CodeBuild MicroVM. To run builds in containers on the host instead, set
   `enable_codebuild_builds = false`. See [CodeBuild builds](builds-codebuild.md).

2. Run the installer with the first admin's email address:

   ```bash
   scripts/install.sh prod --admin-email platform-team@example.com
   ```

   Each `terraform apply` shows its plan and waits for you to approve it. Add
   `--yes` to approve automatically, for example in a pipeline.

3. Sign in with the admin token the installer wrote (by default
   `~/app2it-<env>-admin-token`, mode 0600), then delete the file:

   ```bash
   app2it login --api-url https://api.apps.example.com < ~/app2it-prod-admin-token
   rm ~/app2it-prod-admin-token
   ```

4. Create accounts for your builders. Each gets a token, shown once:

   ```bash
   app2it admin create-user --email dev@example.com
   ```

   Disabling, removing and auditing accounts is covered in
   [Managing users](users.md); organizations, teams and project roles in
   [Organizations, teams and access](access.md).

**Until you connect [single sign-on](sso.md), every app is public:** anyone with the link can open it. app2it needs your
identity provider to ask visitors to sign in. Connect it before builders deploy anything private, or during the install
with the `--oidc-…` options.

### What the installer does

| Step | What happens | Done when |
|---|---|---|
| 1. Terraform state | `scripts/bootstrap-state.sh` creates the state bucket `app2it-tfstate-<account>` (versioned, encrypted, TLS only) and writes `infra/aws/<env>.tfbackend`. | The bucket and file exist |
| 2. Base stack | Turns on databases, routing and the log forwarder in `<env>.tfvars` and applies: the VPC, Aurora, the CloudFront wildcard distribution and certificate, and the log forwarder. | The apply finishes |
| 3. Release | Builds the control plane for Linux arm64, uploads it to the bundle bucket under its SHA-256 digest, and records both digests in `<env>.tfvars`. Skipped when digests are already recorded. | The digests are in the tfvars |
| 4. Host | Turns on the control-plane host and applies: the EC2 instance (private subnet, SSM only), the ALB with WAF, `api.<domain>`, and the CodeBuild project for builds. | The apply finishes |
| 5. Configuration | `cmd/host-config` writes the daemons' settings and generated credentials to Secrets Manager. The host was waiting for this; it now installs and starts the daemons. | The secret has a value |
| 6. First admin | Waits for `https://api.<domain>/healthz`. Then it signs in with the generated bootstrap token, creates the admin's own token, revokes the bootstrap token and removes it from the configuration. | The bootstrap token is retired |

After step 5 the host installs Docker and the daemons and migrates the
metadata database before the API answers. The installer waits up to 40
minutes. If the host is not healthy by then, read its bootstrap log
through Session Manager (`journalctl -t app2it-bootstrap`) and rerun the
installer.

### Check an installation

```bash
scripts/install.sh prod --check
```

This reports each step as done or pending and changes nothing. It never prints
secret values.

## Operating an installation

All Terraform commands go through `scripts/tf.sh <env>`, which picks the
environment's state and settings and refuses credentials for another account.
See `infra/aws/README.md` in the repository.

```bash
scripts/tf.sh prod plan                        # should show no changes
APP2IT_ENV=prod scripts/upload-control-plane-release.sh
APP2IT_ENV=prod scripts/upgrade-control-plane.sh <release sha256> <installer sha256>
```

After an upgrade, record the new digests in `<env>.tfvars`. See [Releases](releases.md) for verifying and rolling back a release.

## Deploy checks

New installs stop deploys that contain secrets, use a malicious or critically vulnerable package, or have no active owner. The sign-in check starts in
`block` if you pass the single sign-on options to the installer, and in `report` otherwise. See
[Deploy checks](deploy-checks.md).

## App log retention

The control plane keeps each app's logs for 90 days in CloudWatch Logs by default, set on every deploy.
Change it with `app_log_retention_days` in `infra/aws/<env>.tfvars`, apply Terraform, then run
`scripts/configure.sh` with no options, which rewrites the settings from Terraform and restarts. `0`
keeps logs indefinitely. Existing apps pick it up on their next deploy.

## Changing settings later

`scripts/configure.sh` changes an installation's settings and restarts the control plane to apply
them, for example single sign-on or a deploy check mode. With no options, it rewrites the settings
from Terraform's outputs, which picks up a changed variable after an apply. `scripts/restart-control-plane.sh` restarts
it alone. Both use the release digests in `infra/aws/<env>.tfvars`, so keep those current after an
upgrade.

## Security

[Security and ISO 27001](security.md) covers the architecture, encryption
(including bringing your own KMS key), shared responsibility and the Annex A
control mapping.

## Uninstall

Apps' Web Functions are created by the control plane, not by Terraform, so
remove them first with `app2it projects delete <slug> --confirm <slug>`. If a project has a
database, delete that first with `app2it db destroy --project <slug> --confirm <slug>`. Deletion
continues in the background: wait at least ten minutes after the last one, and
for each project's `<prefix>-<env>-runtime-*` role to disappear, before going on,
because destroying the host would strand the rest.

The database has deletion protection on by default. Set
`database_deletion_protection = false` and apply, only after exporting any data
you need.

The wildcard certificate's validation record has `prevent_destroy`, so `destroy`
stops with "Instance cannot be destroyed", naming
`aws_route53_record.certificate`. Stop tracking the record, then destroy:

```bash
scripts/tf.sh prod state rm 'aws_route53_record.certificate["*.apps.example.com"]'
scripts/tf.sh prod plan -destroy -out=destroy.tfplan
scripts/tf.sh prod apply destroy.tfplan
```

If it fails with "Failed to persist state", don't apply again. Terraform saved
the state to `infra/aws/errored.tfstate`. Run
`scripts/tf.sh prod state push errored.tfstate`, then plan and apply the destroy
again, and delete the file once that succeeds.

Terraform leaves these behind on purpose. Delete them when you no longer need
them:
- the validation CNAME in your hosted zone, shown as `_<hash>.<app_domain>`;
- the database's last snapshot, `<prefix>-<env>-aurora-final` or `<prefix>-<env>-postgres-final`;
- the host's root disk, which holds the Git repositories
  (`delete_on_termination = false`);
- the log group `/aws/lambda/<prefix>-<env>-log-forwarder`.

Secrets and KMS keys stay in their recovery or deletion windows, which blocks
reusing those names until they end. With `force_destroy = false`, the bundle and
repository-backup buckets must be emptied by hand. The state bucket is not part
of the stack; delete it last if nothing else uses it.

## Known limits

- One control-plane host per installation, with no high availability yet.
- Build code can reach any public address, unless you use
  [disposable EC2 builds](builds.md).
- By default the installer builds the release from your clone. To install a
  signed release instead, see [Releases](releases.md).
