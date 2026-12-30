# The public HTTPS entry point without a load balancer, for small
# installations: CloudFront reaches the private server over a VPC origin. See
# docs/design/small-installation.md. The load balancer is in hosting-edge.tf.
variable "api_entry" {
  type        = string
  default     = "load-balancer"
  description = "How the internet reaches the API, console and Git: load-balancer (about $24 a month) or cloudfront (no fixed cost)."
  validation {
    condition     = contains(["load-balancer", "cloudfront"], var.api_entry)
    error_message = "api_entry must be load-balancer or cloudfront."
  }
}
variable "api_firewall" {
  type        = bool
  default     = null
  description = "Put AWS WAF in front of the API: api_rate_limit_per_5min and Amazon's IP reputation list, for about $7 a month. Unset means on for load-balancer and off for cloudfront."
}

locals {
  api_lb          = var.enable_control_plane_host && var.api_entry == "load-balancer"
  api_edge        = var.enable_control_plane_host && var.api_entry == "cloudfront"
  api_firewall_on = coalesce(var.api_firewall, var.api_entry == "load-balancer")
  api_origins     = { api = 4000, git = 8080 }
  # Everything else gets a 404 at the edge, as from the load balancer.
  api_edge_paths = {
    api = ["/api/*", "/healthz", "/readyz", "/auth/*", "/scim/*", "/webhooks/github", "/console", "/console/*",
    "/_app2it/*", "/.well-known/app2it/*", "/internal/logs"]
    git = ["/git/*"]
  }
  # AWS's managed CachingDisabled and AllViewer policies; their IDs are the same
  # in every account.
  caching_disabled_policy_id = "4135ea2d-6df8-44a3-9df3-4b5a84be39ad"
  all_viewer_policy_id       = "216adef6-5c7f-47e4-b989-5492eafa07d3"
}

# AWS takes several minutes to create, change or delete one.
resource "aws_cloudfront_vpc_origin" "api" {
  for_each = local.api_edge ? local.api_origins : {}
  tags     = local.installation_tags
  vpc_origin_endpoint_config {
    name                   = "${local.name}-${each.key}"
    arn                    = aws_instance.control_plane[0].arn
    http_port              = each.value
    https_port             = 443
    origin_protocol_policy = "http-only" # inside the private network, as from the load balancer
    origin_ssl_protocols {
      items    = ["TLSv1.2"]
      quantity = 1
    }
  }
}
# CloudFront creates this group with the network's first VPC origin. Its
# address list can't be used instead: it counts as too many rules for two ports.
data "aws_security_group" "cloudfront" {
  count      = local.api_edge ? 1 : 0
  name       = "CloudFront-VPCOrigins-Service-SG"
  vpc_id     = aws_vpc.database[0].id
  depends_on = [aws_cloudfront_vpc_origin.api]
}
resource "aws_vpc_security_group_ingress_rule" "cloudfront" {
  for_each                     = local.api_edge ? local.api_origins : {}
  security_group_id            = aws_security_group.control_plane[0].id
  referenced_security_group_id = data.aws_security_group.cloudfront[0].id
  ip_protocol                  = "tcp"
  from_port                    = each.value
  to_port                      = each.value
  tags                         = local.installation_tags
}
resource "aws_cloudfront_function" "api_not_found" {
  count   = local.api_edge ? 1 : 0
  name    = "${local.name}-api-not-found"
  runtime = "cloudfront-js-2.0"
  publish = true
  code    = <<-JS
    function handler() {
      return { statusCode: 404, statusDescription: 'Not Found', headers: { 'content-type': { value: 'text/plain' } }, body: 'Not found' };
    }
  JS
  tags    = local.installation_tags
}
resource "aws_cloudfront_distribution" "api" {
  count       = local.api_edge ? 1 : 0
  enabled     = true
  aliases     = ["api.${var.app_domain}"]
  price_class = "PriceClass_100"
  comment     = "app2it API, console and Git"
  web_acl_id  = one(aws_wafv2_web_acl.api_edge[*].arn)
  tags        = local.installation_tags
  dynamic "origin" {
    for_each = aws_cloudfront_vpc_origin.api
    content {
      domain_name = aws_instance.control_plane[0].private_dns
      origin_id   = origin.key
      vpc_origin_config {
        vpc_origin_id            = origin.value.id
        origin_read_timeout      = 120 # as the load balancer's idle timeout, and AWS's limit
        origin_keepalive_timeout = 60
      }
    }
  }
  default_cache_behavior {
    allowed_methods        = ["GET", "HEAD"]
    cached_methods         = ["GET", "HEAD"]
    target_origin_id       = "api" # never reached: the function answers
    viewer_protocol_policy = "redirect-to-https"
    cache_policy_id        = local.caching_disabled_policy_id
    function_association {
      event_type   = "viewer-request"
      function_arn = aws_cloudfront_function.api_not_found[0].arn
    }
  }
  dynamic "ordered_cache_behavior" {
    for_each = flatten([for origin, paths in local.api_edge_paths : [for path in paths : { origin = origin, path = path }]])
    content {
      path_pattern             = ordered_cache_behavior.value.path
      target_origin_id         = ordered_cache_behavior.value.origin
      allowed_methods          = ["DELETE", "GET", "HEAD", "OPTIONS", "PATCH", "POST", "PUT"]
      cached_methods           = ["GET", "HEAD"]
      viewer_protocol_policy   = "redirect-to-https"
      cache_policy_id          = local.caching_disabled_policy_id
      origin_request_policy_id = local.all_viewer_policy_id
    }
  }
  restrictions {
    geo_restriction { restriction_type = "none" }
  }
  # The apps' wildcard certificate covers api.<app domain>, and CloudFront
  # prefers this exact name to the apps' wildcard.
  viewer_certificate {
    acm_certificate_arn      = one(aws_acm_certificate_validation.apps[*].certificate_arn)
    ssl_support_method       = "sni-only"
    minimum_protocol_version = "TLSv1.2_2021"
  }
  lifecycle {
    precondition {
      condition     = var.enable_routing
      error_message = "api_entry = \"cloudfront\" needs enable_routing, whose certificate it uses."
    }
  }
}

# The same rules as on the load balancer (hosting-edge.tf).
resource "aws_wafv2_web_acl" "api_edge" {
  count    = local.api_edge && local.api_firewall_on ? 1 : 0
  provider = aws.edge # AWS keeps firewalls for CloudFront in us-east-1
  name     = "${local.name}-api"
  scope    = "CLOUDFRONT"
  tags     = local.installation_tags
  # Turning it off must first detach it, as for the apps' firewall.
  lifecycle { create_before_destroy = true }
  default_action {
    allow {}
  }
  rule {
    name     = "rate-limit-per-ip"
    priority = 1
    action {
      block {}
    }
    statement {
      rate_based_statement {
        limit                 = var.api_rate_limit_per_5min
        aggregate_key_type    = "IP"
        evaluation_window_sec = 300
      }
    }
    visibility_config {
      cloudwatch_metrics_enabled = true
      metric_name                = "${local.name}-api-rate-limit"
      sampled_requests_enabled   = true
    }
  }
  rule {
    name     = "aws-ip-reputation"
    priority = 2
    override_action {
      none {}
    }
    statement {
      managed_rule_group_statement {
        vendor_name = "AWS"
        name        = "AWSManagedRulesAmazonIpReputationList"
      }
    }
    visibility_config {
      cloudwatch_metrics_enabled = true
      metric_name                = "${local.name}-api-ip-reputation"
      sampled_requests_enabled   = true
    }
  }
  visibility_config {
    cloudwatch_metrics_enabled = true
    metric_name                = "${local.name}-api"
    sampled_requests_enabled   = true
  }
}
