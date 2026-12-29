# Builds on CodeBuild MicroVMs: one VM per build, outside the VPC, with nothing
# to run. On for new installations through example.tfvars; the default here stays
# off so that upgrading never changes an existing one. See docs/operators/builds-codebuild.md and
# docs/design/codebuild-builds.md. Nothing here exists until it is enabled.
variable "enable_codebuild_builds" {
  type        = bool
  default     = false
  description = "Run each build in its own CodeBuild MicroVM instead of a container on the control-plane host."
}
variable "codebuild_compute_type" {
  type        = string
  default     = "BUILD_MICROVM_BASE_2GB"
  description = "Baseline size of a build VM. It can grow to four times this while a build needs it."
  validation {
    condition     = contains(["BUILD_MICROVM_BASE_2GB", "BUILD_MICROVM_BASE_4GB", "BUILD_MICROVM_BASE_8GB"], var.codebuild_compute_type)
    error_message = "Use BUILD_MICROVM_BASE_2GB, BUILD_MICROVM_BASE_4GB or BUILD_MICROVM_BASE_8GB."
  }
}

locals {
  # A new installation applies its base stack before the host exists. Nothing is
  # created until the host that uses it is turned on.
  codebuild_on          = var.enable_codebuild_builds && var.enable_control_plane_host
  codebuild_project     = "${local.name}-builds"
  codebuild_project_arn = "arn:${local.partition}:codebuild:${var.region}:${local.account_id}:project/${local.codebuild_project}"
  # Part of control_plane_env.
  codebuild_env = local.codebuild_on ? [
    "BUILD_EXECUTOR=codebuild",
    "BUILD_CODEBUILD_PROJECT=${local.codebuild_project}",
    "BUILD_CODEBUILD_BUCKET=${aws_s3_bucket.codebuild[0].bucket}",
    "BUILD_CODEBUILD_TRANSFER_ROLE_ARN=${aws_iam_role.codebuild_transfer[0].arn}",
  ] : []
}

# Build output, kept a day: the deployment's own log is the lasting copy.
resource "aws_cloudwatch_log_group" "codebuild" {
  count             = local.codebuild_on ? 1 : 0
  name              = "/${local.name}/builds"
  retention_in_days = 1
  kms_key_id        = local.data_kms_key_arn
  tags              = local.installation_tags
  lifecycle {
    precondition {
      condition     = !var.enable_ec2_builds
      error_message = "Choose one build executor: enable_codebuild_builds or enable_ec2_builds."
    }
  }
}

# Each build's source, settings and result, deleted when the build ends. Not
# versioned, so a deleted object is gone; whatever a crash leaves expires.
resource "aws_s3_bucket" "codebuild" {
  count         = local.codebuild_on ? 1 : 0
  bucket_prefix = "${local.name}-builds-"
  force_destroy = true # only temporary copies
}
resource "aws_s3_bucket_public_access_block" "codebuild" {
  count                   = local.codebuild_on ? 1 : 0
  bucket                  = aws_s3_bucket.codebuild[0].id
  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true
}
resource "aws_s3_bucket_server_side_encryption_configuration" "codebuild" {
  count  = local.codebuild_on ? 1 : 0
  bucket = aws_s3_bucket.codebuild[0].id
  rule {
    # A build's file holds the project's settings. The VM's download and upload
    # are signed by the transfer role, which may use the key.
    apply_server_side_encryption_by_default {
      sse_algorithm     = "aws:kms"
      kms_master_key_id = local.apps_kms_key_arn
    }
    bucket_key_enabled = true
  }
}
resource "aws_s3_bucket_ownership_controls" "codebuild" {
  count  = local.codebuild_on ? 1 : 0
  bucket = aws_s3_bucket.codebuild[0].id
  rule {
    object_ownership = "BucketOwnerEnforced"
  }
}
resource "aws_s3_bucket_lifecycle_configuration" "codebuild" {
  count  = local.codebuild_on ? 1 : 0
  bucket = aws_s3_bucket.codebuild[0].id
  rule {
    id     = "expire"
    status = "Enabled"
    filter {}
    expiration {
      days = 1
    }
    abort_incomplete_multipart_upload {
      days_after_initiation = 1
    }
  }
}
resource "aws_s3_bucket_policy" "codebuild" {
  count  = local.codebuild_on ? 1 : 0
  bucket = aws_s3_bucket.codebuild[0].id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid       = "DenyInsecureTransport"
      Effect    = "Deny"
      Principal = "*"
      Action    = "s3:*"
      Resource  = [aws_s3_bucket.codebuild[0].arn, "${aws_s3_bucket.codebuild[0].arn}/*"]
      Condition = { Bool = { "aws:SecureTransport" = "false" } }
    }]
  })
  depends_on = [aws_s3_bucket_public_access_block.codebuild]
}

# The role CodeBuild gives the build VM. Assume build code could reach it: it
# may only write to the build log group.
resource "aws_iam_role" "codebuild" {
  permissions_boundary = var.platform_permissions_boundary_arn != "" ? var.platform_permissions_boundary_arn : null
  count                = local.codebuild_on ? 1 : 0
  name                 = "${local.name}-build-service"
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "codebuild.amazonaws.com" }
      Action    = "sts:AssumeRole"
      Condition = { StringEquals = { "aws:SourceAccount" = local.account_id, "aws:SourceArn" = local.codebuild_project_arn } }
    }]
  })
  tags = local.installation_tags
}
resource "aws_iam_role_policy" "codebuild" {
  count = local.codebuild_on ? 1 : 0
  name  = "build-logs"
  role  = aws_iam_role.codebuild[0].id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = ["logs:CreateLogStream", "logs:PutLogEvents"]
      Resource = "${aws_cloudwatch_log_group.codebuild[0].arn}:*"
    }]
  })
}

# The control plane assumes this role for each build, with a session policy
# naming that build's objects, and signs the VM's download and upload with it.
resource "aws_iam_role" "codebuild_transfer" {
  permissions_boundary = var.platform_permissions_boundary_arn != "" ? var.platform_permissions_boundary_arn : null
  count                = local.codebuild_on ? 1 : 0
  name                 = "${local.name}-build-transfer"
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { AWS = one(aws_iam_role.control_plane_host[*].arn) }
      Action    = "sts:AssumeRole"
    }]
  })
  tags = local.installation_tags
}
resource "aws_iam_role_policy" "codebuild_transfer" {
  count = local.codebuild_on ? 1 : 0
  name  = "build-transfer"
  role  = aws_iam_role.codebuild_transfer[0].id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = ["s3:GetObject", "s3:PutObject", "s3:DeleteObject", "s3:AbortMultipartUpload"]
      Resource = ["${aws_s3_bucket.codebuild[0].arn}/jobs/*", "${aws_s3_bucket.codebuild[0].arn}/agent/*"]
      }, {
      Effect    = "Allow"
      Action    = ["kms:GenerateDataKey", "kms:Decrypt"]
      Resource  = local.apps_kms_key_arn
      Condition = { StringEquals = { "kms:ViaService" = "s3.${var.region}.amazonaws.com" } }
    }]
  })
}

# CodeBuild checks that it can assume the role when the project is created, and
# refuses for some seconds after a new role appears (found on AWS).
resource "terraform_data" "codebuild_role_ready" {
  count            = local.codebuild_on ? 1 : 0
  triggers_replace = aws_iam_role.codebuild[0].unique_id
  provisioner "local-exec" {
    command = "sleep 30"
  }
}

# CloudFormation because the AWS provider (checked through 6.75.0) rejects the
# MicroVM environment and compute types. The control plane supplies the build
# specification and the image for each build; this image is only a default.
resource "aws_cloudformation_stack" "codebuild" {
  count              = local.codebuild_on ? 1 : 0
  name               = "${local.name}-codebuild"
  timeout_in_minutes = 20
  tags               = local.installation_tags
  template_body = jsonencode({
    AWSTemplateFormatVersion = "2010-09-09"
    Resources = {
      Project = { Type = "AWS::CodeBuild::Project", Properties = {
        Name        = local.codebuild_project
        Description = "app2it builds, one MicroVM each"
        ServiceRole = aws_iam_role.codebuild[0].arn
        Source      = { Type = "NO_SOURCE", BuildSpec = "version: 0.2\nphases:\n  build:\n    commands:\n      - exit 1\n" }
        Artifacts   = { Type = "NO_ARTIFACTS" }
        Environment = {
          Type        = "ARM_LAMBDA_MICROVM"
          ComputeType = var.codebuild_compute_type
          Image       = "aws/codebuild/amazonlinux-aarch64-lambda-microvm-standard:nodejs24"
          # Lets root in the VM create the build's private network; builds
          # themselves run without privileges.
          PrivilegedMode = true
        }
        LogsConfig       = { CloudWatchLogs = { Status = "ENABLED", GroupName = aws_cloudwatch_log_group.codebuild[0].name } }
        TimeoutInMinutes = 60
        Tags             = [for k, v in local.installation_tags : { Key = k, Value = v }]
      } }
    }
  })
  depends_on = [aws_iam_role_policy.codebuild, terraform_data.codebuild_role_ready]
}

resource "aws_iam_role_policy" "control_plane_codebuild" {
  count = local.codebuild_on ? 1 : 0
  name  = "codebuild-builds"
  role  = one(aws_iam_role.control_plane_host[*].id)
  policy = jsonencode({ Version = "2012-10-17", Statement = [
    { Sid = "RunBuilds", Effect = "Allow", Action = ["codebuild:StartBuild", "codebuild:StopBuild", "codebuild:BatchGetBuilds", "codebuild:BatchGetProjects"], Resource = local.codebuild_project_arn },
    { Sid = "ReadBuildLogs", Effect = "Allow", Action = ["logs:GetLogEvents"], Resource = "${aws_cloudwatch_log_group.codebuild[0].arn}:*" },
    { Sid = "OpenBuildTransfer", Effect = "Allow", Action = ["sts:AssumeRole"], Resource = aws_iam_role.codebuild_transfer[0].arn },
    # StartBuild accepts another service role; without PassRole it is refused.
    { Sid = "NeverPassBuildRole", Effect = "Deny", Action = ["iam:PassRole"], Resource = "*", Condition = { StringEquals = { "iam:PassedToService" = "codebuild.amazonaws.com" } } },
  ] })
}
