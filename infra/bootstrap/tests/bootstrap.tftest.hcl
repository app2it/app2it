# All providers are mocked and every run is plan-only. These tests never
# create AWS resources. The fixtures under tests/fixtures/ come from the real
# generators (tests/fixtures/regenerate.sh) for app2it/acc in account 123456789012.
mock_provider "aws" {
  override_during = plan
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012", arn = "arn:aws:iam::123456789012:role/admin", user_id = "test" }
  }
  mock_data "aws_partition" {
    defaults = { partition = "aws", dns_suffix = "amazonaws.com", reverse_dns_prefix = "com.amazonaws" }
  }
  mock_resource "aws_iam_role" {
    defaults = { arn = "arn:aws:iam::123456789012:role/app2it-acc-installer" }
  }
  mock_resource "aws_kms_key" {
    defaults = { arn = "arn:aws:kms:us-east-1:123456789012:key/11111111-2222-3333-4444-555555555555", key_id = "11111111-2222-3333-4444-555555555555" }
  }
  mock_resource "aws_route53_zone" {
    defaults = { zone_id = "Z0ACCZONE0000000000", name_servers = ["ns-1.awsdns-01.org", "ns-2.awsdns-02.com"] }
  }
}

variables {
  name_prefix                      = "app2it"
  environment                      = "acc"
  region                           = "us-east-1"
  installer_trusted_principal_arns = ["arn:aws:iam::123456789012:role/admin"]
  policy_dir                       = "tests/fixtures/ok"
  accept_default_boundaries        = true
}

run "creates_one_attachment_per_managed_policy" {
  command = plan
  assert {
    condition     = length(aws_iam_policy.grant) == length(fileset("tests/fixtures/ok", "managed-*.json"))
    error_message = "one managed policy per generated file"
  }
  assert {
    condition     = length(aws_iam_role_policy_attachment.grant) == length(aws_iam_policy.grant)
    error_message = "every managed policy is attached"
  }
  assert {
    condition     = aws_iam_policy.grant["managed-01.json"].policy == file("tests/fixtures/ok/managed-01.json")
    error_message = "the policy is the reviewed file, byte for byte"
  }
  assert {
    condition     = aws_iam_policy.grant["managed-01.json"].name == "app2it-acc-installer-managed-01"
    error_message = "grant policy names follow the installer role"
  }
  assert {
    condition     = length(aws_iam_role_policy.inline) == 0
    error_message = "no inline policy without inline-01.json"
  }
}

run "no_boundary_attachments" {
  command = plan
  override_resource {
    target          = aws_iam_policy.platform_boundary
    override_during = plan
    values          = { arn = "arn:aws:iam::123456789012:policy/app2it-acc-platform-boundary" }
  }
  override_resource {
    target          = aws_iam_policy.project_boundary
    override_during = plan
    values          = { arn = "arn:aws:iam::123456789012:policy/app2it-acc-project-boundary" }
  }
  override_resource {
    target          = aws_iam_policy.grant
    override_during = plan
    values          = { arn = "arn:aws:iam::123456789012:policy/app2it-acc-installer-managed" }
  }
  # The module creates the boundaries but attaches them to nothing: the only
  # attachments are the generated grant, and the installer role has no boundary.
  assert {
    condition     = alltrue([for k, a in aws_iam_role_policy_attachment.grant : a.policy_arn == aws_iam_policy.grant[k].arn])
    error_message = "attachments carry only the generated grant"
  }
  assert {
    condition = alltrue([for a in aws_iam_role_policy_attachment.grant :
    a.policy_arn != aws_iam_policy.platform_boundary.arn && a.policy_arn != aws_iam_policy.project_boundary.arn])
    error_message = "no boundary is attached"
  }
  assert {
    condition     = aws_iam_role.installer.permissions_boundary == null
    error_message = "the installer role has no boundary from this module"
  }
  assert {
    condition     = aws_iam_policy.platform_boundary.policy == file("tests/fixtures/ok/platform-boundary.json")
    error_message = "the default platform boundary is the generated file"
  }
  assert {
    condition     = aws_iam_policy.project_boundary.policy == file("tests/fixtures/ok/project-boundary.json")
    error_message = "the default project boundary is the generated file"
  }
}

run "inline_policy_when_generated" {
  command = plan
  variables { policy_dir = "tests/fixtures/inline" }
  assert {
    condition     = length(aws_iam_role_policy.inline) == 1
    error_message = "inline-01.json becomes an inline policy"
  }
  assert {
    condition     = aws_iam_role_policy.inline[0].policy == file("tests/fixtures/inline/inline-01.json")
    error_message = "the inline policy is the reviewed file"
  }
}

run "boundaries_need_acceptance" {
  command = plan
  variables { accept_default_boundaries = false }
  expect_failures = [aws_iam_policy.platform_boundary, aws_iam_policy.project_boundary]
}

run "custom_boundaries_need_no_acceptance" {
  command = plan
  variables {
    accept_default_boundaries = false
    platform_boundary_json    = "{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Action\":\"s3:GetObject\",\"Resource\":\"*\"}]}"
    project_boundary_json     = "{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Action\":\"logs:PutLogEvents\",\"Resource\":\"*\"}]}"
  }
  assert {
    condition     = aws_iam_policy.platform_boundary.policy == var.platform_boundary_json
    error_message = "custom platform boundary overrides the default"
  }
  assert {
    condition     = aws_iam_policy.project_boundary.policy == var.project_boundary_json
    error_message = "custom project boundary overrides the default"
  }
}

run "one_custom_boundary_is_not_enough" {
  command = plan
  variables {
    accept_default_boundaries = false
    platform_boundary_json    = "{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Action\":\"s3:GetObject\",\"Resource\":\"*\"}]}"
  }
  expect_failures = [aws_iam_policy.platform_boundary, aws_iam_policy.project_boundary]
}

run "one_custom_boundary_is_refused_even_when_defaults_are_accepted" {
  command = plan
  variables {
    accept_default_boundaries = true
    platform_boundary_json    = "{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Action\":\"s3:GetObject\",\"Resource\":\"*\"}]}"
  }
  expect_failures = [aws_iam_policy.platform_boundary, aws_iam_policy.project_boundary]
}

run "rejects_wildcard_trust" {
  command = plan
  variables { installer_trusted_principal_arns = ["*"] }
  expect_failures = [var.installer_trusted_principal_arns]
}

run "rejects_partial_wildcard_trust" {
  command = plan
  variables { installer_trusted_principal_arns = ["arn:aws:iam::123456789012:role/admin-*"] }
  expect_failures = [var.installer_trusted_principal_arns]
}

run "rejects_empty_trust" {
  command = plan
  variables { installer_trusted_principal_arns = [] }
  expect_failures = [var.installer_trusted_principal_arns]
}

run "rejects_empty_principal_entry" {
  command = plan
  variables { installer_trusted_principal_arns = [""] }
  expect_failures = [var.installer_trusted_principal_arns]
}

run "rejects_malformed_principal_entry" {
  command = plan
  variables { installer_trusted_principal_arns = ["arn:aws:iam::123456789012:role/admin", "role/admin"] }
  expect_failures = [var.installer_trusted_principal_arns]
}

run "rejects_unsupported_principal_type" {
  command = plan
  variables { installer_trusted_principal_arns = ["arn:aws:sts::123456789012:assumed-role/admin/session"] }
  expect_failures = [var.installer_trusted_principal_arns]
}

run "allows_exact_role_and_user_principals" {
  command = plan
  variables {
    installer_trusted_principal_arns = [
      "arn:aws:iam::123456789012:role/platform/admin",
      "arn:aws:iam::123456789012:user/alice",
    ]
  }
}

run "allows_supported_partition_principals" {
  command = plan
  variables {
    installer_trusted_principal_arns = [
      "arn:aws-us-gov:iam::123456789012:role/admin",
      "arn:aws-cn:iam::123456789012:user/alice",
    ]
  }
}

run "rejects_account_root_without_flag" {
  command = plan
  variables { installer_trusted_principal_arns = ["arn:aws:iam::123456789012:root"] }
  expect_failures = [var.installer_trusted_principal_arns]
}

run "rejects_bare_account_id_without_flag" {
  command = plan
  variables { installer_trusted_principal_arns = ["123456789012"] }
  expect_failures = [var.installer_trusted_principal_arns]
}

run "allows_account_root_with_flag" {
  command = plan
  variables {
    installer_trusted_principal_arns = ["arn:aws:iam::123456789012:root"]
    allow_account_root_trust         = true
  }
}

run "trust_policy_requires_mfa_by_default" {
  command = plan
  assert {
    condition     = jsondecode(aws_iam_role.installer.assume_role_policy).Statement[0].Principal.AWS == ["arn:aws:iam::123456789012:role/admin"]
    error_message = "trust names exactly the given principals"
  }
  assert {
    condition     = jsondecode(aws_iam_role.installer.assume_role_policy).Statement[0].Condition.Bool["aws:MultiFactorAuthPresent"] == "true"
    error_message = "MFA is required by default"
  }
  assert {
    condition     = !can(jsondecode(aws_iam_role.installer.assume_role_policy).Statement[0].Condition.StringEquals)
    error_message = "no external ID unless set"
  }
  assert {
    condition     = aws_iam_role.installer.max_session_duration == 4 * 3600
    error_message = "four-hour sessions by default"
  }
}

run "trust_policy_external_id_without_mfa" {
  command = plan
  variables {
    require_mfa                 = false
    external_id                 = "app2it-acc-bootstrap"
    installer_max_session_hours = 12
  }
  assert {
    condition     = jsondecode(aws_iam_role.installer.assume_role_policy).Statement[0].Condition.StringEquals["sts:ExternalId"] == "app2it-acc-bootstrap"
    error_message = "external ID condition"
  }
  assert {
    condition     = !can(jsondecode(aws_iam_role.installer.assume_role_policy).Statement[0].Condition.Bool)
    error_message = "no MFA condition when require_mfa = false"
  }
  assert {
    condition     = aws_iam_role.installer.max_session_duration == 12 * 3600
    error_message = "session hours"
  }
}

run "rejects_long_sessions" {
  command = plan
  variables { installer_max_session_hours = 13 }
  expect_failures = [var.installer_max_session_hours]
}

run "too_many_managed_policies" {
  command = plan
  variables { policy_dir = "tests/fixtures/eleven" }
  expect_failures = [check.generated_policies, aws_iam_policy.grant, aws_iam_role.installer]
}

run "raised_managed_policy_limit_is_honoured" {
  command = plan
  variables { policy_dir = "tests/fixtures/raised" }
  assert {
    condition     = length(aws_iam_policy.grant) == 11
    error_message = "the manifest's max_managed_policies raises the limit"
  }
}

run "no_policy_files_fails" {
  command = plan
  variables { policy_dir = "tests/fixtures/empty" }
  expect_failures = [check.generated_policies, aws_iam_role.installer]
}

run "tampered_policy_fails_hash_check" {
  command = plan
  variables { policy_dir = "tests/fixtures/tampered" }
  expect_failures = [check.generated_policies, aws_iam_policy.grant, aws_iam_role.installer]
}

run "missing_policy_file_fails" {
  command = plan
  variables { policy_dir = "tests/fixtures/missing" }
  expect_failures = [check.generated_policies, aws_iam_policy.grant, aws_iam_role.installer]
}

run "tampered_boundary_fails_hash_check" {
  command = plan
  variables { policy_dir = "tests/fixtures/tampered-boundary" }
  expect_failures = [check.generated_boundaries, aws_iam_policy.platform_boundary, aws_iam_policy.project_boundary]
}

run "missing_boundary_file_fails" {
  command = plan
  variables { policy_dir = "tests/fixtures/missing-boundary" }
  expect_failures = [check.generated_boundaries, aws_iam_policy.platform_boundary, aws_iam_policy.project_boundary]
}

run "unlisted_policy_file_fails" {
  command = plan
  variables { policy_dir = "tests/fixtures/unlisted" }
  expect_failures = [check.generated_policies, aws_iam_policy.grant, aws_iam_role.installer]
}

run "policies_for_another_account_fail" {
  command = plan
  override_data {
    target = data.aws_caller_identity.current
    values = { account_id = "210987654321", arn = "arn:aws:iam::210987654321:role/admin", user_id = "test" }
  }
  variables { installer_trusted_principal_arns = ["arn:aws:iam::210987654321:role/admin"] }
  expect_failures = [check.generated_policies, aws_iam_policy.grant, aws_iam_role.installer]
}

run "policies_for_another_installation_fail" {
  command = plan
  variables { environment = "stage" }
  expect_failures = [check.generated_policies, aws_iam_policy.grant, aws_iam_role.installer]
}

run "data_key_alias_and_no_zone_by_default" {
  command = plan
  assert {
    condition     = aws_kms_alias.data[0].name == "alias/app2it-acc-data"
    error_message = "fixed data key alias"
  }
  assert {
    condition     = aws_kms_key.data[0].enable_key_rotation && !aws_kms_key.data[0].multi_region && aws_kms_key.data[0].deletion_window_in_days == 30
    error_message = "rotating, single-Region key with a 30-day window"
  }
  assert {
    condition     = length(aws_route53_zone.delegated) == 0 && length(aws_route53_record.delegation) == 0
    error_message = "no zone unless create_zone"
  }
  assert {
    condition     = length(aws_iam_service_linked_role.this) == 0
    error_message = "no service-linked roles unless asked"
  }
}

run "data_key_policy" {
  command = plan
  assert {
    condition = anytrue([for s in jsondecode(aws_kms_key.data[0].policy).Statement :
    s.Sid == "AccountAdministers" && s.Principal.AWS == "arn:aws:iam::123456789012:root" && s.Action == "kms:*"])
    error_message = "the account root administers the key, which passes the KMS lockout check"
  }
  assert {
    condition = anytrue([for s in jsondecode(aws_kms_key.data[0].policy).Statement :
      s.Sid == "AuditLogGroup" && s.Principal.Service == "logs.us-east-1.amazonaws.com" &&
    s.Condition.ArnLike["kms:EncryptionContext:aws:logs:arn"] == "arn:aws:logs:us-east-1:123456789012:log-group:/app2it-acc/*"])
    error_message = "CloudWatch Logs may use the key only for this installation's log groups (as infra/aws/kms.tf)"
  }
  assert {
    condition     = length(jsondecode(aws_kms_key.data[0].policy).Statement) == 2
    error_message = "no other key policy statements"
  }
  assert {
    condition     = !aws_kms_key.data[0].bypass_policy_lockout_safety_check
    error_message = "the lockout safety check stays on"
  }
}

run "apps_key_policy" {
  command = plan
  assert {
    condition     = [for s in jsondecode(aws_kms_key.apps[0].policy).Statement : s.Sid] == ["AccountManagesButCannotUse", "LambdaStartsApps", "ControlPlaneDeploysApps", "BuildTransfer"]
    error_message = "Nobody else may be named in the key's policy."
  }
  assert {
    condition = (
      jsondecode(aws_kms_key.apps[0].policy).Statement[0].NotAction == ["kms:Encrypt", "kms:Decrypt", "kms:ReEncrypt*", "kms:GenerateDataKey*", "kms:CreateGrant"] &&
      !can(jsondecode(aws_kms_key.apps[0].policy).Statement[0].Action)
    )
    error_message = "The account must be able to manage the key, and not to use it or grant its use."
  }
  assert {
    condition = (
      jsondecode(aws_kms_key.apps[0].policy).Statement[1].Principal == { Service = "lambda.amazonaws.com" } &&
      jsondecode(aws_kms_key.apps[0].policy).Statement[1].Action == "kms:Decrypt" &&
      jsondecode(aws_kms_key.apps[0].policy).Statement[1].Condition.StringLike["aws:SourceArn"] == "arn:aws:lambda:us-east-1:123456789012:web-function/*prj-*/revision/*"
    )
    error_message = "Lambda may only decrypt, for this account's apps."
  }
  assert {
    condition = [for s in slice(jsondecode(aws_kms_key.apps[0].policy).Statement, 2, 4) : [s.Condition.ArnEquals["aws:PrincipalArn"], s.Condition.StringEquals["kms:ViaService"]]] == [
      ["arn:aws:iam::123456789012:role/app2it-acc-control-plane-host", "lambda.us-east-1.amazonaws.com"],
      ["arn:aws:iam::123456789012:role/app2it-acc-build-transfer", "s3.us-east-1.amazonaws.com"],
    ]
    error_message = "Only the control plane, through Lambda, and the build transfer role, through S3, may use the key."
  }
  assert {
    condition     = !contains(keys(coalesce(aws_kms_key.apps[0].tags, {})), "app2it:installation") && aws_kms_key.apps[0].deletion_window_in_days == 30 && !aws_kms_key.apps[0].bypass_policy_lockout_safety_check
    error_message = "The installer must not own the key, deletion must wait 30 days, and the lockout check stays on."
  }
  assert {
    condition     = strcontains(output.next_steps, "apps_kms_key_arn                  = \"arn:aws:kms:us-east-1:123456789012:key/11111111-2222-3333-4444-555555555555\"")
    error_message = "next_steps carries the apps key ARN into tfvars"
  }
}

run "no_apps_key_when_disabled" {
  command = plan
  variables { create_apps_key = false }
  assert {
    condition     = length(aws_kms_key.apps) + length(aws_kms_alias.apps) == 0 && strcontains(output.next_steps, "apps_kms_key_arn                  = \"<your existing key ARN>\"")
    error_message = "no key unless create_apps_key, and next_steps asks for the existing one"
  }
}

run "data_key_is_not_installer_owned" {
  command = plan
  variables { tags = { team = "platform-security" } }
  # The installer grant manages KMS keys tagged app2it:installation = <name>
  # (installer-secrets-policy.py ManageOwnedKeys). The data key is admin-owned.
  assert {
    condition     = !contains(keys(aws_kms_key.data[0].tags), "app2it:installation")
    error_message = "the data key must not carry the installer owner tag"
  }
  assert {
    condition     = !contains(keys(local.default_tags), "app2it:installation")
    error_message = "provider default tags must not add the owner tag"
  }
  assert {
    condition     = aws_kms_key.data[0].tags["team"] == "platform-security"
    error_message = "customer tags still apply to the key"
  }
  assert {
    condition     = aws_iam_role.installer.tags["app2it:installation"] == "app2it-acc" && local.default_tags["team"] == "platform-security"
    error_message = "IAM resources carry the installation tag; customer tags arrive as provider default tags"
  }
}

run "rejects_owner_tag_in_tags" {
  command = plan
  variables { tags = { "App2it:Installation" = "app2it-acc" } }
  expect_failures = [var.tags]
}

run "no_data_key_when_disabled" {
  command = plan
  variables { create_data_key = false }
  assert {
    condition     = length(aws_kms_key.data) == 0 && length(aws_kms_alias.data) == 0
    error_message = "no key or alias"
  }
  assert {
    condition     = output.data_key_arn == "" && output.data_key_alias == ""
    error_message = "empty key outputs"
  }
}

run "zone_with_ns_record" {
  command = plan
  variables {
    create_zone    = true
    zone_name      = "acc.example.com"
    parent_zone_id = "Z0123456789ABCDEFGHIJ"
  }
  assert {
    condition     = length(aws_route53_zone.delegated) == 1 && length(aws_route53_record.delegation) == 1
    error_message = "zone and NS record"
  }
  assert {
    condition = (aws_route53_record.delegation[0].zone_id == "Z0123456789ABCDEFGHIJ" &&
      aws_route53_record.delegation[0].name == "acc.example.com" &&
    aws_route53_record.delegation[0].type == "NS")
    error_message = "NS record in the parent zone"
  }
  assert {
    condition     = can(regex("app_domain += \"acc\\.example\\.com\"", output.next_steps)) && can(regex("\"app_domain\": \"acc\\.example\\.com\"", output.next_steps))
    error_message = "next_steps names the app domain for tfvars and installer.json"
  }
  assert {
    condition     = strcontains(output.next_steps, "app_hosted_zone_id                = \"Z0ACCZONE0000000000\"") && strcontains(output.next_steps, "\"hosted_zone_id\": \"Z0ACCZONE0000000000\"")
    error_message = "next_steps carries the new zone ID"
  }
  # A new zone's ID isn't in the grant generated before it existed: a warning
  # until installer.json is updated, the grant regenerated and applied again.
  expect_failures = [check.delegated_zone]
}

run "zone_named_by_the_grant" {
  command = plan
  variables {
    create_zone    = true
    zone_name      = "acc.example.com"
    parent_zone_id = "Z0PARENT00000000000"
  }
  # The fixture's installer.json names hosted_zone_id Z0123456789ABCDEFGHIJ.
  override_resource {
    target          = aws_route53_zone.delegated
    override_during = plan
    values          = { zone_id = "Z0123456789ABCDEFGHIJ", name_servers = ["ns-1.awsdns-01.org"] }
  }
  assert {
    condition     = output.zone_id == "Z0123456789ABCDEFGHIJ"
    error_message = "zone output"
  }
}

run "zone_rejects_mismatched_grant_domain" {
  command = plan
  variables {
    create_zone    = true
    zone_name      = "other.example.com"
    parent_zone_id = "Z0PARENT00000000000"
  }
  override_resource {
    target          = aws_route53_zone.delegated
    override_during = plan
    values          = { zone_id = "Z0123456789ABCDEFGHIJ", name_servers = ["ns-1.awsdns-01.org"] }
  }
  expect_failures = [check.delegated_zone]
}

run "zone_needs_name_and_parent" {
  command = plan
  variables {
    create_zone = true
    zone_name   = "acc.example.com"
  }
  expect_failures = [aws_route53_zone.delegated]
}

run "service_linked_roles_only_when_named" {
  command = plan
  variables { service_linked_roles = ["lambda", "cloudfront-logger"] }
  assert {
    condition     = sort(keys(aws_iam_service_linked_role.this)) == sort(["cloudfront-logger", "lambda"])
    error_message = "only the named service-linked roles are created"
  }
  assert {
    condition     = aws_iam_service_linked_role.this["lambda"].aws_service_name == "lambda.amazonaws.com"
    error_message = "service principal"
  }
  assert {
    condition     = aws_iam_service_linked_role.this["cloudfront-logger"].aws_service_name == "logger.cloudfront.amazonaws.com"
    error_message = "service principal"
  }
}

run "rejects_unknown_service_linked_role" {
  command = plan
  variables { service_linked_roles = ["ec2"] }
  expect_failures = [var.service_linked_roles]
}

run "next_steps_carry_main_stack_values" {
  command = plan
  # infra/aws/kms.tf creates its own key and alias/<name>-data unless
  # data_kms_key_arn is set, so the tfvars block must carry it.
  assert {
    condition     = strcontains(output.next_steps, "data_kms_key_arn")
    error_message = "next_steps sets data_kms_key_arn"
  }

  assert {
    condition     = strcontains(output.next_steps, "compute_profiles")
    error_message = "next_steps names the compute_profiles apply"
  }
  assert {
    condition     = strcontains(output.next_steps, "platform_permissions_boundary_arn = \"arn:aws:iam::123456789012:policy/app2it-acc-platform-boundary\"")
    error_message = "next_steps sets the platform boundary variable"
  }
  assert {
    condition     = strcontains(output.next_steps, "project_execution_boundary_arn    = \"arn:aws:iam::123456789012:policy/app2it-acc-project-boundary\"")
    error_message = "next_steps sets the project boundary variable"
  }
  assert {
    condition     = strcontains(output.next_steps, "\"data_kms_key_alias\": \"alias/app2it-acc-data\"")
    error_message = "next_steps sets the generator alias"
  }
  assert {
    condition     = strcontains(output.next_steps, "data_kms_key_arn                  = \"arn:aws:kms:us-east-1:123456789012:key/11111111-2222-3333-4444-555555555555\"")
    error_message = "next_steps carries the data key ARN into tfvars"
  }
  assert {
    condition     = strcontains(output.next_steps, "up to 5 minutes")
    error_message = "next_steps notes KMS alias propagation"
  }
  assert {
    condition     = strcontains(output.next_steps, "role/app2it-acc-installer")
    error_message = "next_steps names the role to assume"
  }
}
