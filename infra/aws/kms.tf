# Customer-managed encryption (DECISIONS.md D40). Platform data at rest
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
  description = "KMS key for Aurora storage. Applies only when the cluster is created; empty uses the AWS-managed RDS key."
}

data "aws_region" "current" {}

resource "aws_kms_key" "data" {
  count                   = var.data_kms_key_arn == "" ? 1 : 0
  description             = "appit platform data at rest (${local.name})"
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
