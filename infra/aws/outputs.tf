output "environment" { value = var.environment }
output "account_id" { value = var.account_id }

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
  value = join("\n", concat([
    "DEPLOYER=lambdaweb",
    "APP2IT_FUNCTION_PREFIX=${var.function_prefix}",
    "APP2IT_DATABASE_PREFIX=${var.database_name_prefix}",
    "APP2IT_APP_LOG_RETENTION_DAYS=${var.app_log_retention_days}",
    "BUILD_MEMORY=${var.build_memory}",
    "ARTIFACT_STORE=s3",
    "AWS_REGION=${var.region}",
    "AWS_ARTIFACT_BUCKET=${aws_s3_bucket.artifacts.bucket}",
    "AWS_EXECUTION_ROLE_ARN=${aws_iam_role.execution.arn}",
    "SECRETS_KMS_KEY_ID=${aws_kms_key.secrets.arn}",
    ], var.enable_databases ? [
    "TENANT_DB_HOST=${aws_rds_cluster.database[0].endpoint}",
    "AURORA_MASTER_SECRET_ARN=${aws_rds_cluster.database[0].master_user_secret[0].secret_arn}",
    "TENANT_DB_SSLMODE=require",
    "LAMBDA_NETWORK_CONNECTOR_ARN=${aws_cloudformation_stack.connector[0].outputs["VersionArn"]}",
    ] : [], var.enable_routing ? [
    "CLOUDFRONT_DISTRIBUTION_ARN=${aws_cloudfront_distribution.apps[0].arn}",
    "CLOUDFRONT_KEY_VALUE_STORE_ARN=${aws_cloudfront_key_value_store.routes[0].arn}",
    "CLOUDFRONT_WILDCARD_DOMAIN=${var.app_domain}",
    ] : [], local.repository_backups ? [
    "GIT_BACKUP_BUCKET=${aws_s3_bucket.repo_backups[0].bucket}",
    ] : [], var.enable_control_plane_host ? [
    "AUDIT_LOG_GROUP=${aws_cloudwatch_log_group.audit[0].name}",
    ] : [], var.enable_project_execution_roles ? [
    "PROJECT_EXECUTION_ROLE_PREFIX=${local.project_role_prefix}",
    "PROJECT_EXECUTION_BOUNDARY_ARN=${local.project_boundary_arn}",
    ] : [], var.enable_ec2_builds ? [
    "BUILD_EXECUTOR=ec2",
    "BUILD_EC2_INSTALLATION=${local.name}",
    "BUILD_EC2_AMI=${var.build_ami_id}",
    "BUILD_EC2_INSTANCE_TYPE=${var.build_instance_type}",
    "BUILD_EC2_SUBNET_ID=${aws_subnet.builds[0].id}",
    "BUILD_EC2_SECURITY_GROUP_ID=${aws_security_group.builds[0].id}",
    "BUILD_EC2_DISK_GIB=${var.build_disk_gib}",
    "BUILD_EC2_PROXY_URL=http://${local.build_proxy_address}:${var.build_proxy_port}",
    ] : [], local.codebuild_env, var.enable_log_forwarder ? [
    "LOG_FORWARDER_ARN=${aws_lambda_function.log_forwarder[0].arn}",
    "LOG_OWNER_ACCOUNT=${local.account_id}",
  ] : []))
}

output "secrets_kms_key_id" { value = aws_kms_key.secrets.arn }
output "tenant_db_host" { value = var.enable_databases ? aws_rds_cluster.database[0].endpoint : null }
output "aurora_master_secret_arn" { value = var.enable_databases ? aws_rds_cluster.database[0].master_user_secret[0].secret_arn : null }
output "network_connector_arn" { value = var.enable_databases ? aws_cloudformation_stack.connector[0].outputs["VersionArn"] : null }
output "private_subnet_ids" { value = aws_subnet.private[*].id }
output "control_plane_security_group_id" { value = var.enable_databases ? aws_security_group.control_plane[0].id : null }
output "database_test_role_arn" { value = var.enable_databases ? aws_iam_role.database_test[0].arn : null }

output "cloudfront_distribution_arn" { value = var.enable_routing ? aws_cloudfront_distribution.apps[0].arn : null }
output "cloudfront_distribution_id" { value = var.enable_routing ? aws_cloudfront_distribution.apps[0].id : null }
output "cloudfront_key_value_store_arn" { value = var.enable_routing ? aws_cloudfront_key_value_store.routes[0].arn : null }
output "app_domain" { value = var.app_domain }
