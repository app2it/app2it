# Alarms on the exported audit log, for the events an administrator should hear
# about soon. app2it sends no messages itself: CloudWatch notifies an SNS topic
# the customer already has.
variable "security_alarm_topic_arn" {
  type        = string
  default     = ""
  description = "SNS topic in this account and Region that hears about security events (vulnerable apps, new administrators, overridden checks, refused sign-ins). Empty: no alarms."
  validation {
    condition     = var.security_alarm_topic_arn == "" || can(regex("^arn:aws:sns:${var.region}:${var.account_id}:[A-Za-z0-9_-]{1,256}$", var.security_alarm_topic_arn))
    error_message = "Use the ARN of a standard SNS topic in this installation's account and Region."
  }
}

locals {
  security_alarms = var.enable_control_plane_host && var.security_alarm_topic_arn != "" ? {
    vulnerable-app = {
      pattern   = "{ $.action = \"app.vulnerable\" }"
      threshold = 1
      period    = 300
      text      = "The daily check found a serious problem in a live app's packages. See: app2it admin apps --attention"
    }
    new-administrator = {
      pattern   = "{ ($.action = \"user.create\") && ($.detail.admin = \"true\") }"
      threshold = 1
      period    = 300
      text      = "Someone created a platform administrator. See: app2it admin audit"
    }
    checks-overridden = {
      pattern   = "{ $.action = \"deploy.checks_overridden\" }"
      threshold = 1
      period    = 300
      text      = "An administrator ran a deployment past its checks. See: app2it admin audit"
    }
    refused-sign-ins = {
      pattern   = "{ $.action = \"user.signin.refused\" }"
      threshold = 5
      period    = 3600
      text      = "app2it refused at least 5 sign-ins within an hour. See: app2it admin audit"
    }
  } : {}
}

resource "aws_cloudwatch_log_metric_filter" "security" {
  for_each       = local.security_alarms
  name           = "${local.name}-security-${each.key}"
  log_group_name = aws_cloudwatch_log_group.audit[0].name
  pattern        = each.value.pattern
  metric_transformation {
    name      = each.key
    namespace = "app2it/${local.name}"
    value     = "1"
  }
}

resource "aws_cloudwatch_metric_alarm" "security" {
  for_each            = local.security_alarms
  alarm_name          = "${local.name}-security-${each.key}"
  alarm_description   = each.value.text
  namespace           = aws_cloudwatch_log_metric_filter.security[each.key].metric_transformation[0].namespace
  metric_name         = aws_cloudwatch_log_metric_filter.security[each.key].metric_transformation[0].name
  statistic           = "Sum"
  period              = each.value.period
  evaluation_periods  = 1
  threshold           = each.value.threshold
  comparison_operator = "GreaterThanOrEqualToThreshold"
  treat_missing_data  = "notBreaching"
  alarm_actions       = [var.security_alarm_topic_arn]
  tags                = local.installation_tags
}
