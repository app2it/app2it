# Customer bootstrap (Terraform)

This root module brings a fresh AWS account to the point where appit's
restricted installer can install the platform. A customer security or
admin identity applies it once per installation. It replaces the hand-run AWS
CLI bootstrap from the first acceptance run.

It creates:

| Resource | Notes |
|---|---|
| `<name>-platform-boundary`, `<name>-project-boundary` | Permissions boundaries. Created here and attached to nothing; the main stack attaches them to the roles it creates. |
| `<name>-installer` role | Trusted by `installer_trusted_principal_arns`, with optional MFA and external-ID conditions. |
| `<name>-installer-managed-NN` policies, optional `<name>-installer-inline-01` | The generated installer grant, attached to the installer role. |
| KMS key and `alias/<name>-data` (`create_data_key`, default on) | The customer data key for the main stack's audit log and backups. |
| Delegated hosted zone and NS record (`create_zone`) | For the platform domain. |
| Service-linked roles (`service_linked_roles`) | Any of `elasticloadbalancing`, `rds`, `lambda` (for the Network Connector), `cloudfront-logger` (for function logging) and `cloudfront-vpc` (for `api_entry = "cloudfront"`). Account-wide, so none by default. |

The service-linked role names follow AWS's documented names and the main
stack's needs. Their necessity in a completely fresh account has **not** been
live-verified: the account used for the acceptance runs already had
all four. Name only the roles the account lacks, from
`aws iam list-roles --path-prefix /aws-service-role/`; creating one that exists
fails. Destroying this module deletes the ones it created, unless AWS refuses
because they're in use, so run `terraform state rm` on any you want to keep.

`<name>` is `<name_prefix>-<environment>`, the same naming as the main stack.

## Who applies it

The admin, **never the installer**. The main stack runs as the installer; if it
managed the installer's own role, grant or boundaries, the installer could
rewrite its own permissions. So this module has its own state key
(`<prefix>/<env>/bootstrap.tfstate`), and the installer grant explicitly denies
the installer any change to its own role or to either boundary.

## Order of operations (new installation)

1. As admin, create the state bucket and `infra/aws/<env>.tfbackend`:
   `scripts/bootstrap-state.sh --region <region> --environment <env>`.
2. Write `infra/aws/<env>.installer.json` from
   `docs/operators/examples/installer.json`, with the names this module will
   create. These don't exist yet, and the module rejects any others:
   - `installer_role_arn`: `arn:aws:iam::<account>:role/<name>-installer`
   - `platform_boundary_arn`: `arn:aws:iam::<account>:policy/<name>-platform-boundary`
   - `project_boundary_arn`: `arn:aws:iam::<account>:policy/<name>-project-boundary`
   - `data_kms_key_alias`: `alias/<name>-data`
   - `state_bucket`: the bucket in `infra/aws/<env>.tfbackend`. The module can't
     check this one; a wrong bucket shows up as `AccessDenied` on the installer's
     first plan.

   The host doesn't exist yet either, so set `controller_instance_id` to a
   placeholder such as `i-00000000` (see step 8), and leave out
   `compute_profiles` (see step 7).

   Then generate the policies: `make installer-policies ENV=<env>`. This
   replaces `infra/bootstrap/<env>.installer-policies/` (gitignored) with the
   grant, `manifest.json` and both boundaries, and leaves the previous directory
   in place if generation fails. It checks the grant with IAM Access Analyzer,
   which is read-only, and fails on an `ERROR` or `SECURITY_WARNING` finding.
   The boundaries aren't sent to Access Analyzer. `VALIDATE=0` skips the check
   for offline use.
3. **Review the boundaries** with your security team:
   `platform-boundary.json` and `project-boundary.json` in that directory. Then
   set `accept_default_boundaries = true`, or supply your own documents as
   `platform_boundary_json` and `project_boundary_json`. The plan fails until
   you do one of these. One custom document alone is refused, even with
   `accept_default_boundaries`.
4. As admin: `scripts/tf.sh <env>-bootstrap plan -out=bootstrap.tfplan`,
   review the plan, then apply it.
5. Copy the `next_steps` output into `infra/aws/<env>.tfvars`. In particular,
   set `data_kms_key_arn` to this key: without it, the main stack creates a
   second data key and fails on the duplicate `alias/<name>-data`. Set
   `apps_kms_key_arn` too: the installer can't create a key with its own policy.
6. Assume the installer role and run the main stack (`scripts/tf.sh <env> …`):
   the base stack, then the release upload, then the host. The first host apply
   stops at the launch with `ec2:DescribeImages` denied. That's expected.
7. As admin, add `compute_profiles` to the config with the real AMI, subnet and
   security group, rerun `make installer-policies ENV=<env>` and apply this
   module again. Only the grant policies change. Then apply the main stack again
   as the installer; the host launches. The grant can't name these IDs earlier,
   because the main stack creates the subnet and security group.
8. As admin, once the main stack has created the host, set
   `controller_instance_id` to its real ID, rerun
   `make installer-policies ENV=<env>` and apply this module again. Only the
   grant policies change. The grant scopes the host upgrade command to this one
   instance, so the installer can't send it before this step.

**KMS alias propagation:** a new or changed KMS alias can take up to five
minutes to take effect. The installer grant names the data key through
`kms:ResourceAliases`, so wait five minutes after the first apply before the
first main-stack install. An early `AccessDenied` on `kms:DescribeKey` for the
audit log group is this delay; retry after the wait.

**With `create_zone`:** the generated grant names the hosted zone by ID, which
exists only after the first apply, but the generator needs a well-formed ID. So:
1. Generate with `app_domain` set to `zone_name` and a placeholder
   `hosted_zone_id`, such as `ZPLACEHOLDER`. A grant for a zone that doesn't
   exist gives the installer nothing.
2. Apply. This creates the zone, and the `delegated_zone` check warns.
3. Set `hosted_zone_id` to the `zone_id` output, rerun
   `make installer-policies ENV=<env>` and apply again; only the grant policies
   change. The check then passes.

Skip this by delegating the zone yourself first and leaving `create_zone` off.

## Example `<env>-bootstrap` variables

```hcl
name_prefix                      = "appit"
environment                      = "acc"
region                           = "us-east-1"
installer_trusted_principal_arns = ["arn:aws:iam::123456789012:role/platform-admin"]
require_mfa                      = false # the trusted principal is a role (see below)
policy_dir                       = "acc.installer-policies"
accept_default_boundaries        = true  # after the security review
tags                             = { owner = "platform-security" }
```

## Checks

The module reads only generated files and runs no code at plan time, so the
plan shows exactly the reviewed JSON. It refuses (a `check` warning plus a
precondition that blocks the installer role and policies) when:
- there are no policy files, or more managed policies than `manifest.json`'s
  `max_managed_policies` (IAM's default quota is 10 per role; raise both together,
  up to 20);
- a policy file's SHA-256 differs from `manifest.json`, a manifest entry has no
  file, or a policy file isn't in the manifest (edited or stale output);
- a generated default boundary is missing or its SHA-256 differs from the
  manifest's `boundaries` entry (custom boundary documents don't use these
  generated hashes);
- the manifest's recorded inputs (account, Region, installation, the three ARNs
  and, with `create_data_key`, the alias) differ from this module's names. This
  also stops a run with credentials for the wrong account.

Trust: every entry must be an exact IAM role or user ARN in the `aws`,
`aws-us-gov` or `aws-cn` partition; empty, malformed, unsupported and wildcard
principals are rejected. Account-root trust needs
`allow_account_root_trust = true`. `require_mfa` (default on) adds
`aws:MultiFactorAuthPresent`. Role sessions, including IAM Identity Center and
role chaining, don't carry MFA context, so set it to `false` when the trusted
principals are roles; use `external_id` or a narrow role instead. A chained
role session is limited to one hour whatever `installer_max_session_hours` says.

## Tags and the installer

`app2it:installation = <name>` is the installer grant's ownership tag: the
installer manages KMS keys, secrets, EC2, RDS and other resources that carry it.
So the module never sets it as a provider default tag and rejects it in `tags`:
- **The data key doesn't carry it.** The key is customer-owned; with the tag,
  the grant's `ManageOwnedKeys` would let the installer delete or repoint its
  alias and change its description. Without it, the grant's adoption deny stops
  the installer tagging the key as its own.
- **The IAM resources and the zone carry it,** for inventory. The grant scopes
  IAM by exact ARN (and denies the installer role and both boundaries outright)
  and Route 53 by zone ID, so the tag grants nothing there.
- **Service-linked roles don't carry it.** They are account-wide.

`tags` applies to every resource through the provider's default tags.

## Teardown

Destroy the main stack and clean up its data first (the acceptance teardown
steps), then destroy this module as admin. The data key enters its deletion
window (`data_key_deletion_window_days`, default 30).

## Tests

`terraform -chdir=infra/bootstrap test` runs plan-only tests with a mocked AWS
provider; they never call AWS. The fixtures are generated; see
`tests/fixtures/README.md`.
