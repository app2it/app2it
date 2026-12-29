output "installer_role_arn" {
  value = aws_iam_role.installer.arn
}

output "platform_boundary_arn" {
  value = aws_iam_policy.platform_boundary.arn
}

output "project_boundary_arn" {
  value = aws_iam_policy.project_boundary.arn
}

output "data_key_arn" {
  value = var.create_data_key ? aws_kms_key.data[0].arn : ""
}

output "data_key_alias" {
  value = var.create_data_key ? local.data_alias : ""
}

output "apps_key_arn" {
  value = var.create_apps_key ? aws_kms_key.apps[0].arn : ""
}

output "zone_id" {
  value = var.create_zone ? aws_route53_zone.delegated[0].zone_id : ""
}

output "zone_name_servers" {
  value = var.create_zone ? aws_route53_zone.delegated[0].name_servers : []
}

locals {
  # The main stack (infra/aws) creates its own data key and alias/<name>-data
  # unless data_kms_key_arn is set (kms.tf), so it must carry this key's ARN.
  data_key_tfvars = var.create_data_key ? "data_kms_key_arn                  = \"${aws_kms_key.data[0].arn}\"" : "data_kms_key_arn                  = \"<your existing key ARN>\"  # no data key created here"
  apps_key_tfvars = "apps_kms_key_arn                  = \"${var.create_apps_key ? aws_kms_key.apps[0].arn : "<your existing key ARN>"}\""
  zone_tfvars     = var.create_zone ? "\n  app_domain                        = \"${var.zone_name}\"\n  app_hosted_zone_id                = \"${aws_route53_zone.delegated[0].zone_id}\"" : ""
  data_key_json   = var.create_data_key ? "\"data_kms_key_alias\": \"${local.data_alias}\"" : "\"data_kms_key_arn\": \"<your existing key ARN>\""
  zone_json       = var.create_zone ? ",\n    \"app_domain\": \"${var.zone_name}\",\n    \"hosted_zone_id\": \"${aws_route53_zone.delegated[0].zone_id}\"" : ""
}

output "next_steps" {
  description = "The values to copy into infra/aws/<env>.installer.json and <env>.tfvars."
  value       = <<-EOT
    1. infra/aws/${var.environment}.installer.json must contain (manifest.json is checked against these;
       rerun make installer-policies ENV=${var.environment} after any change):
        "installer_role_arn": "${local.installer_role_arn}",
        "platform_boundary_arn": "${local.platform_boundary_arn}",
        "project_boundary_arn": "${local.project_boundary_arn}",
        ${local.data_key_json}${local.zone_json}
    ${var.create_zone ? "   The hosted_zone_id is new on the first apply: set it, regenerate and apply this module again.\n" : ""}
    2. infra/aws/${var.environment}.tfvars:
      platform_permissions_boundary_arn = "${local.platform_boundary_arn}"
      project_execution_boundary_arn    = "${local.project_boundary_arn}"
      ${local.data_key_tfvars}
      ${local.apps_key_tfvars}${local.zone_tfvars}
    ${var.create_data_key ? "\n   A new KMS alias can take up to 5 minutes to take effect; wait that long before the first install.\n" : ""}
    3. Assume ${local.installer_role_arn}
       and run scripts/tf.sh ${var.environment} plan. The first host apply stops at the launch.
    4. As admin: add compute_profiles to infra/aws/${var.environment}.installer.json with the real AMI,
       subnet and security group, rerun make installer-policies ENV=${var.environment} and apply this
       module again. Then apply the main stack again as the installer.
    5. Once the main stack has created the host, as admin: set controller_instance_id in
       infra/aws/${var.environment}.installer.json to its real ID, rerun make installer-policies ENV=${var.environment}
       and apply this module again. The installer can't send the host upgrade command until then.
  EOT
}
