# Git repository backups (DECISIONS.md D21). The git server uploads a
# snapshot of each repository after every push and restores missing ones at
# startup. Versioning keeps overwritten snapshots for 30 days. Unlike the
# bundle bucket, no service principal may read it: only the host role.
variable "enable_repository_backups" {
  type        = bool
  default     = false
  description = "Create the backup bucket without the host (e.g. for verification). Always on with the host."
}
locals {
  repository_backups = var.enable_control_plane_host || var.enable_repository_backups
}
resource "aws_s3_bucket" "repo_backups" {
  count         = local.repository_backups ? 1 : 0
  bucket_prefix = "${local.name}-repos-"
  force_destroy = var.force_destroy
}
resource "aws_s3_bucket_versioning" "repo_backups" {
  count  = local.repository_backups ? 1 : 0
  bucket = aws_s3_bucket.repo_backups[0].id
  versioning_configuration {
    status = "Enabled"
  }
}
resource "aws_s3_bucket_public_access_block" "repo_backups" {
  count                   = local.repository_backups ? 1 : 0
  bucket                  = aws_s3_bucket.repo_backups[0].id
  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true
}
resource "aws_s3_bucket_server_side_encryption_configuration" "repo_backups" {
  count  = local.repository_backups ? 1 : 0
  bucket = aws_s3_bucket.repo_backups[0].id
  rule {
    apply_server_side_encryption_by_default {
      sse_algorithm     = "aws:kms"
      kms_master_key_id = local.data_kms_key_arn
    }
    bucket_key_enabled = true
  }
}
resource "aws_s3_bucket_ownership_controls" "repo_backups" {
  count  = local.repository_backups ? 1 : 0
  bucket = aws_s3_bucket.repo_backups[0].id
  rule {
    object_ownership = "BucketOwnerEnforced"
  }
}
resource "aws_s3_bucket_lifecycle_configuration" "repo_backups" {
  count  = local.repository_backups ? 1 : 0
  bucket = aws_s3_bucket.repo_backups[0].id
  rule {
    id     = "history"
    status = "Enabled"
    filter {}
    abort_incomplete_multipart_upload {
      days_after_initiation = 7
    }
    noncurrent_version_expiration {
      noncurrent_days = 30
    }
  }
  depends_on = [aws_s3_bucket_versioning.repo_backups]
}
resource "aws_s3_bucket_policy" "repo_backups" {
  count  = local.repository_backups ? 1 : 0
  bucket = aws_s3_bucket.repo_backups[0].id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid       = "DenyInsecureTransport"
      Effect    = "Deny"
      Principal = "*"
      Action    = "s3:*"
      Resource  = [aws_s3_bucket.repo_backups[0].arn, "${aws_s3_bucket.repo_backups[0].arn}/*"]
      Condition = { Bool = { "aws:SecureTransport" = "false" } }
    }]
  })
  depends_on = [aws_s3_bucket_public_access_block.repo_backups]
}
# Read/write current objects only; the host cannot purge versions. Deleting a
# project's repository (D62) adds a delete marker, so its snapshot stays
# recoverable until the noncurrent-version lifecycle expires it.
resource "aws_iam_role_policy" "control_plane_repo_backups" {
  count = var.enable_control_plane_host ? 1 : 0
  role  = aws_iam_role.control_plane_host[0].id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Effect   = "Allow"
        Action   = ["s3:PutObject", "s3:GetObject", "s3:DeleteObject", "s3:AbortMultipartUpload", "s3:ListMultipartUploadParts"]
        Resource = "${aws_s3_bucket.repo_backups[0].arn}/repos/*"
      },
      {
        Effect    = "Allow"
        Action    = "s3:ListBucket"
        Resource  = aws_s3_bucket.repo_backups[0].arn
        Condition = { StringLike = { "s3:prefix" = ["repos/*"] } }
      },
      {
        # SSE-KMS through S3 only (D40).
        Effect    = "Allow"
        Action    = ["kms:GenerateDataKey", "kms:Decrypt"]
        Resource  = local.data_kms_key_arn
        Condition = { StringEquals = { "kms:ViaService" = "s3.${var.region}.amazonaws.com" } }
      },
    ]
  })
}
output "repository_backup_bucket" {
  value = local.repository_backups ? aws_s3_bucket.repo_backups[0].bucket : null
}
