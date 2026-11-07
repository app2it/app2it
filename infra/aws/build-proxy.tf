# Optional appit-provided filtering proxy. Its AMI contains only the verified
# build-proxy binary and base OS; no instance profile or tenant workspaces.
variable "enable_managed_build_proxy" {
  type    = bool
  default = false
}
variable "build_proxy_ami_id" {
  type        = string
  default     = ""
  description = "Private arm64 AL2023 image prepared by scripts/prepare-build-proxy-ami.sh."
}
variable "build_proxy_instance_type" {
  type    = string
  default = "t4g.small"
}
variable "build_proxy_allowed_hosts" {
  type        = list(string)
  default     = ["registry.npmjs.org", "registry.yarnpkg.com", "repo.yarnpkg.com"]
  description = "Exact CONNECT authorities permitted on port 443; no wildcards or IP literals. Add native dependency download hosts explicitly."
  validation {
    condition = length(var.build_proxy_allowed_hosts) > 0 && alltrue([
      for host in var.build_proxy_allowed_hosts : length(host) <= 253 && can(regex("^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$", host)) && !can(cidrhost("${host}/32", 0))
    ])
    error_message = "Build proxy hosts must be explicit lowercase DNS names, without wildcard, port, URL or IP."
  }
}
variable "build_proxy_deny_cidrs" {
  type        = list(string)
  default     = []
  description = "Additional IPv4 ranges (such as peers) to deny even if publicly allocated; the VPC and special-use ranges are always denied."
  validation {
    condition     = alltrue([for cidr in var.build_proxy_deny_cidrs : can(cidrnetmask(cidr))])
    error_message = "Proxy deny CIDRs must be valid IPv4 prefixes."
  }
}
locals {
  build_proxy_address       = var.enable_managed_build_proxy ? aws_instance.build_proxy[0].private_ip : var.build_proxy_ipv4
  build_proxy_instance_tags = merge(local.installation_tags, { Name = "${local.name}-build-proxy", "app2it:purpose" = "build-proxy" })
}
resource "aws_subnet" "build_proxy" {
  count                   = var.enable_managed_build_proxy ? 1 : 0
  vpc_id                  = aws_vpc.database[0].id
  cidr_block              = cidrsubnet(var.database_vpc_cidr, 4, 5)
  availability_zone       = data.aws_availability_zones.available.names[0]
  map_public_ip_on_launch = false
  tags                    = merge(local.installation_tags, { Name = "${local.name}-build-proxy" })
  lifecycle {
    precondition {
      condition     = var.enable_ec2_builds && var.enable_databases && var.enable_database_nat && var.build_proxy_port >= 1024 && can(regex("^ami-[a-f0-9]+$", var.build_proxy_ami_id))
      error_message = "Managed proxy requires EC2 builds, the database VPC/NAT, an unprivileged port and a prepared proxy AMI."
    }
  }
}
resource "aws_route_table_association" "build_proxy" {
  count          = var.enable_managed_build_proxy ? 1 : 0
  subnet_id      = aws_subnet.build_proxy[0].id
  route_table_id = aws_route_table.private[0].id
}
resource "aws_security_group" "build_proxy" {
  count       = var.enable_managed_build_proxy ? 1 : 0
  name_prefix = "${local.name}-build-proxy-"
  description = "Filtering proxy: inbound from build guests only, outbound HTTPS"
  vpc_id      = aws_vpc.database[0].id
  tags        = local.installation_tags
}
resource "aws_vpc_security_group_ingress_rule" "proxy_builds" {
  count                        = var.enable_managed_build_proxy ? 1 : 0
  security_group_id            = aws_security_group.build_proxy[0].id
  referenced_security_group_id = aws_security_group.builds[0].id
  ip_protocol                  = "tcp"
  from_port                    = var.build_proxy_port
  to_port                      = var.build_proxy_port
  tags                         = local.installation_tags
}
resource "aws_vpc_security_group_egress_rule" "proxy_https" {
  count             = var.enable_managed_build_proxy ? 1 : 0
  security_group_id = aws_security_group.build_proxy[0].id
  ip_protocol       = "tcp"
  from_port         = 443
  to_port           = 443
  cidr_ipv4         = "0.0.0.0/0"
  tags              = local.installation_tags
}
resource "aws_instance" "build_proxy" {
  count                       = var.enable_managed_build_proxy ? 1 : 0
  ami                         = var.build_proxy_ami_id
  instance_type               = var.build_proxy_instance_type
  subnet_id                   = aws_subnet.build_proxy[0].id
  vpc_security_group_ids      = [aws_security_group.build_proxy[0].id]
  associate_public_ip_address = false
  user_data_replace_on_change = true
  user_data = templatefile("${path.module}/templates/build-proxy.sh.tftpl", {
    port   = var.build_proxy_port
    hosts  = join(",", var.build_proxy_allowed_hosts)
    denied = join(",", concat([var.database_vpc_cidr], var.build_proxy_deny_cidrs))
  })
  metadata_options {
    # Cloud-init reads only public proxy policy from userdata. No role is
    # attached; unlike build guests, this trusted service never runs tenant code.
    http_endpoint               = "enabled"
    http_tokens                 = "required"
    http_put_response_hop_limit = 1
    http_protocol_ipv6          = "disabled"
    instance_metadata_tags      = "disabled"
  }
  root_block_device {
    volume_size           = 8
    volume_type           = "gp3"
    encrypted             = true
    delete_on_termination = true
  }
  # Launch-time volume tags: root_block_device tags are added after launch,
  # so RunInstances would carry no purpose tag (AWS acceptance, D57).
  volume_tags = local.build_proxy_instance_tags
  tags        = local.build_proxy_instance_tags
  depends_on  = [aws_route_table_association.build_proxy]
}
output "build_proxy_instance_id" { value = var.enable_managed_build_proxy ? aws_instance.build_proxy[0].id : null }
