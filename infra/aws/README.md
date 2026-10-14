# AWS Infrastructure for appit (Terraform)

Creates the account-level prerequisites for deploying to Lambda Web Functions (`DEPLOYER=lambdaweb`, DECISIONS.md D9):

| Resource | Purpose |
|---|---|
| Versioned S3 bucket `appit-<env>-bundles-…` | Build bundles. Web Functions load code by object version. Lambda may read it, only for this account; TLS is required, public access is blocked, and objects are encrypted with SSE-S3. |
| IAM role `appit-<env>-webfunction-execution` | Assumed by every Web Function (V1 shares one role). Has CloudWatch Logs access. |
| IAM policy `appit-<env>-control-plane` (optional) | What the control plane's credentials need: manage Web Functions, pass the execution role, upload bundles. Attach it with `operator_user_names` or `operator_role_names`. |

The Web Functions themselves are created by appit's deployer on each deploy, not by Terraform.

## Usage

Requires Terraform 1.6+ and AWS credentials allowed to create S3 buckets and IAM roles and policies (for example `AWS_PROFILE=<admin-profile>`, or `aws sso login`).

```bash
cd infra/aws
cp example.tfvars terraform.tfvars    # set region and operator_user_names
terraform init
terraform apply

terraform output -raw control_plane_env   # env vars for the control plane
```

Then, from the repository root, run the real-AWS deployer test. It deploys a tiny app, logs the cold start, and deletes the function:

```bash
scripts/aws-real-test.sh
```

Tear down with `terraform destroy`. With `force_destroy = true` (the dev default), this also deletes stored bundles.

## Costs

The bucket and role cost almost nothing. Each real-AWS test run creates one Web Function for a few minutes: billed active CPU time plus memory while an environment exists, and CloudWatch Logs storage. Log groups under `/aws/lambda/web/` never expire by default; set retention if you run the test often.

## Unverified until the first apply

Lambda Web Functions launched on October 12, 2026. These follow launch-week sources (see `docs/research/lambda-web-functions.md`) and may need adjusting:

* **The IAM action names** for managing Web Functions. The policy uses `lambda:*WebFunction*` plus resource policy and tag actions. If `AccessDenied` names an action, add it to the policy.
* **The service principal** reading bundles and assuming the role (`lambda.amazonaws.com`).
* **Whether the bucket policy** (Lambda read access, scoped by `aws:SourceAccount`) is enough for revisions to load code.

Record what you find in `docs/research/lambda-web-functions.md` and `DECISIONS.md`.
