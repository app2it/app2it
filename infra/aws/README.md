# AWS Infrastructure for app2it (Terraform)

Creates the account-level prerequisites for deploying to Lambda Web Functions (`DEPLOYER=lambdaweb`):

| Resource | Purpose |
|---|---|
| Versioned S3 bucket `app2it-<env>-bundles-…` | Build bundles. Web Functions load code by object version. Lambda may read it, only for this account; TLS is required, public access is blocked, and objects are encrypted with SSE-S3. |
| Versioned S3 bucket `app2it-<env>-pages-…` (with routing and the host) | Single pages. Only the wildcard distribution may read, and only each page's live file; the control plane writes. TLS is required, public access is blocked, and objects are encrypted with SSE-S3. |
| IAM permissions boundary for apps | The most any app's role may do: write its own logs. The control plane creates one role for each app under it. With `enable_project_execution_roles = false`, every app shares the role `app2it-<env>-webfunction-execution` instead. |
| IAM policy `app2it-<env>-control-plane` (optional) | What the control plane's credentials need: manage Web Functions, pass the execution role, upload bundles. Attach it with `operator_user_names` or `operator_role_names`. |

The Web Functions themselves are created by app2it's deployer on each deploy, not by Terraform.

Customer security teams should start with [AWS permissions](../../docs/operators/aws-permissions.md).
It separates installation from runtime identities and explains optional
customer-owned platform and project permissions boundaries.

## Usage

For a complete installation (state, both applies, the release, host
configuration and the first admin), use `scripts/install.sh`; see
[Installing app2it](../../docs/operators/install.md). The commands below are
the individual steps.

Requires Terraform 1.10+ (for S3 state locking) and AWS credentials allowed to create S3 buckets and IAM roles and policies (for example `AWS_PROFILE=<admin-profile>`, or `aws sso login`).

Run Terraform through `scripts/tf.sh <environment>` from the repository root.
It uses that environment's backend and variables (see Environments below).

```bash
# Once per account and environment: the state bucket and dev.tfbackend.
scripts/bootstrap-state.sh --region us-east-1 --environment dev

cp infra/aws/example.tfvars infra/aws/dev.tfvars   # set account_id, region, operator_user_names
scripts/tf.sh dev plan
scripts/tf.sh dev apply

scripts/tf.sh dev output -raw control_plane_env   # env vars for the control plane
```

### Environments

Each environment (for example `dev`, `stage`, `prod`) is a separate stack with
the same code: its own state key, its own `<env>.tfvars` and, ideally, its own
AWS account. Both per-environment files live in `infra/aws` and are ignored by
Git, because they hold installation-specific values.

| File | Holds | Made by |
|---|---|---|
| `<env>.tfbackend` | State bucket, key and region | `scripts/bootstrap-state.sh` |
| `<env>.tfvars` | `account_id`, `region`, feature flags, release digests | You, from `example.tfvars` |

`scripts/tf.sh <env> <command> [args]`:

* reinitializes the backend whenever the working directory points at another
  environment's state, so commands never run against the wrong state;
* passes `-var-file=<env>.tfvars -var environment=<env>` to `plan`, `apply`,
  `destroy`, `import`, `refresh` and `console`, and stops if the file declares
  a different `environment`;
* stops if `terraform.tfvars` or `*.auto.tfvars` exists, since Terraform would
  load it for every environment.

`account_id` is required. The AWS providers set `allowed_account_ids` to it, so
Terraform refuses to run with credentials for any other account. The scripts
that read outputs (`aws-real-test.sh`, `aws-db-test.py`, `aws-routing-test.py`,
and the release upload and upgrade scripts) act on `APP2IT_ENV`, default `dev`.
The upload and upgrade scripts also check that your credentials are for that
environment's account before changing anything.

Saved plans don't work through the wrapper (Terraform rejects variables when
applying a plan file), and they aren't kept anyway: review `plan`, then `apply`.

### State

State lives in S3, not on any one machine. The backend in `versions.tf` is a
partial configuration (`backend "s3" {}`): the bucket, key and region come from
`<env>.tfbackend`, which is per installation and ignored by Git, like
`<env>.tfvars`. `example.tfbackend` shows the format.

`scripts/bootstrap-state.sh` creates the bucket `<prefix>-tfstate-<account>`
(prefix `app2it` unless `--name-prefix` is given) and writes the backend file.
It is safe to rerun: an existing bucket keeps its contents and gets its
settings reapplied (versioned, AES256, public access blocked, TLS only, old
state versions kept 90 days). One bucket serves every environment in an
account; each environment has its own key, `<prefix>/<env>/terraform.tfstate`,
and lock (`use_lockfile`), so two people or sessions can't apply at once. The
bucket is created outside this configuration, because a configuration can't
store its own state in a bucket it manages.

* `scripts/tf.sh` reinitializes for you when you switch environments. If you
  run `terraform` directly, init with `-reconfigure -backend-config=<env>.tfbackend`
  first and pass `-var-file=<env>.tfvars`.
* Never commit state, saved plans or `.tfbackend` files. Generate a fresh plan
  before each apply.
* To restore an earlier state, pick a version with
  `aws s3api list-object-versions --bucket <state bucket> --prefix <prefix>/<env>/`,
  then copy it back over the current object.

Then, from the repository root, run the real-AWS deployer test. It deploys a tiny app, logs the cold start, and deletes the function:

```bash
scripts/aws-real-test.sh
```

Tear down with `scripts/tf.sh <env> destroy`. With `force_destroy = true` (the dev default), this also deletes stored bundles.

## Costs

The bucket and role cost almost nothing. Each real-AWS test run creates one Web Function for a few minutes: billed active CPU time plus memory while an environment exists, and CloudWatch Logs storage. Log groups under `/aws/lambda/web/` never expire by default; set retention if you run the test often.

## Verified in the first real-AWS run (October 13, 2026)

The first deploy and a subsequent revision both served HTTP 200 in us-east-1.
The service principal is `lambda.amazonaws.com`, and the versioned bucket's
account-scoped read policy works. Execution-role trust follows AWS's documented
service-principal policy: an `aws:SourceAccount` condition on that trust caused
assume-role validation failures and was removed. The operator's `iam:PassRole`
permission remains scoped to the execution role and Lambda service.

The operator policy passes AWS Access Analyzer validation. The real test used
existing operator credentials; execution with credentials restricted exclusively
to this policy remains untested. The test deletes only its `prj_test*` bundle
versions; the policy grants cleanup for that prefix without allowing deletion
of production bundles. The test waits for its temporary function to disappear.
CloudWatch log groups are retained, as are Terraform's bucket, role, and policy.

The deployer also waits for endpoint readiness separately from revision readiness,
because AWS rejected an update while the first endpoint was still `Pending`.
See [`docs/research/lambda-web-functions.md`](../../docs/research/lambda-web-functions.md)
for the observations and cold-start samples.
