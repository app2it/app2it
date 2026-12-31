provider "aws" {
  alias               = "edge"
  region              = "us-east-1"
  allowed_account_ids = [var.account_id]
}

variable "app_security_headers" {
  type        = bool
  default     = true
  description = "Add browser security headers to apps' responses. An app's own headers win, except X-Content-Type-Options."
}

locals {
  # AWS's managed SecurityHeadersPolicy; its ID is the same in every account.
  # It adds Strict-Transport-Security, X-Frame-Options, Referrer-Policy and
  # X-XSS-Protection where the app sends none, and always nosniff.
  security_headers_policy_id = "67f7725c-6f97-4210-82d7-5512b31e9d03"
  # App2it-managed authentication: the sign-in paths reach the control
  # plane through their own behaviors; the route function signs them.
  app_auth_routing = var.enable_routing && var.enable_control_plane_host
  app_auth_paths   = ["/_app2it/start", "/_app2it/callback", "/_app2it/logout"]
  # The viewer-request route function with the platform domain filled in.
  # Comments and indentation come out, to stay under CloudFront's limit. The
  # expression is also in pkg/router/edge_size_test.go; Go and Terraform read it alike.
  route_function_code = replace(replace(file("${path.module}/../../pkg/router/edge.js"), "/(?m)^\\s*(?://.*\\n\\s*)*/", ""), "__APP2IT_DOMAIN__", jsonencode(var.app_domain))
}

resource "aws_acm_certificate" "apps" {
  count             = var.enable_routing ? 1 : 0
  provider          = aws.edge
  domain_name       = "*.${var.app_domain}"
  validation_method = "DNS"
  tags              = local.installation_tags
  lifecycle { create_before_destroy = true }
}
resource "aws_route53_record" "certificate" {
  for_each = var.enable_routing ? { for record in aws_acm_certificate.apps[0].domain_validation_options : record.domain_name => record } : {}
  zone_id  = var.app_hosted_zone_id
  name     = each.value.resource_record_name
  type     = each.value.resource_record_type
  records  = [each.value.resource_record_value]
  ttl      = 300
  lifecycle { prevent_destroy = true }
}
resource "aws_acm_certificate_validation" "apps" {
  count                   = var.enable_routing ? 1 : 0
  provider                = aws.edge
  certificate_arn         = aws_acm_certificate.apps[0].arn
  validation_record_fqdns = [for record in aws_route53_record.certificate : record.fqdn]
}
resource "aws_cloudfront_key_value_store" "routes" {
  count   = var.enable_routing ? 1 : 0
  name    = "${local.name}-routes"
  comment = "app2it project slug to WebFunction origin"
  tags    = local.installation_tags
}
resource "aws_cloudformation_stack" "oac" {
  count    = var.enable_routing ? 1 : 0
  provider = aws.edge
  name     = "${local.name}-web-oac"
  tags     = local.installation_tags
  template_body = jsonencode({
    AWSTemplateFormatVersion = "2010-09-09"
    Resources = { OAC = { Type = "AWS::CloudFront::OriginAccessControl", Properties = {
      OriginAccessControlConfig = { Name = "${local.name}-web", OriginAccessControlOriginType = "lambda", SigningBehavior = "always-amz-auth", SigningProtocol = "sigv4" }
    } } }
    Outputs = { Id = { Value = { Ref = "OAC" } } }
  })
}
resource "aws_cloudfront_function" "route" {
  count                        = var.enable_routing ? 1 : 0
  name                         = "${local.name}-route"
  runtime                      = "cloudfront-js-2.0"
  publish                      = true
  code                         = local.route_function_code
  key_value_store_associations = [aws_cloudfront_key_value_store.routes[0].arn]
  tags                         = local.installation_tags
  lifecycle {
    # CloudFront rejects larger functions only at apply time. edge.js is
    # ASCII (pkg/router/edge_size_test.go), so characters are bytes.
    precondition {
      condition     = length(local.route_function_code) <= 10240
      error_message = "The route function is over CloudFront's 10 KB limit; shrink pkg/router/edge.js."
    }
  }
}

# Default TTL is zero; explicit app caching is capped at one second. Include Authorization,
# X-Forwarded-Host and App2it-Identity explicitly so viewer auth survives OAC and cache entries
# remain tenant- and user-scoped (the edge removes the sign-in cookie). Cookies and query
# strings reach the origin.
resource "aws_cloudfront_cache_policy" "apps" {
  count       = var.enable_routing ? 1 : 0
  name        = "${local.name}-uncached-apps"
  min_ttl     = 0
  default_ttl = 0
  max_ttl     = 1
  parameters_in_cache_key_and_forwarded_to_origin {
    enable_accept_encoding_brotli = true
    enable_accept_encoding_gzip   = true
    cookies_config { cookie_behavior = "all" }
    query_strings_config { query_string_behavior = "all" }
    headers_config {
      header_behavior = "whitelist"
      headers { items = ["Authorization", "X-Forwarded-Host", "App2it-Identity"] }
    }
  }
}
resource "aws_cloudfront_origin_request_policy" "apps" {
  count = var.enable_routing ? 1 : 0
  name  = "${local.name}-app-headers"
  cookies_config { cookie_behavior = "all" }
  query_strings_config { query_string_behavior = "all" }
  headers_config {
    header_behavior = "allExcept"
    headers { items = ["Host"] }
  }
}
resource "aws_cloudfront_distribution" "apps" {
  count           = var.enable_routing ? 1 : 0
  enabled         = true
  is_ipv6_enabled = true
  aliases         = ["*.${var.app_domain}"]
  price_class     = "PriceClass_100"
  comment         = "app2it wildcard application front door"
  web_acl_id      = one(aws_wafv2_web_acl.apps[*].arn)
  tags            = local.installation_tags
  origin {
    domain_name              = "placeholder.lambda-web.${var.region}.on.aws"
    origin_id                = "web-functions"
    origin_access_control_id = aws_cloudformation_stack.oac[0].outputs["Id"]
    custom_origin_config {
      http_port              = 80
      https_port             = 443
      origin_protocol_policy = "https-only"
      origin_ssl_protocols   = ["TLSv1.2"]
      origin_read_timeout    = 60
    }
  }
  dynamic "origin" {
    for_each = local.app_auth_routing ? [1] : []
    content {
      # Straight to the server where there is no load balancer: through the API's
      # own distribution it would see CloudFront's address, not the visitor's.
      domain_name = local.api_edge ? aws_instance.control_plane[0].private_dns : "api.${var.app_domain}"
      origin_id   = "control-plane"
      dynamic "custom_origin_config" {
        for_each = local.api_edge ? [] : [1]
        content {
          http_port              = 80
          https_port             = 443
          origin_protocol_policy = "https-only"
          origin_ssl_protocols   = ["TLSv1.2"]
          origin_read_timeout    = 30
        }
      }
      dynamic "vpc_origin_config" {
        for_each = local.api_edge ? [1] : []
        content {
          vpc_origin_id       = aws_cloudfront_vpc_origin.api["api"].id
          origin_read_timeout = 30
        }
      }
    }
  }
  dynamic "origin" {
    for_each = local.pages ? [1] : []
    content {
      # The route function selects it by this ID (pkg/router/edge.js).
      domain_name              = aws_s3_bucket.pages[0].bucket_regional_domain_name
      origin_id                = "pages"
      origin_access_control_id = aws_cloudformation_stack.pages_oac[0].outputs["Id"]
    }
  }
  default_cache_behavior {
    allowed_methods          = ["DELETE", "GET", "HEAD", "OPTIONS", "PATCH", "POST", "PUT"]
    cached_methods           = ["GET", "HEAD"]
    target_origin_id         = "web-functions"
    viewer_protocol_policy   = "redirect-to-https"
    cache_policy_id          = aws_cloudfront_cache_policy.apps[0].id
    origin_request_policy_id = aws_cloudfront_origin_request_policy.apps[0].id
    # Not on the sign-in paths: the control plane sends its own.
    response_headers_policy_id = var.app_security_headers ? local.security_headers_policy_id : null
    compress                   = true
    function_association {
      event_type   = "viewer-request"
      function_arn = aws_cloudfront_function.route[0].arn
    }
  }
  dynamic "ordered_cache_behavior" {
    for_each = local.app_auth_routing ? local.app_auth_paths : []
    content {
      path_pattern             = ordered_cache_behavior.value
      allowed_methods          = ["DELETE", "GET", "HEAD", "OPTIONS", "PATCH", "POST", "PUT"]
      cached_methods           = ["GET", "HEAD"]
      target_origin_id         = "control-plane"
      viewer_protocol_policy   = "https-only"
      cache_policy_id          = aws_cloudfront_cache_policy.apps[0].id
      origin_request_policy_id = aws_cloudfront_origin_request_policy.apps[0].id
      compress                 = true
      function_association {
        event_type   = "viewer-request"
        function_arn = aws_cloudfront_function.route[0].arn
      }
    }
  }
  restrictions {
    geo_restriction { restriction_type = "none" }
  }
  viewer_certificate {
    acm_certificate_arn      = aws_acm_certificate_validation.apps[0].certificate_arn
    ssl_support_method       = "sni-only"
    minimum_protocol_version = "TLSv1.2_2021"
  }
}
resource "aws_route53_record" "apps_ipv4" {
  count   = var.enable_routing ? 1 : 0
  zone_id = var.app_hosted_zone_id
  name    = "*.${var.app_domain}"
  type    = "A"
  alias {
    name                   = aws_cloudfront_distribution.apps[0].domain_name
    zone_id                = aws_cloudfront_distribution.apps[0].hosted_zone_id
    evaluate_target_health = false
  }
}
resource "aws_route53_record" "apps_ipv6" {
  count   = var.enable_routing ? 1 : 0
  zone_id = var.app_hosted_zone_id
  name    = "*.${var.app_domain}"
  type    = "AAAA"
  alias {
    name                   = aws_cloudfront_distribution.apps[0].domain_name
    zone_id                = aws_cloudfront_distribution.apps[0].hosted_zone_id
    evaluate_target_health = false
  }
}
