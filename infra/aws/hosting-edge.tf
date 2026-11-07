# Public HTTPS entry point; private daemons receive only allowlisted paths.
resource "aws_subnet" "hosting_public" {
  count             = var.enable_control_plane_host ? 1 : 0
  vpc_id            = aws_vpc.database[0].id
  cidr_block        = cidrsubnet(var.database_vpc_cidr, 4, 9)
  availability_zone = data.aws_availability_zones.available.names[1]
  tags              = local.installation_tags
}
resource "aws_route_table_association" "hosting_public" {
  count          = var.enable_control_plane_host ? 1 : 0
  subnet_id      = aws_subnet.hosting_public[0].id
  route_table_id = aws_route_table.public[0].id
}
resource "aws_security_group" "hosting_edge" {
  count       = var.enable_control_plane_host ? 1 : 0
  name_prefix = "${local.name}-hosting-edge-"
  vpc_id      = aws_vpc.database[0].id
  tags        = local.installation_tags
}
resource "aws_vpc_security_group_ingress_rule" "hosting_https" {
  count             = var.enable_control_plane_host ? 1 : 0
  security_group_id = aws_security_group.hosting_edge[0].id
  cidr_ipv4         = "0.0.0.0/0"
  ip_protocol       = "tcp"
  from_port         = 443
  to_port           = 443
  tags              = local.installation_tags
}
resource "aws_vpc_security_group_ingress_rule" "hosting_http" {
  count             = var.enable_control_plane_host ? 1 : 0
  security_group_id = aws_security_group.hosting_edge[0].id
  cidr_ipv4         = "0.0.0.0/0"
  ip_protocol       = "tcp"
  from_port         = 80
  to_port           = 80
  tags              = local.installation_tags
}
resource "aws_vpc_security_group_egress_rule" "hosting_targets" {
  for_each                     = var.enable_control_plane_host ? toset(["4000", "8080"]) : toset([])
  security_group_id            = aws_security_group.hosting_edge[0].id
  referenced_security_group_id = aws_security_group.control_plane[0].id
  ip_protocol                  = "tcp"
  from_port                    = tonumber(each.value)
  to_port                      = tonumber(each.value)
  tags                         = local.installation_tags
}
resource "aws_vpc_security_group_ingress_rule" "hosting_targets" {
  for_each                     = var.enable_control_plane_host ? toset(["4000", "8080"]) : toset([])
  security_group_id            = aws_security_group.control_plane[0].id
  referenced_security_group_id = aws_security_group.hosting_edge[0].id
  ip_protocol                  = "tcp"
  from_port                    = tonumber(each.value)
  to_port                      = tonumber(each.value)
  tags                         = local.installation_tags
}
resource "aws_acm_certificate" "hosting" {
  count             = var.enable_control_plane_host ? 1 : 0
  domain_name       = "api.${var.app_domain}"
  validation_method = "DNS"
  tags              = local.installation_tags
  lifecycle { create_before_destroy = true }
}
resource "aws_route53_record" "hosting_certificate" {
  for_each = var.enable_control_plane_host ? { for record in aws_acm_certificate.hosting[0].domain_validation_options : record.domain_name => record } : {}
  zone_id  = var.app_hosted_zone_id
  name     = each.value.resource_record_name
  type     = each.value.resource_record_type
  records  = [each.value.resource_record_value]
  ttl      = 60
}
resource "aws_acm_certificate_validation" "hosting" {
  count                   = var.enable_control_plane_host ? 1 : 0
  certificate_arn         = aws_acm_certificate.hosting[0].arn
  validation_record_fqdns = [for record in aws_route53_record.hosting_certificate : record.fqdn]
}
resource "aws_lb" "hosting" {
  count              = var.enable_control_plane_host ? 1 : 0
  name               = "${local.name}-api"
  internal           = false
  load_balancer_type = "application"
  subnets            = [aws_subnet.public[0].id, aws_subnet.hosting_public[0].id]
  security_groups    = [aws_security_group.hosting_edge[0].id]
  idle_timeout       = 120
  # Reject requests with malformed header names rather than forwarding them.
  drop_invalid_header_fields = true
  tags                       = local.installation_tags
}
resource "aws_lb_target_group" "hosting" {
  for_each = var.enable_control_plane_host ? { api = 4000, git = 8080 } : {}
  name     = "${local.name}-${each.key}"
  vpc_id   = aws_vpc.database[0].id
  port     = each.value
  protocol = "HTTP"
  health_check { path = "/healthz" }
  tags = local.installation_tags
}
resource "aws_lb_target_group_attachment" "hosting" {
  for_each         = var.enable_control_plane_host ? toset(["api", "git"]) : toset([])
  target_group_arn = aws_lb_target_group.hosting[each.value].arn
  target_id        = aws_instance.control_plane[0].id
}
resource "aws_lb_listener" "hosting_http" {
  count             = var.enable_control_plane_host ? 1 : 0
  load_balancer_arn = aws_lb.hosting[0].arn
  port              = 80
  protocol          = "HTTP"
  default_action {
    type = "redirect"
    redirect {
      port        = "443"
      protocol    = "HTTPS"
      status_code = "HTTP_301"
    }
  }
  tags = local.installation_tags
}
resource "aws_lb_listener" "hosting_https" {
  count             = var.enable_control_plane_host ? 1 : 0
  load_balancer_arn = aws_lb.hosting[0].arn
  port              = 443
  protocol          = "HTTPS"
  ssl_policy        = "ELBSecurityPolicy-TLS13-1-2-2021-06"
  certificate_arn   = aws_acm_certificate_validation.hosting[0].certificate_arn
  default_action {
    type = "fixed-response"
    fixed_response {
      content_type = "text/plain"
      message_body = "Not found"
      status_code  = "404"
    }
  }
  tags = local.installation_tags
}
resource "aws_lb_listener_rule" "hosting_api" {
  count        = var.enable_control_plane_host ? 1 : 0
  listener_arn = aws_lb_listener.hosting_https[0].arn
  priority     = 10
  tags         = local.installation_tags
  action {
    type             = "forward"
    target_group_arn = aws_lb_target_group.hosting["api"].arn
  }
  condition {
    # /auth/* is single sign-on and /scim/* identity-provider provisioning
    # (DECISIONS.md D33); /webhooks/github receives signed GitHub deliveries
    # (D59). An ALB condition takes at most five patterns.
    path_pattern { values = ["/api/*", "/healthz", "/auth/*", "/scim/*", "/webhooks/github"] }
  }
}
# /readyz lets outside monitors see platform health (DECISIONS.md D90). It has
# its own rule because hosting_api already uses an ALB condition's five
# patterns. The target group health check stays on /healthz.
resource "aws_lb_listener_rule" "hosting_readyz" {
  count        = var.enable_control_plane_host ? 1 : 0
  listener_arn = aws_lb_listener.hosting_https[0].arn
  priority     = 11
  tags         = local.installation_tags
  action {
    type             = "forward"
    target_group_arn = aws_lb_target_group.hosting["api"].arn
  }
  condition {
    path_pattern { values = ["/readyz"] }
  }
}
# Keep the console separate: the API condition already uses five patterns.
resource "aws_lb_listener_rule" "hosting_console" {
  count        = var.enable_control_plane_host ? 1 : 0
  listener_arn = aws_lb_listener.hosting_https[0].arn
  priority     = 15
  tags         = local.installation_tags
  action {
    type             = "forward"
    target_group_arn = aws_lb_target_group.hosting["api"].arn
  }
  condition {
    path_pattern { values = ["/console", "/console/*"] }
  }
}
# Appit-managed authentication (D86): sign-in on app hosts, which CloudFront
# forwards with a signed X-App2it-Edge header, and the token-signing keys.
resource "aws_lb_listener_rule" "hosting_app_auth" {
  count        = local.app_auth_routing ? 1 : 0
  listener_arn = aws_lb_listener.hosting_https[0].arn
  priority     = 12
  tags         = local.installation_tags
  action {
    type             = "forward"
    target_group_arn = aws_lb_target_group.hosting["api"].arn
  }
  condition {
    path_pattern { values = ["/_app2it/*", "/.well-known/app2it/*", "/_appit/*", "/.well-known/appit/*"] }
  }
}
resource "aws_lb_listener_rule" "hosting_git" {
  count        = var.enable_control_plane_host ? 1 : 0
  listener_arn = aws_lb_listener.hosting_https[0].arn
  priority     = 20
  tags         = local.installation_tags
  action {
    type             = "forward"
    target_group_arn = aws_lb_target_group.hosting["git"].arn
  }
  condition {
    path_pattern { values = ["/git/*"] }
  }
}
resource "aws_lb_listener_rule" "hosting_ingest" {
  count        = var.enable_control_plane_host ? 1 : 0
  listener_arn = aws_lb_listener.hosting_https[0].arn
  priority     = 30
  tags         = local.installation_tags
  action {
    type             = "forward"
    target_group_arn = aws_lb_target_group.hosting["api"].arn
  }
  condition {
    path_pattern { values = ["/internal/logs"] }
  }
  condition {
    http_request_method { values = ["POST"] }
  }
}
resource "aws_route53_record" "hosting" {
  count   = var.enable_control_plane_host ? 1 : 0
  zone_id = var.app_hosted_zone_id
  name    = "api.${var.app_domain}"
  type    = "A"
  alias {
    name                   = aws_lb.hosting[0].dns_name
    zone_id                = aws_lb.hosting[0].zone_id
    evaluate_target_health = false
  }
}
output "control_plane_public_url" { value = var.enable_control_plane_host ? "https://api.${var.app_domain}" : null }

# Edge abuse controls (security review S9). Body-inspecting managed rule sets
# are deliberately absent: their size and pattern rules block Git packfiles.
variable "api_rate_limit_per_5min" {
  type        = number
  default     = 2000
  description = "Requests per client IP per 5 minutes before the WAF blocks it."
}
resource "aws_wafv2_web_acl" "hosting" {
  count = var.enable_control_plane_host ? 1 : 0
  name  = "${local.name}-api"
  scope = "REGIONAL"
  tags  = local.installation_tags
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
resource "aws_wafv2_web_acl_association" "hosting" {
  count        = var.enable_control_plane_host ? 1 : 0
  resource_arn = aws_lb.hosting[0].arn
  web_acl_arn  = aws_wafv2_web_acl.hosting[0].arn
}
