# Customer-managed encryption. Platform data at rest
# (repository backups and the exported audit log) is encrypted with a key in
# the customer's account: their own (data_kms_key_arn) or one created here.
# Control-plane secrets already use their own customer-managed key
# (aws_kms_key.secrets). Bundles stay SSE-S3: Lambda reads them directly.
variable "data_kms_key_arn" {
  type        = string
  default     = ""
  description = "Existing KMS key for platform data at rest. Empty: Terraform creates one. A key you bring needs the CloudWatch Logs statement shown in docs/operators/security.md."
}

variable "database_kms_key_arn" {
  type        = string
  default     = ""
  description = "KMS key for the database's storage. Applies only when the database is created; empty uses the AWS-managed RDS key."
}

data "aws_region" "current" {}

resource "aws_kms_key" "data" {
  count                   = var.data_kms_key_arn == "" ? 1 : 0
  description             = "app2it platform data at rest (${local.name})"
  enable_key_rotation     = true
  deletion_window_in_days = 30
  tags                    = local.installation_tags
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Sid       = "AccountAdministers"
        Effect    = "Allow"
        Principal = { AWS = "arn:${local.partition}:iam::${local.account_id}:root" }
        Action    = "kms:*"
        Resource  = "*"
      },
      {
        Sid       = "AuditLogGroup"
        Effect    = "Allow"
        Principal = { Service = "logs.${data.aws_region.current.region}.amazonaws.com" }
        Action    = ["kms:Encrypt*", "kms:Decrypt*", "kms:ReEncrypt*", "kms:GenerateDataKey*", "kms:Describe*"]
        Resource  = "*"
        Condition = { ArnLike = { "kms:EncryptionContext:aws:logs:arn" = "arn:${local.partition}:logs:${data.aws_region.current.region}:${local.account_id}:log-group:/${local.name}/*" } }
      },
    ]
  })
}

resource "aws_kms_alias" "data" {
  count         = var.data_kms_key_arn == "" ? 1 : 0
  name          = "alias/${local.name}-data"
  target_key_id = aws_kms_key.data[0].key_id
}

locals {
  data_kms_key_arn = var.data_kms_key_arn != "" ? var.data_kms_key_arn : aws_kms_key.data[0].arn
}

output "data_kms_key_arn" { value = local.data_kms_key_arn }

# Apps' settings, secrets included, where AWS holds them: each function version
# and the build transfer bucket. Only the control plane, its build transfer role
# and Lambda may use this key. See docs/design/app-secrets.md.
variable "apps_kms_key_arn" {
  type        = string
  default     = ""
  description = "KMS key that encrypts apps' settings in Lambda and during builds, created by the bootstrap. Empty creates one, which the restricted installer can't do."
  validation {
    condition     = var.apps_kms_key_arn == "" || can(regex("^arn:[a-z0-9-]+:kms:[a-z0-9-]+:[0-9]{12}:key/[0-9a-f-]{36}$", var.apps_kms_key_arn))
    error_message = "apps_kms_key_arn must be the full ARN of a single-Region key, not an alias."
  }
}

resource "aws_kms_key" "apps" {
  count                   = var.apps_kms_key_arn == "" ? 1 : 0
  description             = "app2it apps' settings (${local.name}). Apps can't start without it"
  enable_key_rotation     = true
  deletion_window_in_days = 30
  tags                    = local.installation_tags
  policy = templatefile("${path.module}/templates/apps-key-policy.json.tftpl", {
    partition = local.partition, account_id = local.account_id, region = var.region, name = local.name
  })
}

resource "aws_kms_alias" "apps" {
  count         = var.apps_kms_key_arn == "" ? 1 : 0
  name          = "alias/${local.name}-apps"
  target_key_id = aws_kms_key.apps[0].key_id
}

locals {
  apps_kms_key_arn = var.apps_kms_key_arn != "" ? var.apps_kms_key_arn : aws_kms_key.apps[0].arn
}

resource "aws_iam_role_policy" "control_plane_apps_key" {
  count = var.enable_control_plane_host ? 1 : 0
  name  = "apps-key"
  role  = aws_iam_role.control_plane_host[0].id
  policy = jsonencode({ Version = "2012-10-17", Statement = [{
    Sid       = "EncryptAppSettings"
    Effect    = "Allow"
    Action    = ["kms:GenerateDataKey", "kms:Decrypt", "kms:DescribeKey"]
    Resource  = local.apps_kms_key_arn
    Condition = { StringEquals = { "kms:ViaService" = "lambda.${var.region}.amazonaws.com" } }
  }] })
}

output "apps_kms_key_arn" { value = local.apps_kms_key_arn }
