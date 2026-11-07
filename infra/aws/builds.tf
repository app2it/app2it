# Opt-in disposable build instances. No change to existing installations until
# a baked AMI and either the managed or an external proxy are configured.
variable "enable_ec2_builds" {
  type    = bool
  default = false
}
variable "build_ami_id" {
  type        = string
  default     = ""
  description = "Pinned arm64 AL2023 AMI containing Node 24 and appit-build-agent; see docs/operators/builds.md."
}
variable "build_instance_type" {
  type    = string
  default = "m7g.large"
}
variable "build_disk_gib" {
  type    = number
  default = 24
  validation {
    condition     = var.build_disk_gib >= 16 && var.build_disk_gib <= 100 && floor(var.build_disk_gib) == var.build_disk_gib
    error_message = "Build disks must be 16–100 whole GiB."
  }
}
variable "build_proxy_ipv4" {
  type        = string
  default     = ""
  description = "Private IPv4 of the operator's filtering HTTP CONNECT proxy. No direct Internet egress is granted."
}
variable "build_proxy_port" {
  type    = number
  default = 3128
  validation {
    condition     = var.build_proxy_port >= 1 && var.build_proxy_port <= 65535 && floor(var.build_proxy_port) == var.build_proxy_port
    error_message = "Invalid build proxy port."
  }
}

resource "aws_subnet" "builds" {
  count                           = var.enable_ec2_builds ? 1 : 0
  vpc_id                          = aws_vpc.database[0].id
  cidr_block                      = cidrsubnet(var.database_vpc_cidr, 4, 4)
  availability_zone               = data.aws_availability_zones.available.names[0]
  map_public_ip_on_launch         = false
  assign_ipv6_address_on_creation = false
  tags                            = merge(local.installation_tags, { Name = "${local.name}-builds" })
  lifecycle {
    precondition {
      condition     = var.enable_control_plane_host && var.enable_databases && can(regex("^ami-[a-f0-9]+$", var.build_ami_id))
      error_message = "EC2 builds require hosting, the database VPC and a pinned build AMI."
    }
    precondition {
      condition     = var.enable_managed_build_proxy || can(cidrhost("${var.build_proxy_ipv4}/32", 0)) && (startswith(var.build_proxy_ipv4, "10.") || startswith(var.build_proxy_ipv4, "192.168.") || can(regex("^172\\.(1[6-9]|2[0-9]|3[01])\\.", var.build_proxy_ipv4)))
      error_message = "Supply a private IPv4 filtering proxy; see docs/operators/builds.md."
    }
  }
}
resource "aws_route_table" "builds" {
  count  = var.enable_ec2_builds ? 1 : 0
  vpc_id = aws_vpc.database[0].id
  route  = []
  # Local VPC routes only: proxy must be reachable inside this VPC.
  tags = local.installation_tags
}
resource "aws_route_table_association" "builds" {
  count          = var.enable_ec2_builds ? 1 : 0
  subnet_id      = aws_subnet.builds[0].id
  route_table_id = aws_route_table.builds[0].id
}
resource "aws_security_group" "builds" {
  count       = var.enable_ec2_builds ? 1 : 0
  name_prefix = "${local.name}-builds-"
  description = "Disposable builds: SSH from controller, outbound only to filtering proxy"
  vpc_id      = aws_vpc.database[0].id
  tags        = local.installation_tags
}
resource "aws_vpc_security_group_ingress_rule" "build_ssh" {
  count                        = var.enable_ec2_builds ? 1 : 0
  security_group_id            = aws_security_group.builds[0].id
  referenced_security_group_id = aws_security_group.control_plane[0].id
  ip_protocol                  = "tcp"
  from_port                    = 22
  to_port                      = 22
  tags                         = local.installation_tags
}
resource "aws_vpc_security_group_egress_rule" "build_proxy" {
  count             = var.enable_ec2_builds ? 1 : 0
  security_group_id = aws_security_group.builds[0].id
  cidr_ipv4         = "${local.build_proxy_address}/32"
  ip_protocol       = "tcp"
  from_port         = var.build_proxy_port
  to_port           = var.build_proxy_port
  tags              = local.installation_tags
}

locals {
  build_ec2_arn = "arn:${local.partition}:ec2:${var.region}:${local.account_id}"
}
resource "aws_iam_role_policy" "builds" {
  count = var.enable_ec2_builds ? 1 : 0
  name  = "disposable-builds"
  role  = aws_iam_role.control_plane_host[0].id
  policy = jsonencode({ Version = "2012-10-17", Statement = [
    { Sid = "ReadLifecycle", Effect = "Allow", Action = ["ec2:DescribeInstances"], Resource = "*", Condition = { StringEquals = { "aws:RequestedRegion" = var.region } } },
    { Sid = "PinnedInputs", Effect = "Allow", Action = ["ec2:RunInstances"], Resource = [
      "arn:${local.partition}:ec2:${var.region}::image/${var.build_ami_id}",
      "${local.build_ec2_arn}:subnet/${aws_subnet.builds[0].id}",
      "${local.build_ec2_arn}:security-group/${aws_security_group.builds[0].id}"
    ] },
    { Sid = "PrivateNetwork", Effect = "Allow", Action = ["ec2:RunInstances"], Resource = "${local.build_ec2_arn}:network-interface/*", Condition = {
      Bool      = { "ec2:AssociatePublicIpAddress" = "false" }
      ArnEquals = { "ec2:Subnet" = "${local.build_ec2_arn}:subnet/${aws_subnet.builds[0].id}" }
    } },
    { Sid = "BoundedEncryptedDisk", Effect = "Allow", Action = ["ec2:RunInstances"], Resource = "${local.build_ec2_arn}:volume/*", Condition = {
      Bool                  = { "ec2:Encrypted" = "true" }
      NumericLessThanEquals = { "ec2:VolumeSize" = var.build_disk_gib }
      StringEquals          = { "aws:RequestTag/app2it:installation" = local.name, "aws:RequestTag/app2it:purpose" = "build", "ec2:VolumeType" = "gp3" }
    } },
    { Sid = "TaggedBuilds", Effect = "Allow", Action = ["ec2:RunInstances"], Resource = "${local.build_ec2_arn}:instance/*", Condition = {
      StringEquals = { "aws:RequestTag/app2it:installation" = local.name, "aws:RequestTag/app2it:purpose" = "build", "ec2:InstanceType" = var.build_instance_type, "ec2:MetadataHttpTokens" = "required", "ec2:MetadataHttpEndpoint" = "enabled" }
      Null         = { "ec2:InstanceProfile" = "true", "aws:RequestTag/app2it:attempt" = "false", "aws:RequestTag/app2it:expires" = "false", "aws:RequestTag/app2it:project" = "false", "aws:RequestTag/app2it:deployment" = "false" }
    } },
    { Sid = "TagAtLaunchOnly", Effect = "Allow", Action = ["ec2:CreateTags"], Resource = ["${local.build_ec2_arn}:instance/*", "${local.build_ec2_arn}:volume/*", "${local.build_ec2_arn}:network-interface/*"], Condition = {
      StringEquals = { "ec2:CreateAction" = "RunInstances", "aws:RequestTag/app2it:installation" = local.name, "aws:RequestTag/app2it:purpose" = "build" }
    } },
    { Sid = "DisableMetadata", Effect = "Allow", Action = ["ec2:ModifyInstanceMetadataOptions"], Resource = "${local.build_ec2_arn}:instance/*", Condition = {
      # ec2:MetadataHttpEndpoint is the current state (enabled); the requested
      # value is ec2:Attribute/HttpEndpoint (AWS acceptance, D57).
      StringEquals = { "ec2:ResourceTag/app2it:installation" = local.name, "ec2:ResourceTag/app2it:purpose" = "build", "ec2:Attribute/HttpEndpoint" = "disabled" }
    } },
    { Sid = "TerminateBuildsOnly", Effect = "Allow", Action = ["ec2:TerminateInstances"], Resource = "${local.build_ec2_arn}:instance/*", Condition = {
      StringEquals = { "ec2:ResourceTag/app2it:installation" = local.name, "ec2:ResourceTag/app2it:purpose" = "build" }
    } },
    { Sid = "NeverPassBuildRole", Effect = "Deny", Action = ["iam:PassRole"], Resource = "*", Condition = { StringEquals = { "iam:PassedToService" = "ec2.amazonaws.com" } } }
  ] })
}
