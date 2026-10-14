output "region" {
  description = "Region the resources live in."
  value       = var.region
}

output "artifact_bucket" {
  description = "Versioned S3 bucket for build bundles (AWS_ARTIFACT_BUCKET)."
  value       = aws_s3_bucket.artifacts.bucket
}

output "execution_role_arn" {
  description = "Role assumed by every Web Function (AWS_EXECUTION_ROLE_ARN)."
  value       = aws_iam_role.execution.arn
}

output "operator_policy_arn" {
  description = "IAM policy to attach to the control plane's user or role."
  value       = var.create_operator_policy ? aws_iam_policy.operator[0].arn : null
}

output "control_plane_env" {
  description = "Environment variables to run the control plane with DEPLOYER=lambdaweb."
  value       = <<-EOT
    DEPLOYER=lambdaweb
    ARTIFACT_STORE=s3
    AWS_REGION=${var.region}
    AWS_ARTIFACT_BUCKET=${aws_s3_bucket.artifacts.bucket}
    AWS_EXECUTION_ROLE_ARN=${aws_iam_role.execution.arn}
  EOT
}
