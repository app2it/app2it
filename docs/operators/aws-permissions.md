---
title: Customer-controlled AWS permissions
description: The identities, policies and boundaries app2it uses in your AWS account.
sidebar:
  order: 2
---

App2it does not need account administrator credentials for normal operation.
The AWS CLI and Go SDK both use the IAM permissions of their current caller.
Use customer-owned roles with short-lived credentials, not a shared IAM user
with permanent keys. Keep installation and daily operation separate.

## Separate the identities

| Identity | Used for | Permission scope |
|---|---|---|
| Customer security/bootstrap admin | Establish trusted roles, state bucket, KMS policy and boundaries | Customer controlled; never given to app2it builders or stored in app2it |
| Installation/upgrade role | Reviewed Terraform changes | Required service actions on this installation's resource names, region, network, buckets, hosted zone and IAM namespace |
| Controller instance role | Deploy apps, provision logical databases, transfer bundles, launch build VMs | App2it Web Functions only, installation buckets/secrets/keys, approved build parameters, bounded runtime roles |
| Project runtime role | Running one app | Its two home-region log groups; no resource provisioning |
| Build VM (EC2) | Untrusted build scripts | No instance profile or platform AWS credentials; only its source/env and proxy access |
| Build service role (CodeBuild) | Given by CodeBuild to each build VM | Writes to the build log group only; build steps are kept from reaching it |
| Build transfer role (CodeBuild) | Moving one build's files, assumed by the controller | Objects in the transfer bucket, narrowed to one build by a session policy |
| Filtering proxy | Registry CONNECT service | No instance profile; network access constrained separately |
| NAT instance (optional) | Outbound internet for the VPC instead of a NAT gateway | No instance profile; accepts traffic only from the VPC |

A customer may run Terraform only through its own deployment pipeline. App2it
then receives only the resulting controller role. Revoking the installation
role's session after an upgrade does not stop deployments.

## How customers express the rules

IAM policies combine **actions**, **resource ARNs** and service-supported
**conditions**. Anything not granted is denied unless another applicable
policy grants it. To preserve a ceiling across policies, the customer's
security team owns a permissions boundary and, where appropriate, organization
SCPs. A boundary does not grant permissions itself. Resource policies and
session grants also matter; review them together rather than treating tags
or a boundary alone as the complete security model.

Examples for this platform:

- `ec2:RunInstances`: approved image, instance type, build subnet and security
  group; private networking; encrypted bounded volumes; required installation,
  project and expiry tags. No instance profile. Terminate only tagged builds.
- S3: the installation's bundle/backup buckets and state prefix, not every
  bucket. Runtime roles do not receive those permissions.
- KMS/Secrets Manager: exact installation key/secret ARNs, with service
  conditions where applicable.
- Lambda: named app2it Web Functions in the configured account/region; no
  arbitrary Event Functions. Read-only inventory actions that do not support
  resource scoping are separate statements with `Resource: "*"`.
- Route 53: the supplied hosted zone; customers can further constrain record
  names/types to platform routing and certificate validation.
- IAM: the installation's role-name/path namespace, a mandatory customer
  boundary at role creation, and `PassRole` only to the intended AWS service.
  App2it must not be able to edit/delete the customer's boundary policy or
  detach it. Do not grant `iam:*` or unrestricted `iam:PassRole`.

Conditions differ by service and action. An ARN wildcard is sometimes needed
for a resource that does not exist yet, but should be bounded by account,
region and a namespace or validated create-time parameters. Do not grant a
service-wide write wildcard merely because one list API requires `*`.

## Example: delegate creation of bounded runtime roles

This is an illustrative **partial policy**, not the complete installer or
controller policy. It permits role creation only inside one namespace and
requires a particular customer-owned boundary from the first instant:

```json
{
  "Version": "2012-10-17",
  "Statement": [{
    "Sid": "CreateBoundedApp2itRuntimeRoles",
    "Effect": "Allow",
    "Action": "iam:CreateRole",
    "Resource": "arn:aws:iam::123456789012:role/app2it/app2it-prod-runtime-*",
    "Condition": {
      "StringEquals": {
        "iam:PermissionsBoundary": "arn:aws:iam::123456789012:policy/CustomerApp2itRuntimeBoundary",
        "aws:RequestTag/app2it:role-prefix": "app2it-prod-runtime-"
      },
      "Null": {
        "aws:RequestTag/app2it:project": "false",
        "aws:RequestTag/app2it:function": "false"
      }
    }
  }]
}
```

Additional narrowly scoped statements are needed for tagging at creation,
reading the role, writing its inline log policy **only while the required boundary is attached**,
and passing it to Lambda.
The generated implementation is in `infra/aws/project-roles.tf`. Passing the
same namespace to EC2 or changing/removing the boundary is not granted by
that policy. For an installation role, use separate statements for fixed
platform roles and runtime roles so the platform ceiling cannot be used for
a tenant role.

## Configure customer-owned ceilings

### Assemble the complete installer grant

`scripts/installer-policy.py` generates every component below from one
reviewed file and packs them into policies you can attach to the installer
role. Copy [`examples/installer.json`](examples/installer.json) to
`infra/aws/<env>.installer.json` (gitignored) and replace every value:
account/Region/installation, the two customer boundaries and installer role,
the Terraform state bucket (and key), the controller instance ID, the app
domain and hosted zone, optional bucket/key/CloudFront policy IDs, and the
reviewed `compute_profiles` (same shape as the compute file). Unknown,
duplicate, empty or wildcard values are rejected.

```sh
python3 scripts/installer-policy.py --config infra/aws/prod.installer.json \
  --out-dir infra/aws/installer-policies
```

This writes `managed-NN.json`, an `inline-01.json` only if needed, and
`manifest.json`, which lists each output statement's source component and
statement ID for review. Packing removes statement IDs, deduplicates and
merges statements only when the effect and condition are identical and either
actions or resources match. Generation then checks that every
(effect, action, resource, condition) combination is unchanged. Denies keep
their effect wherever they land, because all policies attach to the same role.

Limits: each managed policy is at most 6,144 characters and the default role
quota is **10 managed policies**. The example packs into 10 plus one
inline policy of about 2.6 KB. With the longest allowed names, the inline policy
is about 6.4 KB. Without CodeBuild builds, the example needs no inline policy.
Inline policies share a 10,240-character limit per role, including
any the customer already has. Set `"use_inline_policy": false` to refuse that,
or request a higher managed-policy quota and raise `max_managed_policies`
(up to 20). The installer role should carry no other policies; a customer
that must attach more needs to plan the quota accordingly.

Add `--validate` (Access Analyzer) and `--simulate` (IAM simulator) for
read-only checks of the packed policies. `--simulate` reruns **every**
component's cases against all packed policies together, so a grant in one
component that undoes another's restriction would fail. With the example file,
all 348 cases pass and every policy has zero findings. These are still policy
simulations, not proof that Terraform succeeds under the restricted role.

The components can still be generated individually for review, as below.

### Compute provisioning components

`scripts/installer-compute-policy.py` generates `compute-launch` and
`compute-manage` from a customer-reviewed input file. Copy
[`examples/installer-compute.json`](examples/installer-compute.json) to
`infra/aws/<env>.compute.json` (gitignored), replacing every example value
with the account, region, installation and approved resource IDs. Obtain
subnet/security-group IDs from the reviewed network stack before granting
compute launch access; they are exact IDs rather than adoptable name tags.
Keep both the file and generated customer policies in private operations storage.

```sh
python3 scripts/installer-compute-policy.py \
  --config infra/aws/prod.compute.json --component compute-launch > installer-compute-launch.json
python3 scripts/installer-compute-policy.py \
  --config infra/aws/prod.compute.json --component compute-manage > installer-compute-manage.json
```

The schema rejects unknown/duplicate keys, wildcard IDs and invalid sizes.
Each optional `controller`, `proxy` or `nat` profile specifies an AMI, instance
type, subnet, security groups and per-volume size ceiling. In Terraform,
set `control_plane_ami_id` to the controller's reviewed arm64 AL2023 AMI.
This skips the moving public SSM parameter; empty preserves the earlier
lookup for unrestricted/bootstrap workflows. Existing hosts keep their
`ignore_changes` lifecycle: an AMI pin does not roll a running host to that
image. Proxy images still use `build_proxy_ami_id`. Image preparation,
runtime/binary verification and AMI creation remain separate operator work.

The launch component permits only the listed AMIs, subnets and security
groups. When both profiles are present, **these input sets are shared**:
IAM does not enforce pairing each image/network with its original profile.
The controller label requires its configured instance type and exact
installation instance profile; the proxy label requires its configured
type and no profile. Do not interpret these labels as proof of which AMI
code is running. All approved images and caller-supplied userdata must be
trusted. Customers needing strict input pairing must review a split-identity
or session-policy/staged-apply workflow; it is not implemented by the ordinary
installer. These are privileged installer grants, separate from the build
controller's constrained, no-profile tenant-VM grant.

Launches require private networking, IMDSv2, metadata hop limit at most one,
disabled metadata tags and default tenancy. Instance and volume request tags
must match installation/purpose, so Terraform tags root disks with
launch-time `volume_tags` (`root_block_device` tags arrive by a later
`CreateTags` and would fail the launch). Disks must be encrypted gp3 and within the
profile ceiling; supplied IOPS/throughput cannot exceed 3000/125. These are
per-volume constraints, not a disk-count, resource-count or spending cap.
Custom EBS KMS keys need separate reviewed key permissions. IAM does not
enforce delete-on-termination here: Terraform keeps controller root disks
for recovery and deletes proxy root disks with their instance.

A `nat` profile (set `database_nat_instance_type` to its instance type) has
two exceptions, both limited to it. Its launch may give the instance a public
IP, but only in the `nat` profile's subnet. The installer may also change
one attribute, `SourceDestCheck`, and only on instances tagged with the
installation and the `nat` purpose, so the instance can forward traffic. Like
the proxy, it launches with no instance profile. Its first apply stops at the
launch: create its security group, add the profile with the public subnet
and that group, regenerate the policies and apply the bootstrap module, then
apply the main stack again.

The manage component provides regional inventory reads, owned-instance
attribute reads/termination and metadata tag maintenance. It denies changing
or removing installation/purpose tags and unnamed bulk tag deletion. Existing
instances and disks must receive verified ownership/purpose tags through
customer security before restricted management; no tag migration is granted.
Instance reconfiguration, post-launch profile attachment, disk attachment,
AMI creation and instance start/stop are not granted. Plan changes needing
those operations require a reviewed extension. The controller's exact
`iam:PassRole` permission comes from the separate installer IAM component.

Replace `--component compute-launch` with `--simulate` for read-only IAM
checks of both components. The example's two profiles exercise 46 cases.
They simulate individual resource authorizations with synthetic context,
not a real multi-resource EC2 request, live image contents, effective customer
boundaries or Terraform installation. A restricted-role install on real AWS
has since passed; see [Approve and verify](#approve-and-verify).

### Database components

`scripts/installer-database-policy.py` emits three components. Generate and
review **all three** with the same account, region, prefix and environment.
If Terraform's `database_kms_key_arn` is set, pass the same exact key ARN:

```sh
python3 scripts/installer-database-policy.py \
  --account-id 123456789012 --region us-east-1 --environment prod \
  [--database-kms-key-arn arn:aws:kms:us-east-1:123456789012:key/<id>] \
  --component database-create > installer-database-create.json
```

For an installation with `database_engine = "postgres"`, add `--database-engine postgres`, or
`"database_engine": "postgres"` in `installer.json`. The grant covers one kind of database, never both. The rest of
this section describes Aurora; [the differences](#one-small-postgres-instance) follow it.

Repeat with `database-manage` and `database-guards`. Resources are scoped by
the fixed Terraform names: cluster `<name>-aurora`, writer
`<name>-aurora-writer`, subnet group `<name>-aurora`, cluster parameter group
`<name>-aurora<major>` and manual snapshots `<name>-aurora-*`. New resources
must carry `app2it:installation=<name>`; existing groups, cluster and writer
must already have it. Terraform now sets that tag explicitly on all four
Aurora resources. Creation requires `aurora-postgresql`, encrypted storage
and an RDS-managed master password; the writer must not be public. The writer
may reference only the AWS default `aurora-postgresql` parameter/option groups.

`database-create` also covers what RDS does with the caller's permissions
while creating the managed master password: `secretsmanager:CreateSecret`
and `TagResource` on `rds!cluster-*` secrets, but only when the request
carries RDS's `aws:rds:primaryDBClusterArn` tag for this cluster. Callers
cannot set `aws:`-prefixed tags, so this condition identifies the
RDS-created secret. It also allows `kms:DescribeKey` on the AWS-managed
`aws/rds` and `aws/secretsmanager` keys and, for a customer key, `DescribeKey`
plus `CreateGrant` through RDS for an AWS resource only. Both the tag
condition and the forwarded-request key behavior worked under a restricted
role in our AWS test; verify them on your installation. Customer key
policies remain the customer's responsibility.

`database-manage` allows modifying/starting/stopping the owned cluster,
modifying/rebooting/replacing the writer, managing the owned groups
(including the create-before-destroy parameter group on a major upgrade),
name-scoped refresh reads, and the regional `DescribeGlobalClusters` call
that provider v6.68.0 makes on every cluster refresh.

**Not granted:** cluster deletion, snapshot deletion/restore/sharing, reading
the master secret value, or rotating/deleting secrets. An uninstall that
destroys the database, and its final snapshot, needs a separate reviewed
customer grant. `ModifyDBCluster` is still privileged: it can change backup
retention or disable deletion protection; IAM has no condition keys for those
settings. `database-guards` explicitly denies changing or removing the
installation tag, and denies any cluster create/modify request that turns off
the RDS-managed master password (which would let the caller set a known
password). Aurora member instances report that key as false, so the guard
applies to the cluster, which owns the master password (found in AWS testing).
New-resource tagging is authorized by the request tag only; RDS has no
documented creation-context key like EC2's. Name scoping limits this to
installation-named resources, but customer security must still tag or remove
any pre-existing resource with those names before granting the role.

The reference installation's Aurora resources were created before the
explicit tag and currently lack `app2it:installation`. Like the network
resources, they need a reviewed ownership migration by customer security;
no tags were changed for this work.

Replace `--component database-create` with `--simulate` for read-only IAM
checks of all three components (36 cases with a customer key, 34 without).
Offline checks compare every action/resource/condition pair with a checked-in
subset of AWS's authorization reference in
`scripts/testdata/database-authorization.json`, and check the names and tags
against `infra/aws/database.tf`.

#### One small Postgres instance

With `database_engine` set to `postgres`, the same three components cover the instance `<name>-postgres` and the subnet
group instead, and nothing for Aurora. They're as strict:

- Creation requires the installation tag, `postgres`, encrypted storage, an RDS-managed password and no public access.
- The instance may use only AWS's default `postgres` parameter and option groups.
- **Deleting it isn't granted,** because it holds the data. Neither is restoring one.
- Taking over the managed password is denied. On December 29, 2026 we confirmed on AWS that this denial still allows an
  ordinary change to the instance.

`--simulate` passed all 19 of its cases without a customer key. The restricted role hasn't created an instance on AWS yet.

### Load balancer, WAF and audit log components

`scripts/installer-ingress-policy.py` emits `load-balancer-create`,
`load-balancer-manage` and `waf-logs`. All three are required:

```sh
python3 scripts/installer-ingress-policy.py \
  --account-id 123456789012 --region us-east-1 --environment prod \
  --component load-balancer-create > installer-load-balancer-create.json
```

**Without a load balancer.** With `api_entry = "cloudfront"`, add `--api-entry cloudfront`, or `"api_entry":
"cloudfront"` in `installer.json`. The grant covers one way in, never both, so this script then grants only the audit
log. The `api-entry` component of `scripts/installer-edge-policy.py` covers the rest:

- **CloudFront's private connections** (VPC origins) and the function `<name>-api-not-found`, by ownership tag.
- **The API's optional firewall,** `<name>-api` in `us-east-1`, by exact name.

The restricted role hasn't created these on AWS yet.

**Load balancer.** Only the internet-facing application load balancer
`<name>-api`, target groups `<name>-api`/`<name>-git`, their listeners and
rules can be created, each with the ownership tag (`AddTags` only with
ELB's `CreateAction`). An explicit internal scheme is refused; Terraform omits
the scheme for the internet-facing default, so the check uses `IfExists`. Listeners are HTTP, or HTTPS with
`ELBSecurityPolicy-TLS13-1-2-2021-06`; modifications cannot select another
TLS policy. Owned resources can be modified, have targets registered and be
deleted. Load balancer describe calls have no resource-level authorization
and are allowed in the Region. Registered targets and rule contents are not
constrained by IAM.

**WAF.** Only the regional web ACL `<name>-api` can be created (tagged) and
managed (by exact name: WAFv2 does not supply `aws:ResourceTag` for these
calls), may reference AWS managed rule groups, and may be associated with
the `<name>-api` load balancer. WAF logging, custom rule groups and IP sets
are not granted. `elasticloadbalancing:SetWebAcl` and `wafv2:ListWebACLs` have
no resource scope, and the association refresh needs `GetWebACLForResource`
on any regional ACL (read-only).

**Audit log.** `/<name>/audit` can be created (tagged) with its KMS key and
retention, managed by exact name (CloudWatch Logs does not supply
`aws:ResourceTag` here). Pass `data_kms_key_arn` in the installer config, or
`data_kms_key_alias = alias/<prefix>-<env>-data` with the
[Terraform bootstrap](install.md#bootstrap-with-terraform-restricted-installer),
in which case the grant names the key through `kms:ResourceAliases`:
CloudWatch Logs requires the caller to have `kms:DescribeKey` on that key, which
is granted only through `logs.<region>.amazonaws.com`. Deletion, KMS disassociation and reading or writing events are not
granted; the controller writes events with its own role. `PutRetentionPolicy`
can still **shorten** retention, which can expire evidence. IAM cannot
constrain the value; customers needing immutable evidence should restrict that
action separately or export to locked storage.

**Security alarms.** The operations component can set and delete metric filters on `/<name>/audit`, and create,
change, tag and delete alarms named `<name>-security-*`. It can read alarms in the Region, but not change others.
Metric filters don't give access to events. These permissions are used only with
[`security_alarm_topic_arn`](security.md#security-alarms).

The reference installation's load balancer, WAF and audit log resources lack
the ownership tag and need reviewed migration; no tags were changed.

Replace `--component load-balancer-create` with `--simulate` for 33 read-only
IAM checks. Offline checks compare pairs with
`scripts/testdata/ingress-authorization.json` and match names, listener
settings and tags in Terraform.

### Certificate, DNS and CloudFront components

`scripts/installer-edge-policy.py` emits `certificates-dns`, `cloudfront` and
`apps-firewall`.
Pass the same `app_domain` and `app_hosted_zone_id` as Terraform:

```sh
python3 scripts/installer-edge-policy.py \
  --account-id 123456789012 --region us-east-1 --environment prod \
  --app-domain apps.example.com --hosted-zone-id Z0123456789ABC \
  [--cache-policy-id <id> --origin-request-policy-id <id>] \
  --component certificates-dns > installer-certificates-dns.json
```

Repeat with `cloudfront` and `apps-firewall`. The first two are required; the third unless
`app_firewall = false`.

**Certificates.** Only public, DNS-validated ACM certificates for exactly
`*.<domain>` (us-east-1, for CloudFront) and `api.<domain>` (home Region)
can be requested, with the ownership tag. Owned certificates can be described,
re-tagged and deleted (replacement uses create-before-destroy). Export,
import and private-CA certificates are not granted.

**DNS.** Record changes are limited to the supplied hosted zone and paired by
statement: `*.<domain>` and `api.<domain>` as A/AAAA alias records, and ACM
validation CNAMEs named `_` plus 32 characters under `<domain>` or
`api.<domain>`. Other names in the zone, including an existing
`_acme-challenge` record or the apex, cannot be changed. Each change request
must contain only one of the two families, which matches Terraform's
one-record-per-change behavior. The zone itself (creation, deletion, tags,
delegation) remains customer-owned. Route 53 supports no tag conditions.

**CloudFront.** Distribution, route function `<name>-route` and route
key-value store creation require the ownership tag; owned resources can be
read, updated (including origins and behaviors), published and deleted.
Invalidations and alternate-domain moves are not granted. Cache and
origin-request policies cannot be tagged and have ID-only ARNs, so their
creation is unscoped (account-wide CloudFront policy creation) and reads are
account-wide. **Changing or deleting them** is granted only for the exact IDs
passed with `--cache-policy-id` and `--origin-request-policy-id`: on a first
install, omit them; after the policies exist, regenerate with their IDs
(`terraform state show`) so upgrades can change them. Without the IDs, a plan
that modifies them fails with AccessDenied, by design. The origin access
control is managed only through its CloudFormation stack.

**Apps' firewall.** Only the global web ACL `<name>-apps` in us-east-1 can be
created (tagged), read, changed and deleted, by exact name as for the API's.
Attaching it is a change to the owned distribution. WAF logging, custom rule
groups and IP sets are not granted.

CloudFront may need additional caller permissions to attach the ACM
certificate or associate the key-value store with the function; a
restricted-role install has passed without needing more, but check this if
you change the stack.

The reference installation's certificates and CloudFront resources lack the
ownership tag and need reviewed migration; no tags were changed.

Replace `--component certificates-dns` with `--simulate` for 39 read-only IAM
checks (40 with a cache-policy ID). Offline checks compare pairs with
`scripts/testdata/edge-authorization.json` and match names, record usage and
tags in Terraform.

### Log forwarder and CloudFormation stack components

`scripts/installer-stacks-policy.py` emits `functions` and `stacks`:

```sh
python3 scripts/installer-stacks-policy.py \
  --account-id 123456789012 --region us-east-1 --environment prod \
  --component functions > installer-functions.json
```

Repeat with `stacks`. Both are required.

**Log forwarder.** `<name>-log-forwarder` can be created with the ownership
tag, outside any VPC and without layers; the owned function can be read,
updated, re-tagged and deleted. Invoke permission can be added only for
`logs.<region>.amazonaws.com` and never as a function URL. The installer
cannot invoke the function. Passing its role to Lambda is part of the IAM delegation component.

**Stacks.** Terraform uses CloudFormation for two resources the provider
lacks: `<name>-web-network` (home Region) for
`AWS::Lambda::NetworkConnector` and `<name>-web-oac` (us-east-1) for
`AWS::CloudFront::OriginAccessControl`. Create and update require the
ownership tag, an inline template (no `TemplateUrl` or stack-policy URL) and
**no service role**, so a stack runs with the installer's own credentials and
cannot create anything the installer itself cannot. IAM does **not** limit a
template's resource types: `cloudformation:ResourceTypes` reflects only an
optional request parameter Terraform never sends, so a condition on it denied
every stack in AWS acceptance. Change sets, stack sets and stack
policies are not granted.

The connector and origin access control themselves are granted only when
`aws:CalledViaFirst` is `cloudformation.amazonaws.com`, so the installer cannot
create or change them directly. This worked as designed in our restricted-role AWS test. If it is absent, those stack operations fail closed with
AccessDenied. `PassNetworkConnector` (attaching the connector to functions)
belongs to the runtime controller, not the installer.

Tag-on-create uses `cloudformation:CreateAction` for stacks; Lambda relies on
the request tag within the fixed function name. Explicit denies prevent
changing or removing the ownership tag on the function or stacks. The edge
provider has no default tags, so the OAC stack now sets the tag explicitly.

Replace `--component functions` with `--simulate` for 33 read-only IAM checks.
Offline checks compare pairs with `scripts/testdata/stacks-authorization.json`
and match names, resource types and tags in Terraform.

### CodeBuild components

Only needed for [CodeBuild builds](builds-codebuild.md). The example installer config includes them with
`"codebuild_builds": true`. Without that line, the generated policies and boundary leave them out.
`scripts/installer-codebuild-policy.py` emits `codebuild-roles`, `codebuild-storage` and
`codebuild-project`:

```sh
python3 scripts/installer-codebuild-policy.py \
  --account-id 123456789012 --region us-east-1 --environment prod \
  --platform-boundary-arn arn:aws:iam::123456789012:policy/app2it-prod-platform-boundary \
  --component codebuild-roles > installer-codebuild-roles.json
```

**Roles.** `<name>-build-service` and `<name>-build-transfer` can be created and changed only with the
platform boundary attached. Only the service role can be passed, and only to CodeBuild.

**Storage and logs.** Buckets named `<name>-builds-*` and the log group `/<name>/builds`. The installer
can't read a build's files or logs.

**Project.** `<name>-builds` can be created, changed and deleted only through the CloudFormation stack
`<name>-codebuild`, which has no service role. The installer can't start builds. IAM doesn't constrain the
template's contents. A stack is used because the Terraform provider doesn't support this kind of project yet.

**Deletion.** Unlike the other components, these allow deleting everything they create, so that you can turn
the feature off without the security admin. All of it is temporary build data.

**Boundary.** `boundary-policy.py` reads the same setting. The platform boundary then also allows starting,
stopping and reading builds in this one project, and assuming the transfer role. It allows no other
CodeBuild or STS action.

The example config packs into 10 managed policies and a 1.5 KB inline policy. Replace
`--component` with `--simulate` for 31 read-only IAM checks. They pass against the packed policies, which
have no Access Analyzer findings. An installation used this
grant in December 2026 to turn the feature on, off and on again.

### KMS key and named-secret component

`scripts/installer-secrets-policy.py` emits one `keys-secrets` component:

```sh
python3 scripts/installer-secrets-policy.py \
  --account-id 123456789012 --region us-east-1 --environment prod \
  --component keys-secrets > installer-keys-secrets.json
```

**Keys.** The installer may create symmetric, single-Region keys with AWS key
material, only with `app2it:installation=<name>` and with the key-policy
lockout safety check left on. That check rejects a key whose explicit policy
would not let the creator change it later, and the installer cannot change key
policies, so the installer can create only keys with KMS's default policy
(the secrets key). **Restricted installs must supply `data_kms_key_arn`**: a
customer-created key whose policy includes the CloudWatch Logs statement in
`infra/aws/kms.tf` (found in AWS testing). They must supply `apps_kms_key_arn` too, for the same reason; the
bootstrap creates both. AWS requires the creation-time `TagResource`
grant on `key/*` rather than a particular key, so it is limited by the
request tag. Two denies confine the owner tag to creation: the installer can't
add it to an existing key that lacks it, or change any tag on another
installation's key.
Owned keys can be described, tagged, re-described, enabled and
have rotation enabled. Aliases `alias/<name>-secrets` and `alias/<name>-data`
can be created, retargeted or removed, but only between owned keys.

**Not granted:** `PutKeyPolicy`, `DisableKeyRotation`, `DisableKey`,
`ScheduleKeyDeletion`, grants, imported key material or any cryptographic
use (Encrypt, Decrypt, GenerateDataKey). A key's policy is fixed at creation;
later key-policy changes (for example, a new Region in the data key's
CloudWatch Logs statement) and key deletion at uninstall belong to customer
security. The secrets key is created with KMS's default policy (account
administration).

**Secrets.** `<name>-host-config` and `<name>-log-ingest` can be created with
the ownership tag and without cross-Region replicas, described, updated and
re-tagged. Reading and writing their values is the separate operations
component, used by host configuration; the combined installer grant
therefore has `GetSecretValue`/`PutSecretValue` on these two secrets only.
Secret deletion, resource policies and replication are not granted.

Tag-on-create relies only on the request tag (KMS and Secrets Manager have no
creation-context key), so an existing unowned key could be tagged into the
installation. That would allow only the metadata operations above, not
cryptographic use or policy changes. Explicit denies prevent changing or
removing the ownership tag. The reference installation's secrets key and
secrets lack the ownership tag and need a reviewed migration; no tags were
changed for this work.

Replace `--component keys-secrets` with `--simulate` for 34 read-only IAM
checks. Offline checks compare each action/resource/condition pair with
`scripts/testdata/secrets-authorization.json` and match names and tags in
Terraform.

### Network provisioning components

`scripts/installer-network-policy.py` emits three components. Generate and
review **all three** using the same account, region, prefix and environment:

```sh
python3 scripts/installer-network-policy.py \
  --account-id 123456789012 --region us-east-1 --environment prod \
  --component network-create > installer-network-create.json
```

Repeat with `network-manage` and `network-tags`, writing separate JSON files.
The split keeps each policy within AWS's 6,144-character managed-policy limit.
Review the total policy attachment quota when assembling the final installer
grant; the remaining service components and final packing are unfinished.

New network resources must carry `app2it:installation=<prefix>-<environment>`.
Existing VPCs, subnets, security groups, route tables and NAT dependencies must
already have that tag. Request tags on a new subnet do not authorize its
parent VPC. Terraform sets the ownership key explicitly on all 33 network
resource declarations, in addition to the home-region provider default tag.
The endpoint creation grant permits the regional Secrets Manager service.
IAM scopes EC2 resource ARNs to the configured account/region; inventory
Describe calls without resource support have a separate regional statement.

The tag component permits creation-time tagging only with EC2's service-set
`ec2:CreateAction`, or metadata updates on an already-owned network resource.
It explicitly denies changing the installation key to another value,
removing it, and deleting all tags without naming keys. It gives no grant to
adopt an existing unowned resource. All three components must remain together;
they are identity grants, not a ceiling on other installer policy attachments.

For an existing installation, customer security must first verify the actual
resource IDs/state and approve applying the ownership tags using its bootstrap
identity. The restricted installer cannot perform this migration itself. Do
not assume an environment tag alone establishes ownership. No tag updates
have been applied to the reference installation for this work.

This delegates network administration within that installation: the installer
can change security rules, routes, endpoint settings and tagged network
lifecycles, including deletes needed for replacement/teardown. It does not
enforce exact rule contents, CIDR choices or a resource-count/cost limit. The
runtime controller receives a separate, narrower grant. Instance launches,
AMI creation and image-builder operation are outside these components;
approved compute settings still need their own policy component.

Replace `--component network-create` with `--simulate` to check the combined
three policies in AWS's read-only IAM simulator. All 36 cases currently pass,
including ownership, dependency, tag-removal, endpoint-service and region
checks. Each resource authorization is simulated with synthetic context;
multi-resource API calls and restricted-role Terraform behavior were tested
separately on real AWS. Offline checks compare action/resource/condition pairs
with a checked-in subset of AWS's authorization reference, which must be
reviewed when actions change.

### Storage and upgrade service components

`scripts/installer-service-policy.py` generates two more identity-policy
components. They complement the IAM and state fragments; the full installer
grant remains in progress.

```sh
python3 scripts/installer-service-policy.py \
  --account-id 123456789012 --region us-east-1 --environment prod \
  --component storage > installer-storage.json

python3 scripts/installer-service-policy.py \
  --account-id 123456789012 --region us-east-1 --environment prod \
  --component operations --controller-instance-id i-0123456789abcdef0 \
  > installer-operations.json
```

Use `--name-prefix` when installation names differ from `app2it`. By default,
storage covers the Terraform-generated `<prefix>-<env>-bundles-*`,
`<prefix>-<env>-repos-*` and `<prefix>-<env>-pages-*` bucket names. Once known,
pass `--artifact-bucket`, `--backup-bucket` and `--pages-bucket` to bind the policy to the exact names; replacements then
require a policy review. Bucket creation uses `s3:LocationConstraint` to
restrict placement, including its absence for us-east-1, and requires the
configured caller account. Existing bucket
administration and release transfers additionally require the configured
bucket-owner account and request region. Bucket settings include metadata
reads required by the pinned Terraform provider, not just the explicit HCL
resources. These permissions do not authorize state bucket administration.

Uploads/readback are restricted to `releases/control-plane/*.tar.gz` and
`releases/installer/*.sh` in the artifact bucket. Project bundles and backup
object contents are outside the installer grant. There is no bucket, object
or object-version deletion permission; uninstall/force-destroy cleanup needs
a separately reviewed customer grant. Bucket-policy and lifecycle administration
are privileged: the installer can change access/retention on the named buckets.
This policy does not enforce safe policy contents or provide immutable backups;
customer ceilings, change review and resource policies still matter.

The operations component permits `GetSecretValue`/`PutSecretValue` only on
the installation's `host-config` and `log-ingest` secrets. The six random ARN
characters use `??????`, so similarly prefixed secret names do not match.
It does not create the secrets or grant Aurora master-secret access. Current
Terraform uses the Secrets Manager default encryption for these two secrets;
custom encryption would require an additional reviewed KMS grant.

SSM command execution requires the exact controller EC2 ARN and the regional
AWS-owned `AWS-RunShellScript` document. Regenerate/review the policy when the
controller instance changes. This is **root shell access on that host**, not
authorization only for a particular release script. `ssm:GetCommandInvocation`
has no resource-level scope, so its separate read statement uses `Resource:
"*"` with a region condition; this can expose other command outputs in that
account/region. It grants no interactive Session Manager access.

Add `--simulate` to either command to run read-only IAM checks, rather than
print a policy. Storage has 15 cases; operations has 11. Each tests one
component with synthetic context. SSM's instance and document authorizations
are tested individually; an actual SendCommand must satisfy both. The checks
do not execute commands, upload objects or create resources, and do not prove
restricted-role install/upgrade behavior. Validate the combined customer grant
and boundaries on your own installation.

Testing on AWS showed one limit: Terraform's bucket refresh uses
`HeadBucket`, which AWS authorizes as `s3:ListBucket`, and IAM cannot tell it
apart from an unprefixed listing. The installer can therefore list object
**keys** in the installation buckets (for example tenant bundle names), though
not read their contents.


### Installer IAM delegation

`scripts/installer-iam-policy.py` emits two IAM policy components for the
installation role: `--component roles` and `--component policies`. Generate
both with the same installation parameters and have customer security review
and attach them. They cover the fixed Terraform platform roles and controller
managed policy, not EC2/network/storage/database/routing provisioning:

```sh
python3 scripts/installer-iam-policy.py \
  --account-id 123456789012 --environment prod \
  --platform-boundary-arn arn:aws:iam::123456789012:policy/CustomerPlatformBoundary \
  --project-boundary-arn arn:aws:iam::123456789012:policy/CustomerRuntimeBoundary \
  --installer-role-arn arn:aws:iam::123456789012:role/security/App2itInstaller \
  --component roles > installer-roles.json
```

Repeat with `--component policies > installer-policies.json`. The generator
does not contact AWS or attach anything in these modes. It rejects wildcard
inputs, cross-account ARNs, reused platform/project boundaries, collisions
between customer boundaries and the editable controller policy, an installer
identity in the delegated namespace, and oversized managed policies.

The fixed role names match `infra/aws`: shared execution, controller host,
network connector, database test runner and log forwarder. Role creation,
inline policy changes, trust updates and managed-policy attachments require
the configured platform boundary. Managed attachments are restricted to each
role's known policy ARNs. Passing the host role is restricted to EC2; passing
the four service roles is restricted to Lambda. The controller instance
profile has its own exact ARN. Terraform role tags have exact-role scope;
they are not an authorization boundary.

Both components explicitly deny boundary-policy mutation and IAM access to
the installer role. The role component also denies replacing or removing
platform/project role boundaries. No tenant role creation, user management,
service-linked role creation or IAM teardown is granted. Existing unbounded
roles must be reviewed and given their customer-owned boundary by security
before this installation role manages them. Removing or replacing a boundary
also remains a customer security action.

Use both customer boundary variables below; the project boundary must already
exist, rather than being created by Terraform. Leave `operator_user_names`
and `operator_role_names` empty: external identity attachments are outside
this profile. Customer security must also establish any service-linked roles
required for a fresh account.

This is privileged delegation within the installation. IAM does not validate
the supplied trust-policy contents against a template here; the installer
can change trust and inline policies on the bounded platform roles. Customer
security must review the boundary, existing resources and every other grant
to those roles. Never attach the editable controller policy to the installer
or another privileged identity. The generated policy is an identity grant,
not an installer permissions boundary, and does not impose a ceiling on other
policies attached to the installer.

Replace `--component roles` with `--simulate` to run 16 positive/negative
checks through AWS IAM's read-only custom-policy simulator. This requires
`iam:SimulateCustomPolicy` for the operator running the checks; it is not
granted to the installation role by these components. The simulator receives
the generated policies and synthetic condition context, not live role state.
It does not test the customer boundary contents, trust, SCPs, Terraform
behavior or actual restricted-role API authorization. Access Analyzer checks
policy validity separately.

### Customer-managed Terraform state

The security/bootstrap team can provision and harden the state bucket itself.
The installer then needs object access rather than bucket administration:

```sh
python3 scripts/state-policy.py --bucket customer-app2it-state --environment prod > state-policy.json
APP2IT_STATE_BUCKET=customer-app2it-state scripts/install.sh prod
```

The generator prints a reviewable identity-policy **fragment**, makes no AWS
requests and does not attach it. It grants listing for the exact state/lock
keys, read/write on `app2it/prod/terraform.tfstate`, and read/write/delete on
its `.tflock`. It grants no state deletion, bucket creation or bucket-policy
changes. Terraform workspace creation is deliberately outside this fragment;
use separate environment backend files with the default workspace.

Set `APP2IT_STATE_PREFIX` (default `app2it`) to match `--name-prefix` if needed.
A rerun keeps the prefix already in `infra/aws/<env>.tfbackend`, so an
installation made with another prefix finds its state.
For SSE-KMS, pass the same explicit key ARN using the generator's
`--kms-key-arn` and installer's `APP2IT_STATE_KMS_KEY_ARN`. Its policy fragment
permits encrypt/decrypt/data-key operations on that key only through S3 in
the key's region; the customer must also authorize the role in the key policy.
These tools currently target the commercial AWS partition.

With `APP2IT_STATE_BUCKET`, bootstrap only writes the local backend settings;
it does not inspect, create or change the bucket. The customer must ensure
ownership, region, versioning, encryption, blocked public access, TLS-only
access and recovery retention. A conflicting local backend file is rejected.
Without that variable, the existing create/re-harden bootstrap remains the
default and needs separate bucket administration permissions.

The fragment follows [Terraform's documented S3 backend permissions](https://developer.hashicorp.com/terraform/language/backend/s3#permissions-required).
Offline tests cover key scope, input rejection and bootstrap behavior. Restricted-role
Terraform initialization and locking passed in our AWS test; this is not a
complete platform provisioning policy.

Customers supply policy ARNs in their private environment tfvars:

```hcl
platform_permissions_boundary_arn = "arn:aws:iam::123456789012:policy/CustomerApp2itPlatformBoundary"
project_execution_boundary_arn   = "arn:aws:iam::123456789012:policy/CustomerApp2itRuntimeBoundary"
```

The platform boundary attaches to every IAM role Terraform creates (host,
network connector, forwarder, and the database test
runner if `enable_database_test_role` is on, which is only for our own tests).
It must permit the union of their necessary actions; each role's own policy
is narrower. An existing role's effective permissions can be reduced when a
boundary is attached, so review the upgrade plan and test first.

Project deletion adds four controller actions the platform boundary
must allow: `s3:DeleteObject` on the bundle bucket (`prj_*`) and on the
repository backup bucket (`repos/*`), `logs:DeleteLogGroup` on
`/aws/lambda/web/<function prefix>*`, and, with project execution roles,
`iam:DeleteRolePolicy` and `iam:DeleteRole` on roles tagged with this
installation's `app2it:role-prefix`. None of them can purge object versions:
deleted bundles and repository snapshots stay recoverable until the buckets'
noncurrent-version lifecycle (30 days) expires them. Without these actions a
deleted project's tombstone stays pending and the control plane logs which
step was refused.

Each app gets its own role by default. If your account can't allow the
controller to create roles, set `enable_project_execution_roles = false`.
Terraform then creates one role that all apps share, and one app could write
to another's logs. AWS allows 1,000 roles in an account by default, and raises
that on request.

The project boundary must enforce the template in
`infra/aws/project-roles.tf`: only the three CloudWatch Logs write actions for
`/aws/lambda/web/${aws:PrincipalTag/app2it:function}` and its `.local` group,
in the home region/account. The project role also has an inline policy with
literal project-specific ARNs. App2it validates the configured boundary ARN,
role ownership and Lambda-only trust before using it. It does not inspect or
certify the content of an externally supplied boundary policy: the customer
owns its correctness. If no project boundary ARN is supplied, Terraform
creates the provided template; the controller cannot alter that policy.

These settings do not generate a complete customer installation-role policy. The controller policy is generated by
Terraform (`operator_policy_arn`), with additional scoped policies for optional
EC2 builds, audit export and project-role management. Review all attached
policies together; one permissive attachment can undo a narrow identity policy.

Function names are `<function prefix>prj-<id>`, with `app2it-` as the default
prefix, scoped to account and Region rather than to one installation. Separate accounts per environment are
recommended. Multiple app2it installs in the same account/region need an
additional namespace/isolation review; prefix scoping alone does not separate
their functions.

Usage analytics adds `cloudwatch:GetMetricData` to the controller
policy (`ReadApplicationMetrics`), alongside `logs:FilterLogEvents` on
`/aws/lambda/web/<function prefix>*`. It is read-only and unscoped by AWS design:
CloudWatch offers no resource-level permissions for it, so the grant covers
every metric in the account. The controller uses it only to read Lambda Web
Functions metrics for a project's Usage tab. If you supply a platform
permissions boundary (`platform_permissions_boundary_arn`) or a
customer-managed operator policy (`create_operator_policy = false`), it must
also allow this action, otherwise the Usage tab shows a traffic error. See
[usage-analytics.md](usage-analytics.md).

## Approve and verify

1. Customer security reviews actions/resources/conditions and the trust policy
   that lets their SSO users or CI OIDC provider assume the installation role.
2. Use that role's short-lived AWS CLI credentials to run `scripts/tf.sh <env>
   plan`, review it and apply through the customer's change approval process.
3. Validate generated policies with IAM Access Analyzer. This checks policy
   syntax/best practices, not proof of authorization or successful operation.
4. Under the actual restricted role, exercise deployment/build/upgrade and
   negative tests: another AMI/subnet/role/account/region, an oversized instance,
   boundary removal and a write outside the installation must fail.
5. Retain CloudTrail evidence and monitor cost/quotas. IAM resource constraints
   are not a hard spending cap; allowed resources can still be created in
   volume until quotas or separate admission controls stop them.

Current evidence: the narrowed controller policy passes AWS Access Analyzer
validation with no findings, and local IAM, deployer and mocked Terraform tests
pass. Restricted-role installs passed on temporary AWS installations in October
and November 2026; see [Evidence](https://app2it.com/docs/security/evidence/).
No customer installer policy is claimed complete for every account.

Primary references:
[AWS permissions boundaries](https://docs.aws.amazon.com/IAM/latest/UserGuide/access_policies_boundaries.html),
[EC2 launch restrictions](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/ExamplePolicies_EC2.html),
[Lambda action/resource support](https://docs.aws.amazon.com/service-authorization/latest/reference/list_lambda.html),
[Web Function execution roles](https://docs.aws.amazon.com/lambda/latest/dg/web-functions-permissions.html).
