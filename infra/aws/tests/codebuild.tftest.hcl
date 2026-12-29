# All providers are mocked and every run is plan-only. These tests never
# create AWS resources or touch the installed platform's state.
mock_provider "aws" {
  override_during = plan
  mock_data "aws_iam_policy_document" {
    defaults = { json = "{\"Version\":\"2012-10-17\",\"Statement\":[]}" }
  }
  mock_resource "aws_acm_certificate" {
    defaults = { arn = "arn:aws:acm:us-east-1:123456789012:certificate/00000000-0000-0000-0000-000000000000", domain_validation_options = [{ domain_name = "api.apps.example.com", resource_record_name = "_mock.apps.example.com", resource_record_type = "CNAME", resource_record_value = "_mock.aws" }] }
  }
  mock_data "aws_partition" {
    defaults = { partition = "aws", dns_suffix = "amazonaws.com", reverse_dns_prefix = "com.amazonaws" }
  }
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012", arn = "arn:aws:iam::123456789012:root", user_id = "test" }
  }
  mock_data "aws_availability_zones" {
    defaults = { names = ["us-east-1a", "us-east-1b", "us-east-1c"] }
  }
  mock_data "aws_ssm_parameter" {
    defaults = { value = "ami-0123456789abcdef0" }
  }
  mock_resource "aws_rds_cluster" {
    defaults = { master_user_secret = [{ secret_arn = "arn:aws:secretsmanager:us-east-1:123456789012:secret:mock", kms_key_id = "mock", secret_status = "active" }] }
  }
  mock_resource "aws_cloudformation_stack" {
    defaults = { outputs = { VersionArn = "arn:aws:lambda:us-east-1:123456789012:network-connector:mock:1" } }
  }
  mock_resource "aws_iam_role" {
    defaults = { arn = "arn:aws:iam::123456789012:role/mock" }
  }
  mock_resource "aws_iam_policy" {
    defaults = { arn = "arn:aws:iam::123456789012:policy/mock" }
  }
  mock_resource "aws_lb" {
    defaults = { arn = "arn:aws:elasticloadbalancing:us-east-1:123456789012:loadbalancer/app/mock/0000000000000000" }
  }
  mock_resource "aws_lb_target_group" {
    defaults = { arn = "arn:aws:elasticloadbalancing:us-east-1:123456789012:targetgroup/mock/0000000000000000" }
  }
  mock_resource "aws_lb_listener" {
    defaults = { arn = "arn:aws:elasticloadbalancing:us-east-1:123456789012:listener/app/mock/0000000000000000/0000000000000000" }
  }
  mock_resource "aws_wafv2_web_acl" {
    defaults = { arn = "arn:aws:wafv2:us-east-1:123456789012:regional/webacl/mock/00000000-0000-0000-0000-000000000000" }
  }
  mock_resource "aws_kms_key" {
    defaults = { arn = "arn:aws:kms:us-east-1:123456789012:key/00000000-0000-0000-0000-000000000000" }
  }
  mock_resource "aws_instance" {
    defaults = { private_ip = "10.42.80.5", iam_instance_profile = "" }
  }
}
mock_provider "aws" {
  alias           = "edge"
  override_during = plan
  mock_resource "aws_acm_certificate" {
    defaults = { arn = "arn:aws:acm:us-east-1:123456789012:certificate/00000000-0000-0000-0000-000000000000", domain_validation_options = [{ domain_name = "apps.example.com", resource_record_name = "_mock.apps.example.com", resource_record_type = "CNAME", resource_record_value = "_mock.aws" }] }
  }
}
variables {
  account_id                     = "123456789012"
  app_domain                     = "apps.example.com"
  enable_databases               = true
  enable_control_plane_host      = true
  control_plane_release_digest   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
  control_plane_installer_digest = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
  app_hosted_zone_id             = "ZMOCK"
}
run "off_by_default" {
  command = plan
  assert {
    condition     = length(aws_cloudformation_stack.codebuild) + length(aws_s3_bucket.codebuild) + length(aws_iam_role.codebuild) + length(aws_iam_role.codebuild_transfer) + length(aws_cloudwatch_log_group.codebuild) + length(aws_iam_role_policy.control_plane_codebuild) == 0
    error_message = "An installation that does not opt in must get no CodeBuild resources or permissions."
  }
  assert {
    condition     = length(local.codebuild_env) == 0
    error_message = "Host configuration must not change unless CodeBuild is enabled."
  }
}
run "codebuild_builds" {
  command = plan
  variables {
    enable_codebuild_builds           = true
    platform_permissions_boundary_arn = "arn:aws:iam::123456789012:policy/CustomerPlatformBoundary"
  }
  override_resource {
    target          = aws_s3_bucket.codebuild[0]
    override_during = plan
    values          = { id = "app2it-dev-builds-mock", bucket = "app2it-dev-builds-mock", arn = "arn:aws:s3:::app2it-dev-builds-mock" }
  }
  override_resource {
    target          = aws_iam_role.codebuild_transfer[0]
    override_during = plan
    values          = { arn = "arn:aws:iam::123456789012:role/transfer-mock" }
  }
  override_resource {
    target          = aws_iam_role.control_plane_host[0]
    override_during = plan
    values          = { arn = "arn:aws:iam::123456789012:role/host-mock" }
  }
  override_resource {
    target          = aws_cloudwatch_log_group.codebuild[0]
    override_during = plan
    values          = { arn = "arn:aws:logs:us-east-1:123456789012:log-group:/mock/builds" }
  }
  assert {
    condition = (
      jsondecode(aws_cloudformation_stack.codebuild[0].template_body).Resources.Project.Properties.Environment == {
        Type  = "ARM_LAMBDA_MICROVM", ComputeType = "BUILD_MICROVM_BASE_2GB", PrivilegedMode = true
        Image = "aws/codebuild/amazonlinux-aarch64-lambda-microvm-standard:nodejs24"
      } &&
      jsondecode(aws_cloudformation_stack.codebuild[0].template_body).Resources.Project.Properties.LogsConfig.CloudWatchLogs.GroupName == "/${local.name}/builds"
    )
    error_message = "Builds must run on MicroVMs, privileged so the agent can isolate them, and log only to the build log group."
  }
  assert {
    condition     = aws_iam_role.codebuild[0].permissions_boundary == var.platform_permissions_boundary_arn && aws_iam_role.codebuild_transfer[0].permissions_boundary == var.platform_permissions_boundary_arn
    error_message = "Both build roles must carry the customer's ceiling."
  }
  assert {
    condition     = jsondecode(aws_iam_role_policy.codebuild[0].policy).Statement == [{ Effect = "Allow", Action = ["logs:CreateLogStream", "logs:PutLogEvents"], Resource = "arn:aws:logs:us-east-1:123456789012:log-group:/mock/builds:*" }]
    error_message = "The role inside the build VM may only write build logs."
  }
  assert {
    condition     = jsondecode(aws_iam_role.codebuild_transfer[0].assume_role_policy).Statement == [{ Effect = "Allow", Principal = { AWS = "arn:aws:iam::123456789012:role/host-mock" }, Action = "sts:AssumeRole" }]
    error_message = "Only the control-plane host may assume the transfer role."
  }
  assert {
    condition     = jsondecode(aws_iam_role_policy.codebuild_transfer[0].policy).Statement[0].Resource == ["arn:aws:s3:::app2it-dev-builds-mock/jobs/*", "arn:aws:s3:::app2it-dev-builds-mock/agent/*"]
    error_message = "The transfer role must reach only the transfer bucket's job and agent objects."
  }
  assert {
    condition = (
      one(one(aws_s3_bucket_server_side_encryption_configuration.codebuild[0].rule).apply_server_side_encryption_by_default).kms_master_key_id == local.apps_kms_key_arn &&
      aws_iam_role.codebuild_transfer[0].name == "app2it-dev-build-transfer" &&
      jsondecode(aws_iam_role_policy.codebuild_transfer[0].policy).Statement[1].Resource == local.apps_kms_key_arn &&
      startswith(aws_s3_bucket.codebuild[0].bucket_prefix, "app2it-dev-builds-")
    )
    error_message = "Build files hold apps' settings: they must use the apps key, which the transfer role may use for this bucket."
  }
  assert {
    condition = alltrue([for s in jsondecode(aws_iam_role_policy.control_plane_codebuild[0].policy).Statement :
      s.Effect == "Deny" ? s.Action == ["iam:PassRole"] : s.Resource != "*"
    ])
    error_message = "The controller's build permissions must name their resources, with no role to pass."
  }
  assert {
    condition     = aws_s3_bucket_lifecycle_configuration.codebuild[0].rule[0].expiration[0].days == 1 && aws_cloudwatch_log_group.codebuild[0].retention_in_days == 1
    error_message = "Build files and logs must expire after a day."
  }
  assert {
    condition = local.codebuild_env == tolist([
      "BUILD_EXECUTOR=codebuild", "BUILD_CODEBUILD_PROJECT=${local.name}-builds", "BUILD_CODEBUILD_BUCKET=app2it-dev-builds-mock",
      "BUILD_CODEBUILD_TRANSFER_ROLE_ARN=arn:aws:iam::123456789012:role/transfer-mock"
    ])
    error_message = "Host configuration must select CodeBuild and name its resources."
  }
}
run "larger_build_vms" {
  command = plan
  variables {
    enable_codebuild_builds = true
    codebuild_compute_type  = "BUILD_MICROVM_BASE_8GB"
  }
  assert {
    condition     = jsondecode(aws_cloudformation_stack.codebuild[0].template_body).Resources.Project.Properties.Environment.ComputeType == "BUILD_MICROVM_BASE_8GB"
    error_message = "codebuild_compute_type must reach the project."
  }
}
run "unknown_size_is_rejected" {
  command = plan
  variables {
    enable_codebuild_builds = true
    codebuild_compute_type  = "BUILD_GENERAL1_SMALL"
  }
  expect_failures = [var.codebuild_compute_type]
}
run "one_executor_at_a_time" {
  command = plan
  variables {
    enable_codebuild_builds    = true
    enable_ec2_builds          = true
    build_ami_id               = "ami-0123456789abcdef0"
    enable_managed_build_proxy = true
    build_proxy_ami_id         = "ami-0123456789abcdef1"
  }
  expect_failures = [aws_cloudwatch_log_group.codebuild]
}
run "waits_for_the_host" {
  command = plan
  variables {
    enable_codebuild_builds   = true
    enable_control_plane_host = false
  }
  assert {
    condition     = length(aws_cloudformation_stack.codebuild) + length(aws_s3_bucket.codebuild) + length(aws_iam_role.codebuild_transfer) + length(aws_iam_role_policy.control_plane_codebuild) + length(local.codebuild_env) == 0
    error_message = "A new installation's base stack must plan with CodeBuild chosen and no host yet."
  }
}
