# Outbound internet for the private subnets: a NAT gateway by default, or for a
# small installation a NAT instance, which costs about $7 a month instead of
# about $37. The instance is a single point of failure with no automatic
# recovery: if it stops, the control-plane host, builds and VPC-connected apps
# lose outbound access until it is back.
variable "database_nat_instance_type" {
  type        = string
  default     = ""
  description = "Empty for a NAT gateway; an arm64 instance type such as t4g.nano for a NAT instance. Add a matching nat profile to the installer's compute_profiles first."
  validation {
    condition     = var.database_nat_instance_type == "" || can(regex("^[a-z][a-z0-9-]*g[a-z]*\\.[a-z0-9]+$", var.database_nat_instance_type))
    error_message = "Use an arm64 (Graviton) instance type such as t4g.nano, or leave it empty for a NAT gateway."
  }
}

locals {
  nat_gateway  = var.enable_databases && var.enable_database_nat && var.database_nat_instance_type == ""
  nat_instance = var.enable_databases && var.enable_database_nat && var.database_nat_instance_type != ""
  # The NAT instance runs the same reviewed AL2023 image as the host.
  nat_ami           = var.control_plane_ami_id != "" ? var.control_plane_ami_id : one(data.aws_ssm_parameter.nat_ami[*].value)
  nat_instance_tags = merge(local.installation_tags, { Name = "${local.name}-nat", "app2it:purpose" = "nat" })
}

data "aws_ssm_parameter" "nat_ami" {
  count = local.nat_instance && var.control_plane_ami_id == "" ? 1 : 0
  name  = "/aws/service/ami-amazon-linux-latest/al2023-ami-kernel-default-arm64"
}

# Forwarded traffic may come only from inside the VPC; nothing else reaches it.
resource "aws_security_group" "nat" {
  count       = local.nat_instance ? 1 : 0
  name_prefix = "${local.name}-nat-"
  description = "NAT instance: forwards outbound traffic from the VPC"
  vpc_id      = aws_vpc.database[0].id
  tags        = local.installation_tags
}
resource "aws_vpc_security_group_ingress_rule" "nat_vpc" {
  count             = local.nat_instance ? 1 : 0
  security_group_id = aws_security_group.nat[0].id
  cidr_ipv4         = var.database_vpc_cidr
  ip_protocol       = "-1"
  tags              = local.installation_tags
}
resource "aws_vpc_security_group_egress_rule" "nat_out" {
  count             = local.nat_instance ? 1 : 0
  security_group_id = aws_security_group.nat[0].id
  cidr_ipv4         = "0.0.0.0/0"
  ip_protocol       = "-1"
  tags              = local.installation_tags
}

resource "aws_instance" "nat" {
  count                       = local.nat_instance ? 1 : 0
  ami                         = local.nat_ami
  instance_type               = var.database_nat_instance_type
  subnet_id                   = aws_subnet.public[0].id
  vpc_security_group_ids      = [aws_security_group.nat[0].id]
  associate_public_ip_address = true
  source_dest_check           = false
  user_data_replace_on_change = true
  user_data = templatefile("${path.module}/templates/nat-instance.sh.tftpl", {
    vpc_cidr = var.database_vpc_cidr
  })
  metadata_options {
    # No role is attached, so the metadata service holds no credentials.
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
  volume_tags = local.nat_instance_tags
  tags        = local.nat_instance_tags
  lifecycle {
    # A newer image in the SSM default must not replace a working NAT.
    ignore_changes = [ami]
  }
  depends_on = [aws_route_table_association.public]
}
output "nat_instance_id" { value = local.nat_instance ? aws_instance.nat[0].id : null }
