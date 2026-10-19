# Audit log export (DECISIONS.md D38): the control plane copies every audit
# event to this log group as a JSON line. CloudWatch Logs keeps it for the
# retention below, independent of the control plane's database; the host may
# write to it but never delete from it.
variable "audit_log_retention_days" {
  type        = number
  default     = 400
  description = "Days CloudWatch Logs keeps exported audit events (ISO 27001 evidence usually needs at least a year)."
  validation {
    condition     = contains([1, 3, 5, 7, 14, 30, 60, 90, 120, 150, 180, 365, 400, 545, 731, 1096, 1827, 2192, 2557, 2922, 3288, 3653], var.audit_log_retention_days)
    error_message = "Use a retention CloudWatch Logs supports, e.g. 365, 400, 731 or 1827 days."
  }
}

resource "aws_cloudwatch_log_group" "audit" {
  count             = var.enable_control_plane_host ? 1 : 0
  name              = "/${local.name}/audit"
  retention_in_days = var.audit_log_retention_days
  kms_key_id        = local.data_kms_key_arn
  tags              = local.installation_tags
}

resource "aws_iam_role_policy" "control_plane_audit_export" {
  count = var.enable_control_plane_host ? 1 : 0
  role  = aws_iam_role.control_plane_host[0].id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = ["logs:CreateLogStream", "logs:PutLogEvents"]
      Resource = "${aws_cloudwatch_log_group.audit[0].arn}:*"
    }]
  })
}

output "audit_log_group" { value = var.enable_control_plane_host ? aws_cloudwatch_log_group.audit[0].name : null }
