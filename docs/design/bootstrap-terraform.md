# Customer bootstrap as Terraform (planned)

Status: **designed November 5, 2026 (D93)**; see `docs/superpowers/specs/2026-11-05-customer-bootstrap-design.md`, which supersedes the open questions below. Originally planned October 18, 2026. Follows the AWS
acceptance run (D57), where the security bootstrap was done with ad-hoc AWS CLI
commands. Tracked as a future roadmap item ([roadmap.md](roadmap.md#future-after-v3)),
to be picked up when a first customer installation is in sight.

## Problem

Before the main stack (`infra/aws`) can run as the restricted installer role,
a customer administrator must create things the installer is deliberately not
allowed to manage:

| Item | Today |
|---|---|
| State bucket, key and lock | `scripts/bootstrap-state.sh` (CLI, idempotent) |
| Platform and project permissions boundaries | Hand-written JSON, `aws iam create-policy` |
| Installer role and trust | Hand-written trust JSON, `aws iam create-role` |
| Installer grant (up to 10 managed policies plus one inline) | `scripts/installer-policy.py` generates JSON; an uncommitted shell loop created, versioned, attached and pruned the policies |
| Customer data KMS key (needed when the grant restricts KMS) | Hand-written key policy, `aws kms create-key` |
| Delegated DNS zone (optional) | `aws route53` commands |

The CLI path worked but has no plan or diff, no drift detection, no single
teardown, and the policy publish loop silently stopped part-way once during
acceptance. Every customer would repeat it by hand.

## Why a separate root module, not part of `infra/aws`

The main stack runs **as the installer**. If it managed the installer's role,
policies or boundaries, the installer could rewrite its own permissions, which
the whole D44–D56 design exists to prevent. The bootstrap is therefore its own
root module, applied by a customer security or admin identity, with its own
state key. The installer grant contains no permission on any bootstrap
resource (already enforced by the IAM component's explicit denies).

The Python generators stay the source of truth for policy content. They run
offline, have unit tests, AWS authorization snapshots, the simulator and
Access Analyzer checks, and the same output serves customers who use
CloudFormation or a ticket to their IAM team instead of Terraform. Terraform
only publishes what they generate.

## Design

New root module `infra/bootstrap/`, one instance per installation:

- **Backend:** the existing state bucket from `bootstrap-state.sh` (which stays:
  a state bucket cannot hold its own creation), key
  `<prefix>/<env>/bootstrap.tfstate`, separate from the main stack's key. The
  state-access policy for the installer (from `state-policy.py`) does not
  cover this key.
- **Inputs:** `name_prefix`, `environment`, `region`, `installer_trusted_principal_arns`
  (no wildcards; validation rejects `*` and account roots unless
  `allow_account_root_trust` is set), optional `require_mfa` / `external_id`,
  the generated policy directory, boundary policy documents (the
  boundaries reviewed for acceptance, added as examples under
  `docs/operators/examples/`, overridable by the customer's security team), and toggles for the data key and zone.
- **Resources:**
  - `aws_iam_policy` for the platform and project boundaries.
  - `aws_iam_role` for the installer with the trust above and
    `max_session_duration` set for long applies.
  - `aws_iam_policy` plus `aws_iam_role_policy_attachment` for each
    `managed-NN.json`, and `aws_iam_role_policy` for `inline-01.json` if it
    exists. Terraform handles versions, so the hand-written prune logic goes away.
  - Optional `aws_kms_key` for customer data, with a key policy that passes the
    installer grant's lockout check. Its ARN is an output that feeds
    `data_kms_key_arn` in the main stack's `<env>.installer.json`.
  - Optional delegated `aws_route53_zone` plus the NS record in a parent zone
    the bootstrap identity can write.
  - Optional service-linked roles for a first-use account (ELB, RDS, Lambda,
    CloudFront), off by default because they are account-wide singletons.
- **Policy input:** `make installer-policies ENV=<env>` runs
  `installer-policy.py --config infra/aws/<env>.installer.json --validate`
  into a gitignored `infra/bootstrap/<env>.installer-policies/`. The module
  reads the files with `fileset()` and `file()`; it does not shell out to Python
  during plan (no `external` data source), so the plan shows exactly the
  reviewed JSON. A `check` block fails if there are more than 10 managed files
  or if the files differ from the policies listed in the generator's
  `manifest.json` (the generator would add a SHA-256 per policy for this).
- **Outputs:** installer role ARN, boundary ARNs, data key ARN, zone ID: the
  values the operator copies into `<env>.installer.json` and `<env>.tfvars`.

## Order of operations

1. `scripts/bootstrap-state.sh` (admin).
2. Write `<env>.installer.json`; generate policies.
3. `terraform -chdir=infra/bootstrap apply` (admin, reviewed saved plan).
4. If the data key was created, put its ARN in the installer config, regenerate
   and apply the bootstrap again (the grant references the key).
5. Main stack as the installer (unchanged).
6. Teardown runs in reverse: main stack destroy and data cleanup (admin, see
   the acceptance plan), then bootstrap destroy. KMS keys enter their pending
   deletion window.

Step 4's two passes come from the grant referencing the key. They can be
removed later by letting the generator accept a key alias that the bootstrap
creates with a fixed name.

## Testing

- Generator tests are unchanged.
- `terraform test` with mocked providers, like `infra/aws/tests`: rejects
  wildcard trust; creates one attachment per managed file; creates no inline
  policy when the generator produced none; the `check` catches 11 files and
  manifest mismatches; boundaries are attached nowhere by the module itself.
- Acceptance: one fresh `example-acc`-style run in which the bootstrap module
  replaces every CLI step from D57, followed by `terraform destroy`. Needs
  approval for the IAM, KMS and DNS writes and the ~$7/day install, as before.

## Migration and compatibility

- Installations bootstrapped by hand (none exist outside acceptance) can adopt
  the module with `import` blocks for the role, policies and boundaries.
- `example-dev` has no installer role today. Moving it onto the restricted grant
  also needs the ownership-tag migration and data key (separate follow-up).
- The CLI steps stay documented in `installer-permissions.md` for customers
  who do not use Terraform for IAM.

## Open questions (resolved by D93)

Boundaries ship as defaults that must be accepted (`accept_default_boundaries`). `bootstrap-state.sh` stays.


- Whether default boundary contents should ship as examples only, or as module
  defaults that a customer must explicitly accept (`accept_default_boundaries`).
- Whether the bootstrap should also create the state bucket through a
  one-time local-state apply, retiring `bootstrap-state.sh`.
