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
