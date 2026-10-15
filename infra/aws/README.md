# AWS Infrastructure for appit (Terraform)

Creates the account-level prerequisites for deploying to Lambda Web Functions (`DEPLOYER=lambdaweb`, DECISIONS.md D9):

| Resource | Purpose |
|---|---|
| Versioned S3 bucket `appit-<env>-bundles-…` | Build bundles. Web Functions load code by object version. Lambda may read it, only for this account; TLS is required, public access is blocked, and objects are encrypted with SSE-S3. |
| IAM role `appit-<env>-webfunction-execution` | Assumed by every Web Function (V1 shares one role). Has CloudWatch Logs access. |
| IAM policy `appit-<env>-control-plane` (optional) | What the control plane's credentials need: manage Web Functions, pass the execution role, upload bundles. Attach it with `operator_user_names` or `operator_role_names`. |

The Web Functions themselves are created by appit's deployer on each deploy, not by Terraform.

## Usage

Requires Terraform 1.10+ (for S3 state locking) and AWS credentials allowed to create S3 buckets and IAM roles and policies (for example `AWS_PROFILE=<admin-profile>`, or `aws sso login`).

```bash
cd infra/aws
cp example.tfvars terraform.tfvars    # set region and operator_user_names
terraform init
terraform apply

terraform output -raw control_plane_env   # env vars for the control plane
```

### State

State lives in S3, not on any one machine (`backend "s3"` in `versions.tf`):
`s3://appit-tfstate-123456789012/appit/dev/terraform.tfstate`. Each run takes a
lock (`use_lockfile`), so two people or sessions can't apply at once. The
bucket is created outside this configuration, because a configuration can't
store its own state in a bucket it manages. It was made with the AWS CLI on
2026-10-14: versioned, AES256, public access blocked, TLS only, old state
versions kept 90 days.

* Never commit state or saved plans. Generate a fresh plan before each apply.
* To restore an earlier state, pick a version with
  `aws s3api list-object-versions --bucket appit-tfstate-123456789012 --prefix appit/dev/`,
  then copy it back over the current object.
* The pre-migration local copies are in `state-backups/` (gitignored); delete
  them once the S3 state has been in use for a while.

Then, from the repository root, run the real-AWS deployer test. It deploys a tiny app, logs the cold start, and deletes the function:

```bash
scripts/aws-real-test.sh
```

Tear down with `terraform destroy`. With `force_destroy = true` (the dev default), this also deletes stored bundles.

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
