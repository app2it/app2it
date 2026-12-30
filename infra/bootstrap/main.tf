# Customer bootstrap. Applied by a customer security or admin identity,
# never by the installer: it creates the installer role, its generated grant,
# the two permissions boundaries, and optionally the data key, a delegated zone
# and first-use service-linked roles. It reads only reviewed generator output
# from var.policy_dir and runs no code at plan time.

data "aws_caller_identity" "current" {}
data "aws_partition" "current" {}

locals {
  name       = "${var.name_prefix}-${var.environment}"
  account_id = data.aws_caller_identity.current.account_id
  partition  = data.aws_partition.current.partition
  iam_arn    = "arn:${local.partition}:iam::${local.account_id}"

  # Tags. app2it:installation is the installer grant's ownership tag: the
  # installer manages KMS keys, secrets, EC2, RDS and other resources that carry
  # it (scripts/installer-*-policy.py). It is therefore never a provider default
  # tag here, and never on the data key, which the customer owns. It goes only on
  # IAM resources and the hosted zone, where the installer grant is scoped by
  # exact ARN or zone ID (and explicitly denies the installer role and both
  # boundaries), so the tag adds no authority.
  default_tags      = merge(var.tags, { "app2it:managed-by" = "terraform-bootstrap" })
  installation_tags = { "app2it:installation" = local.name }

  platform_boundary_name = "${local.name}-platform-boundary"
  project_boundary_name  = "${local.name}-project-boundary"
  installer_name         = "${local.name}-installer"
  data_alias             = "alias/${local.name}-data"

  installer_role_arn    = "${local.iam_arn}:role/${local.installer_name}"
  platform_boundary_arn = "${local.iam_arn}:policy/${local.platform_boundary_name}"
  project_boundary_arn  = "${local.iam_arn}:policy/${local.project_boundary_name}"

  # Generated policies and their manifest.
  manifest      = jsondecode(file("${var.policy_dir}/manifest.json"))
  managed_files = sort(tolist(fileset(var.policy_dir, "managed-*.json")))
  has_inline    = fileexists("${var.policy_dir}/inline-01.json")
  policy_files  = concat(local.managed_files, local.has_inline ? ["inline-01.json"] : [])

  listed_ok = alltrue([for f in local.policy_files : contains(keys(local.manifest.policies), trimsuffix(f, ".json"))])
  hashes_ok = alltrue([for name, meta in local.manifest.policies :
  fileexists("${var.policy_dir}/${name}.json") && try(filesha256("${var.policy_dir}/${name}.json") == meta.sha256, false)])
  inputs_ok = alltrue([
    try(local.manifest.inputs.account_id, "") == local.account_id,
    try(local.manifest.inputs.region, "") == var.region,
    try(local.manifest.inputs.name_prefix, "") == var.name_prefix,
    try(local.manifest.inputs.environment, "") == var.environment,
    try(local.manifest.inputs.installer_role_arn, "") == local.installer_role_arn,
    try(local.manifest.inputs.platform_boundary_arn, "") == local.platform_boundary_arn,
    try(local.manifest.inputs.project_boundary_arn, "") == local.project_boundary_arn,
    !var.create_data_key || try(local.manifest.inputs.data_kms_key_alias, "") == local.data_alias,
  ])
  # IAM's default is 10 managed policies per role. The generator records a higher
  # limit (at most 20) when the customer has raised that quota.
  max_managed = min(try(tonumber(local.manifest.limits.max_managed_policies), 10), 20)
  policies_ok = length(local.managed_files) <= local.max_managed && length(local.policy_files) > 0 && local.listed_ok && local.hashes_ok && local.inputs_ok

  # Boundaries: generated defaults (scripts/boundary-policy.py) unless both
  # custom documents are supplied.
  custom_boundaries = var.platform_boundary_json != "" && var.project_boundary_json != ""
  one_custom        = (var.platform_boundary_json != "") != (var.project_boundary_json != "")
  boundaries_ok     = !local.one_custom && (var.accept_default_boundaries || local.custom_boundaries)
  default_platform  = fileexists("${var.policy_dir}/platform-boundary.json") ? file("${var.policy_dir}/platform-boundary.json") : ""
  default_project   = fileexists("${var.policy_dir}/project-boundary.json") ? file("${var.policy_dir}/project-boundary.json") : ""
  generated_boundary_hashes_ok = local.custom_boundaries || alltrue([for name in ["platform-boundary", "project-boundary"] :
    try(fileexists("${var.policy_dir}/${name}.json") && filesha256("${var.policy_dir}/${name}.json") == local.manifest.boundaries[name].sha256, false)
  ])
  platform_boundary = local.custom_boundaries ? var.platform_boundary_json : local.default_platform
  project_boundary  = local.custom_boundaries ? var.project_boundary_json : local.default_project
}

check "generated_policies" {
  assert {
    condition     = length(local.managed_files) <= local.max_managed
    error_message = "More than ${local.max_managed} managed policies, the limit recorded in manifest.json. Regenerate with a smaller grant, or raise the role's IAM quota and max_managed_policies (up to 20)."
  }
  assert {
    condition     = length(local.policy_files) > 0 && local.listed_ok && local.hashes_ok
    error_message = "The policy files in ${var.policy_dir} differ from manifest.json (edited, missing or stale). Rerun make installer-policies ENV=${var.environment}."
  }
  assert {
    condition     = local.inputs_ok
    error_message = "manifest.json was generated for a different account, Region, installation or ARNs. Set infra/aws/${var.environment}.installer.json to this module's names (see output next_steps) and rerun make installer-policies ENV=${var.environment}."
  }
}

check "generated_boundaries" {
  assert {
    condition     = local.generated_boundary_hashes_ok
    error_message = "The generated boundary files differ from manifest.json (edited, missing or stale). Rerun make installer-policies ENV=${var.environment}."
  }
}

# Boundaries: created here, attached by the main stack to the roles it creates
#. The installer grant denies changing them.
resource "aws_iam_policy" "platform_boundary" {
  name        = local.platform_boundary_name
  description = "Permissions boundary for ${local.name} platform roles (D93)"
  policy      = local.platform_boundary
  tags        = local.installation_tags
  lifecycle {
    precondition {
      condition     = local.boundaries_ok
      error_message = "Review ${var.policy_dir}/platform-boundary.json and project-boundary.json with your security team, then set accept_default_boundaries = true, or supply both platform_boundary_json and project_boundary_json. One custom document alone is refused."
    }
    precondition {
      condition     = local.platform_boundary != "" && local.project_boundary != ""
      error_message = "No boundary documents: run make installer-policies ENV=${var.environment}, which writes platform-boundary.json and project-boundary.json to ${var.policy_dir}."
    }
    precondition {
      condition     = local.generated_boundary_hashes_ok
      error_message = "The generated boundary files failed the manifest SHA-256 checks; see check.generated_boundaries."
    }
  }
}

resource "aws_iam_policy" "project_boundary" {
  name        = local.project_boundary_name
  description = "Permissions boundary for ${local.name} project runtime roles (D93)"
  policy      = local.project_boundary
  tags        = local.installation_tags
  lifecycle {
    precondition {
      condition     = local.boundaries_ok
      error_message = "Review ${var.policy_dir}/platform-boundary.json and project-boundary.json with your security team, then set accept_default_boundaries = true, or supply both platform_boundary_json and project_boundary_json. One custom document alone is refused."
    }
    precondition {
      condition     = local.platform_boundary != "" && local.project_boundary != ""
      error_message = "No boundary documents: run make installer-policies ENV=${var.environment}, which writes platform-boundary.json and project-boundary.json to ${var.policy_dir}."
    }
    precondition {
      condition     = local.generated_boundary_hashes_ok
      error_message = "The generated boundary files failed the manifest SHA-256 checks; see check.generated_boundaries."
    }
  }
}

# The installer role.
locals {
  trust_conditions = merge(
    var.require_mfa ? { Bool = { "aws:MultiFactorAuthPresent" = "true" } } : {},
    var.external_id != "" ? { StringEquals = { "sts:ExternalId" = var.external_id } } : {},
  )
  installer_trust = jsonencode({
    Version = "2012-10-17"
    Statement = [merge({
      Sid       = "TrustedInstallerPrincipals"
      Effect    = "Allow"
      Principal = { AWS = var.installer_trusted_principal_arns }
      Action    = ["sts:AssumeRole", "sts:TagSession"]
    }, length(local.trust_conditions) > 0 ? { Condition = local.trust_conditions } : {})]
  })
}

resource "aws_iam_role" "installer" {
  name                 = local.installer_name
  description          = "Restricted app2it installer for ${local.name} (D93)"
  assume_role_policy   = local.installer_trust
  max_session_duration = var.installer_max_session_hours * 3600
  tags                 = local.installation_tags
  # Here as well as on the policies: with no policy files, nothing else would
  # evaluate this, and the role would be planned with an empty grant.
  lifecycle {
    precondition {
      condition     = local.policies_ok
      error_message = "The generated policies failed the bootstrap checks; see check.generated_policies."
    }
  }
}

resource "aws_iam_policy" "grant" {
  for_each    = toset(local.managed_files)
  name        = "${local.installer_name}-${trimsuffix(each.value, ".json")}"
  description = "Generated installer grant for ${local.name} (scripts/installer-policy.py)"
  policy      = file("${var.policy_dir}/${each.value}")
  tags        = local.installation_tags
  lifecycle {
    precondition {
      condition     = local.policies_ok
      error_message = "The generated policies failed the bootstrap checks; see check.generated_policies."
    }
  }
}

resource "aws_iam_role_policy_attachment" "grant" {
  for_each   = aws_iam_policy.grant
  role       = aws_iam_role.installer.name
  policy_arn = each.value.arn
}

resource "aws_iam_role_policy" "inline" {
  count  = local.has_inline ? 1 : 0
  name   = "${local.installer_name}-inline-01"
  role   = aws_iam_role.installer.id
  policy = file("${var.policy_dir}/inline-01.json")
  lifecycle {
    precondition {
      condition     = local.policies_ok
      error_message = "The generated policies failed the bootstrap checks; see check.generated_policies."
    }
  }
}

# The customer data key. The generator names it through the fixed alias
# (data_kms_key_alias), and the main stack gets its ARN as data_kms_key_arn.
locals {
  data_key_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        # The account administers the key through IAM. This keeps the key
        # manageable and passes KMS's policy lockout safety check.
        Sid       = "AccountAdministers"
        Effect    = "Allow"
        Principal = { AWS = "arn:${local.partition}:iam::${local.account_id}:root" }
        Action    = "kms:*"
        Resource  = "*"
      },
      {
        # The audit log group (infra/aws/audit.tf) is encrypted with this key; as
        # in infra/aws/kms.tf, CloudWatch Logs may use it only for this
        # installation's log groups.
        Sid       = "AuditLogGroup"
        Effect    = "Allow"
        Principal = { Service = "logs.${var.region}.amazonaws.com" }
        Action    = ["kms:Encrypt*", "kms:Decrypt*", "kms:ReEncrypt*", "kms:GenerateDataKey*", "kms:Describe*"]
        Resource  = "*"
        Condition = { ArnLike = { "kms:EncryptionContext:aws:logs:arn" = "arn:${local.partition}:logs:${var.region}:${local.account_id}:log-group:/${local.name}/*" } }
      },
    ]
  })
}

resource "aws_kms_key" "data" {
  count                              = var.create_data_key ? 1 : 0
  description                        = "app2it platform data at rest (${local.name}), customer-owned (D93)"
  key_usage                          = "ENCRYPT_DECRYPT"
  customer_master_key_spec           = "SYMMETRIC_DEFAULT"
  multi_region                       = false
  enable_key_rotation                = true
  deletion_window_in_days            = var.data_key_deletion_window_days
  bypass_policy_lockout_safety_check = false
  policy                             = local.data_key_policy
  # Customer tags only (they also arrive through default_tags); never
  # app2it:installation, so the installer can't manage the key as its own.
  tags = var.tags
}

resource "aws_kms_alias" "data" {
  count         = var.create_data_key ? 1 : 0
  name          = local.data_alias
  target_key_id = aws_kms_key.data[0].key_id
}

# Encrypts apps' settings (infra/aws/kms.tf). Its policy lets only the control
# plane and Lambda use it, and the installer can't create a key with a policy.
resource "aws_kms_key" "apps" {
  count                              = var.create_apps_key ? 1 : 0
  description                        = "app2it apps' settings (${local.name}). Apps can't start without it"
  key_usage                          = "ENCRYPT_DECRYPT"
  customer_master_key_spec           = "SYMMETRIC_DEFAULT"
  multi_region                       = false
  enable_key_rotation                = true
  deletion_window_in_days            = 30
  bypass_policy_lockout_safety_check = false
  policy = templatefile("${path.module}/../aws/templates/apps-key-policy.json.tftpl", {
    partition = local.partition, account_id = local.account_id, region = var.region, name = local.name
  })
  # Never app2it:installation, as for the data key.
  tags = var.tags
}

resource "aws_kms_alias" "apps" {
  count         = var.create_apps_key ? 1 : 0
  name          = "alias/${local.name}-apps"
  target_key_id = aws_kms_key.apps[0].key_id
}

# The delegated zone for the platform domain.
resource "aws_route53_zone" "delegated" {
  count   = var.create_zone ? 1 : 0
  name    = var.zone_name
  comment = "app2it platform domain for ${local.name} (D93)"
  tags    = local.installation_tags
  lifecycle {
    precondition {
      condition     = var.zone_name != "" && var.parent_zone_id != ""
      error_message = "create_zone needs zone_name and parent_zone_id."
    }
  }
}

# The generated grant names the zone by ID and app_domain (recorded in its
# hash-covered manifest), which match only after this zone is created and the
# grant regenerated. So with create_zone, the first apply creates the zone and
# this check warns; set hosted_zone_id and app_domain, rerun make
# installer-policies and apply again (only the grant policies change).
check "delegated_zone" {
  assert {
    condition = !var.create_zone || (
      try(local.manifest.inputs.hosted_zone_id, "") == try(aws_route53_zone.delegated[0].zone_id, "") &&
      try(local.manifest.inputs.app_domain, "") == var.zone_name
    )
    error_message = "The generated grant doesn't name both the delegated zone ID and app_domain. Set hosted_zone_id and app_domain in infra/aws/${var.environment}.installer.json to this zone, rerun make installer-policies ENV=${var.environment}, and apply again."
  }
}

resource "aws_route53_record" "delegation" {
  count   = var.create_zone ? 1 : 0
  zone_id = var.parent_zone_id
  name    = var.zone_name
  type    = "NS"
  ttl     = 300
  records = aws_route53_zone.delegated[0].name_servers
}

# Service-linked roles for a first-use account. They are account-wide, so they
# carry no installation tag. The admin names the missing ones rather than the
# module detecting them: a role this module created would read as present on the
# next plan, which would then delete it. The names follow AWS documentation and
# the main stack's needs. The first acceptance account already had all four, so
# fresh-account necessity is not yet live-verified.
locals {
  service_linked = {
    elasticloadbalancing = "elasticloadbalancing.amazonaws.com"
    rds                  = "rds.amazonaws.com"
    lambda               = "lambda.amazonaws.com"
    cloudfront-logger    = "logger.cloudfront.amazonaws.com"
    cloudfront-vpc       = "vpcorigin.cloudfront.amazonaws.com" # for api_entry = "cloudfront"
  }
}

resource "aws_iam_service_linked_role" "this" {
  for_each         = var.service_linked_roles
  aws_service_name = local.service_linked[each.value]
}
