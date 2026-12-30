# Optional private host for the control plane and container build worker.
# Application bootstrap, ALB TLS/routing and repository recovery are separate
# preparation gates; do not enable this before reviewing the hosting design.
variable "enable_control_plane_host" {
  type    = bool
  default = false
}
variable "control_plane_instance_type" {
  type        = string
  default     = "m7g.large"
  description = "arm64 host. The default's 8 GiB supports one 4 GiB build plus daemons; a small installation can use t4g.medium (4 GiB) with build_memory = \"2G\"."
}
variable "control_plane_disk_gib" {
  type        = number
  default     = 100
  description = "The server's disk, which holds the Git repositories. It can grow later but never shrink."
  validation {
    condition     = var.control_plane_disk_gib >= 30 && var.control_plane_disk_gib <= 16384 && floor(var.control_plane_disk_gib) == var.control_plane_disk_gib
    error_message = "control_plane_disk_gib must be a whole number from 30 to 16384."
  }
}
variable "build_memory" {
  type        = string
  default     = "4G"
  description = "Memory limit of one build container on the host (BUILD_MEMORY), such as 4G or 1536M. Leave about 2 GiB of the host for the daemons."
  validation {
    condition     = can(regex("^[1-9][0-9]*[MG]$", var.build_memory))
    error_message = "Use a whole number of megabytes or gigabytes, such as 2G or 1536M."
  }
}
variable "control_plane_ami_id" {
  type        = string
  default     = ""
  description = "Reviewed arm64 AL2023 AMI for restricted installer launches. Empty retains the public SSM lookup; pin an ID matching the installer policy before applying."
  validation {
    condition     = var.control_plane_ami_id == "" || can(regex("^ami-([a-f0-9]{8}|[a-f0-9]{17})$", var.control_plane_ami_id))
    error_message = "Controller AMI must be a concrete EC2 image ID or empty for the SSM default."
  }
}
variable "control_plane_release_digest" {
  type        = string
  default     = ""
  description = "SHA-256 of the control-plane release uploaded by scripts/upload-control-plane-release.sh."
}
variable "control_plane_installer_digest" {
  type        = string
  default     = ""
  description = "SHA-256 of scripts/install-control-plane.sh as uploaded alongside the release."
}
locals {
  control_plane_instance_tags = merge(local.installation_tags, { Name = "${local.name}-control-plane", "app2it:purpose" = "control-plane" })
  # Bootstrap runs only on first boot, so later digest changes are ignored by
  # the instance; upgrade a running host through SSM (aws-control-plane.md).
  control_plane_bootstrap = var.enable_control_plane_host ? templatefile("${path.module}/templates/control-plane-bootstrap.sh.tftpl", {
    bucket           = aws_s3_bucket.artifacts.bucket
    region           = var.region
    release_digest   = var.control_plane_release_digest
    installer_digest = var.control_plane_installer_digest
    config_secret    = aws_secretsmanager_secret.control_plane_config[0].arn
  }) : ""
}
data "aws_ssm_parameter" "control_plane_ami" {
  count = var.enable_control_plane_host && var.control_plane_ami_id == "" ? 1 : 0
  name  = "/aws/service/ami-amazon-linux-latest/al2023-ami-kernel-default-arm64"
}
resource "aws_iam_role" "control_plane_host" {
  permissions_boundary = var.platform_permissions_boundary_arn != "" ? var.platform_permissions_boundary_arn : null
  count                = var.enable_control_plane_host ? 1 : 0
  name                 = "${local.name}-control-plane-host"
  assume_role_policy   = jsonencode({ Version = "2012-10-17", Statement = [{ Effect = "Allow", Principal = { Service = "ec2.amazonaws.com" }, Action = "sts:AssumeRole" }] })
}
resource "aws_iam_role_policy_attachment" "control_plane_ssm" {
  count      = var.enable_control_plane_host ? 1 : 0
  role       = aws_iam_role.control_plane_host[0].name
  policy_arn = "arn:aws:iam::aws:policy/AmazonSSMManagedInstanceCore"
}
resource "aws_iam_role_policy_attachment" "control_plane_operator" {
  count      = var.enable_control_plane_host && var.create_operator_policy ? 1 : 0
  role       = aws_iam_role.control_plane_host[0].name
  policy_arn = aws_iam_policy.operator[0].arn
}
resource "aws_iam_instance_profile" "control_plane_host" {
  count = var.enable_control_plane_host ? 1 : 0
  name  = "${local.name}-control-plane-host"
  role  = aws_iam_role.control_plane_host[0].name
}
resource "aws_instance" "control_plane" {
  count                       = var.enable_control_plane_host ? 1 : 0
  ami                         = var.control_plane_ami_id != "" ? var.control_plane_ami_id : data.aws_ssm_parameter.control_plane_ami[0].value
  instance_type               = var.control_plane_instance_type
  subnet_id                   = aws_subnet.private[0].id
  associate_public_ip_address = false
  vpc_security_group_ids      = [aws_security_group.control_plane[0].id]
  iam_instance_profile        = aws_iam_instance_profile.control_plane_host[0].name
  user_data                   = local.control_plane_bootstrap
  metadata_options {
    http_endpoint               = "enabled"
    http_tokens                 = "required"
    http_put_response_hop_limit = 1
    instance_metadata_tags      = "disabled"
    http_protocol_ipv6          = "disabled"
  }
  root_block_device {
    volume_type           = "gp3"
    volume_size           = var.control_plane_disk_gib
    encrypted             = true
    delete_on_termination = false
  }
  # Launch-time volume tags: root_block_device tags are added after launch,
  # so RunInstances would carry no purpose tag (AWS acceptance).
  volume_tags = local.control_plane_instance_tags
  lifecycle {
    # Never replace or restart the host for a new release; its disk holds
    # the Git repositories.
    ignore_changes = [user_data, ami]
    precondition {
      condition     = var.enable_databases && var.enable_database_nat && var.create_operator_policy
      error_message = "The private control-plane host requires the database VPC, outbound NAT and operator policy."
    }
    precondition {
      condition     = can(regex("^[a-f0-9]{64}$", var.control_plane_release_digest)) && can(regex("^[a-f0-9]{64}$", var.control_plane_installer_digest))
      error_message = "Upload a release with scripts/upload-control-plane-release.sh and set both digests."
    }
  }
  tags = local.control_plane_instance_tags
}
output "control_plane_instance_id" { value = var.enable_control_plane_host ? aws_instance.control_plane[0].id : null }

# Config secret stores daemon-specific environment maps. Populate securely before
# launch; its value is deliberately excluded from userdata and Terraform outputs.
resource "aws_secretsmanager_secret" "control_plane_config" {
  count = var.enable_control_plane_host ? 1 : 0
  name  = "${local.name}-host-config"
  tags  = local.installation_tags
}
resource "aws_iam_role_policy" "control_plane_config" {
  count  = var.enable_control_plane_host ? 1 : 0
  role   = aws_iam_role.control_plane_host[0].id
  policy = jsonencode({ Version = "2012-10-17", Statement = [{ Effect = "Allow", Action = ["secretsmanager:GetSecretValue"], Resource = aws_secretsmanager_secret.control_plane_config[0].arn }] })
}
output "control_plane_config_secret_arn" { value = var.enable_control_plane_host ? aws_secretsmanager_secret.control_plane_config[0].arn : null }
