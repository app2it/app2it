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
  enable_routing                 = true
  account_id                     = "123456789012"
  app_domain                     = "apps.example.com"
  enable_databases               = true
  enable_control_plane_host      = true
  control_plane_release_digest   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
  control_plane_installer_digest = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
  app_hosted_zone_id             = "ZMOCK"
}
run "defaults" {
  command = plan
  assert {
    condition     = length(aws_cloudwatch_metric_alarm.security) + length(aws_cloudwatch_log_metric_filter.security) == 0
    error_message = "Without a topic there must be no alarms."
  }
  assert {
    condition     = aws_cloudfront_distribution.apps[0].default_cache_behavior[0].response_headers_policy_id == "67f7725c-6f97-4210-82d7-5512b31e9d03"
    error_message = "Apps must get AWS's managed security headers by default."
  }
  assert {
    condition     = alltrue([for b in aws_cloudfront_distribution.apps[0].ordered_cache_behavior : try(b.response_headers_policy_id, null) == null || b.response_headers_policy_id == ""])
    error_message = "The sign-in paths keep the control plane's own headers."
  }
}
run "apps_key" {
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
      ["arn:aws:iam::123456789012:role/app2it-dev-control-plane-host", "lambda.us-east-1.amazonaws.com"],
      ["arn:aws:iam::123456789012:role/app2it-dev-build-transfer", "s3.us-east-1.amazonaws.com"],
    ]
    error_message = "Only the control plane, through Lambda, and the build transfer role, through S3, may use the key."
  }
  assert {
    condition     = aws_kms_key.apps[0].enable_key_rotation && aws_kms_key.apps[0].deletion_window_in_days == 30 && aws_kms_alias.apps[0].name == "alias/app2it-dev-apps"
    error_message = "The key must rotate, and wait 30 days before it can be deleted: apps can't start without it."
  }
  assert {
    condition     = aws_iam_role.control_plane_host[0].name == "app2it-dev-control-plane-host" && jsondecode(aws_iam_role_policy.control_plane_apps_key[0].policy).Statement[0].Resource == local.apps_kms_key_arn
    error_message = "The role that the key's policy names must exist, and may use only this key."
  }
}
run "apps_key_from_the_bootstrap" {
  command = plan
  variables { apps_kms_key_arn = "arn:aws:kms:us-east-1:123456789012:key/22222222-2222-2222-2222-222222222222" }
  assert {
    condition     = length(aws_kms_key.apps) + length(aws_kms_alias.apps) == 0 && local.apps_kms_key_arn == var.apps_kms_key_arn
    error_message = "A supplied key must be used, with none created."
  }
}
run "apps_key_must_be_exact" {
  command = plan
  variables { apps_kms_key_arn = "alias/app2it-dev-apps" }
  expect_failures = [var.apps_kms_key_arn]
}
run "app_firewall" {
  command = plan
  override_resource {
    target          = aws_wafv2_web_acl.apps[0]
    override_during = plan
    values          = { arn = "arn:aws:wafv2:us-east-1:123456789012:global/webacl/app2it-dev-apps/mock" }
  }
  assert {
    condition     = aws_cloudfront_distribution.apps[0].web_acl_id == "arn:aws:wafv2:us-east-1:123456789012:global/webacl/app2it-dev-apps/mock" && aws_wafv2_web_acl.apps[0].scope == "CLOUDFRONT"
    error_message = "Apps must be behind their own firewall by default."
  }
  assert {
    condition = { for r in aws_wafv2_web_acl.apps[0].rule : r.priority => r.name } == {
      "1" = "rate-limit", "2" = "ip-reputation", "3" = "known-bad-inputs"
    }
    error_message = "The firewall must have these three rules, the rate limit first."
  }
  assert {
    condition = alltrue([for r in aws_wafv2_web_acl.apps[0].rule : r.name == "rate-limit" ? (
      one(one(one(r.action).block).custom_response).response_code == 429 &&
      one(one(r.statement).rate_based_statement).limit == 10000 &&
      length(one(one(r.statement).rate_based_statement).custom_key) == 2
      ) : (
      length(one(r.override_action).none) == 1 &&
      contains(["AWSManagedRulesAmazonIpReputationList", "AWSManagedRulesKnownBadInputsRuleSet"], one(one(r.statement).managed_rule_group_statement).name)
    )])
    error_message = "The limit must count each address and app and answer 429, and Amazon's rules must block, without the common rule set, which refuses uploads."
  }
}
run "no_app_firewall" {
  command = plan
  variables { app_firewall = false }
  assert {
    condition     = length(aws_wafv2_web_acl.apps) == 0 && aws_cloudfront_distribution.apps[0].web_acl_id == null
    error_message = "app_firewall = false must remove the firewall and its cost."
  }
}
run "no_app_firewall_without_routing" {
  command = plan
  variables {
    enable_control_plane_host = false
    enable_routing            = false
  }
  assert {
    condition     = length(aws_wafv2_web_acl.apps) == 0
    error_message = "Without the apps' distribution there is nothing to protect."
  }
}
run "app_rate_limit_range" {
  command = plan
  variables { app_rate_limit_per_5min = 5 }
  expect_failures = [var.app_rate_limit_per_5min]
}
run "no_test_role" {
  command = plan
  assert {
    condition     = length(aws_iam_role.database_test) + length(aws_iam_role_policy.database_test) + length(aws_iam_role_policy_attachment.database_test) == 0 && output.database_test_role_arn == null
    error_message = "A normal installation must not have the role that can read the database administrator's secret for tests."
  }
}
run "alarms_and_no_headers" {
  command = plan
  variables {
    security_alarm_topic_arn = "arn:aws:sns:us-east-1:123456789012:security"
    app_security_headers     = false
  }
  assert {
    condition     = toset(keys(aws_cloudwatch_metric_alarm.security)) == toset(["vulnerable-app", "new-administrator", "checks-overridden", "refused-sign-ins"])
    error_message = "Each security event needs its alarm."
  }
  assert {
    condition     = alltrue([for k, a in aws_cloudwatch_metric_alarm.security : a.alarm_actions == toset([var.security_alarm_topic_arn]) && a.metric_name == aws_cloudwatch_log_metric_filter.security[k].metric_transformation[0].name && a.treat_missing_data == "notBreaching"])
    error_message = "Every alarm must watch its own filter's metric and notify the topic."
  }
  assert {
    condition     = coalesce(aws_cloudfront_distribution.apps[0].default_cache_behavior[0].response_headers_policy_id, "none") == "none"
    error_message = "The headers can be turned off."
  }
}
run "topic_in_another_region" {
  command = plan
  variables {
    security_alarm_topic_arn = "arn:aws:sns:eu-west-1:123456789012:security"
  }
  expect_failures = [var.security_alarm_topic_arn]
}
run "each_app_has_its_own_role" {
  command = plan
  assert {
    condition     = length(aws_iam_role.execution) == 0 && output.execution_role_arn == "" && length(aws_iam_role_policy.project_execution_manager) == 1
    error_message = "By default there must be no shared role, and the controller must be able to create one for each app."
  }
  assert {
    condition     = [for e in local.app_role_env : split("=", e)[0]] == ["PROJECT_EXECUTION_ROLE_PREFIX", "PROJECT_EXECUTION_BOUNDARY_ARN"]
    error_message = "The controller must get the settings for separate roles only."
  }
}
# The installer applies once before the host exists. Its restricted role can't
# delete roles, so that apply must not create a shared role either.
run "no_shared_role_before_the_host" {
  command = plan
  variables {
    enable_control_plane_host = false
  }
  assert {
    condition     = length(aws_iam_role.execution) + length(aws_iam_role_policy.project_execution_manager) + length(aws_iam_policy.project_execution_boundary) == 0
    error_message = "The first apply must create neither a shared role nor the controller's permissions."
  }
}
run "one_shared_role" {
  command = plan
  variables {
    enable_project_execution_roles    = false
    platform_permissions_boundary_arn = "arn:aws:iam::123456789012:policy/CustomerPlatformBoundary"
  }
  assert {
    condition     = aws_iam_role.execution[0].permissions_boundary == var.platform_permissions_boundary_arn && length(aws_iam_role_policy.project_execution_manager) == 0
    error_message = "A shared role must carry the customer's ceiling, and the controller must not create roles."
  }
  assert {
    condition     = [for e in local.app_role_env : split("=", e)[0]] == ["AWS_EXECUTION_ROLE_ARN"]
    error_message = "The controller must get the shared role only."
  }
}
