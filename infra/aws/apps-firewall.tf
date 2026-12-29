# A web firewall in front of every app: a rate limit and two of Amazon's rule
# sets. The API has its own (hosting-edge.tf). See docs/design/app-firewall.md.
variable "app_firewall" {
  type        = bool
  default     = true
  description = "Put AWS WAF in front of apps. AWS charges about $7.30 a month for it, plus $0.60 per million requests."
}
variable "app_rate_limit_per_5min" {
  type        = number
  default     = 10000
  description = "Requests from one IP address to one app within 5 minutes before the firewall answers 429. People in one office often share an address."
  validation {
    condition     = var.app_rate_limit_per_5min >= 10 && var.app_rate_limit_per_5min <= 2000000000 && floor(var.app_rate_limit_per_5min) == var.app_rate_limit_per_5min
    error_message = "app_rate_limit_per_5min must be a whole number from 10 to 2,000,000,000, AWS's limits."
  }
}

locals {
  app_firewall_on = var.app_firewall && var.enable_routing
  # In priority order. Not AWSManagedRulesCommonRuleSet: it blocks bodies over
  # 8 KB, so most uploads.
  app_firewall_rule_sets = {
    ip-reputation    = { priority = 2, name = "AWSManagedRulesAmazonIpReputationList" }
    known-bad-inputs = { priority = 3, name = "AWSManagedRulesKnownBadInputsRuleSet" }
  }
}

resource "aws_wafv2_web_acl" "apps" {
  count       = local.app_firewall_on ? 1 : 0
  provider    = aws.edge # AWS keeps firewalls for CloudFront in us-east-1
  name        = "${local.name}-apps"
  description = "In front of app2it apps"
  scope       = "CLOUDFRONT"
  tags        = local.installation_tags
  # Turning it off must first detach it from the distribution: AWS refuses to
  # delete a firewall in use, and Terraform would otherwise delete it first.
  lifecycle { create_before_destroy = true }
  default_action {
    allow {}
  }
  custom_response_body {
    key          = "too-many-requests"
    content_type = "TEXT_PLAIN"
    content      = "Too many requests from your network. Wait a few minutes, then try again."
  }
  rule {
    name     = "rate-limit"
    priority = 1
    action {
      block {
        custom_response {
          response_code            = 429
          custom_response_body_key = "too-many-requests"
        }
      }
    }
    statement {
      # Counted for each address and app, so one busy app doesn't lock an office
      # out of the others.
      rate_based_statement {
        limit                 = var.app_rate_limit_per_5min
        evaluation_window_sec = 300
        aggregate_key_type    = "CUSTOM_KEYS"
        custom_key {
          ip {}
        }
        custom_key {
          header {
            name = "host"
            text_transformation {
              priority = 0
              type     = "LOWERCASE"
            }
          }
        }
      }
    }
    visibility_config {
      cloudwatch_metrics_enabled = true
      metric_name                = "${local.name}-apps-rate-limit"
      sampled_requests_enabled   = true
    }
  }
  dynamic "rule" {
    for_each = local.app_firewall_rule_sets
    content {
      name     = rule.key
      priority = rule.value.priority
      override_action {
        none {}
      }
      statement {
        managed_rule_group_statement {
          vendor_name = "AWS"
          name        = rule.value.name
        }
      }
      visibility_config {
        cloudwatch_metrics_enabled = true
        metric_name                = "${local.name}-apps-${rule.key}"
        sampled_requests_enabled   = true
      }
    }
  }
  visibility_config {
    cloudwatch_metrics_enabled = true
    metric_name                = "${local.name}-apps"
    sampled_requests_enabled   = true
  }
}
