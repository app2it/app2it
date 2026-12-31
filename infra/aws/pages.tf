# Single pages (docs/design/single-page-publishing.md): HTML files that
# CloudFront serves from S3 after the same sign-in check as apps. They need the
# wildcard distribution and the control plane that publishes them.
locals {
  pages = local.app_auth_routing
}
resource "aws_s3_bucket" "pages" {
  count         = local.pages ? 1 : 0
  bucket_prefix = "${local.name}-pages-"
  force_destroy = var.force_destroy
}
# Every published version has its own object. Versioning only keeps what was
# overwritten or deleted recoverable for 30 days.
resource "aws_s3_bucket_versioning" "pages" {
  count  = local.pages ? 1 : 0
  bucket = aws_s3_bucket.pages[0].id
  versioning_configuration {
    status = "Enabled"
  }
}
resource "aws_s3_bucket_public_access_block" "pages" {
  count                   = local.pages ? 1 : 0
  bucket                  = aws_s3_bucket.pages[0].id
  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true
}
resource "aws_s3_bucket_server_side_encryption_configuration" "pages" {
  count  = local.pages ? 1 : 0
  bucket = aws_s3_bucket.pages[0].id
  rule {
    apply_server_side_encryption_by_default {
      sse_algorithm = "AES256"
    }
  }
}
resource "aws_s3_bucket_ownership_controls" "pages" {
  count  = local.pages ? 1 : 0
  bucket = aws_s3_bucket.pages[0].id
  rule {
    object_ownership = "BucketOwnerEnforced"
  }
}
resource "aws_s3_bucket_lifecycle_configuration" "pages" {
  count  = local.pages ? 1 : 0
  bucket = aws_s3_bucket.pages[0].id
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
  depends_on = [aws_s3_bucket_versioning.pages]
}
# Only this distribution may read, and only live pages: never an older version.
resource "aws_s3_bucket_policy" "pages" {
  count  = local.pages ? 1 : 0
  bucket = aws_s3_bucket.pages[0].id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Sid       = "CloudFrontReadsLivePages"
        Effect    = "Allow"
        Principal = { Service = "cloudfront.amazonaws.com" }
        Action    = "s3:GetObject"
        Resource  = "${aws_s3_bucket.pages[0].arn}/*/live.html"
        Condition = { StringEquals = { "aws:SourceArn" = aws_cloudfront_distribution.apps[0].arn } }
      },
      {
        Sid       = "DenyInsecureTransport"
        Effect    = "Deny"
        Principal = "*"
        Action    = "s3:*"
        Resource  = [aws_s3_bucket.pages[0].arn, "${aws_s3_bucket.pages[0].arn}/*"]
        Condition = { Bool = { "aws:SecureTransport" = "false" } }
      },
    ]
  })
  depends_on = [aws_s3_bucket_public_access_block.pages]
}
# A stack like the apps' access control, and not part of it, so that upgrading
# an installation never plans against the outputs of a stack that is changing.
resource "aws_cloudformation_stack" "pages_oac" {
  count    = local.pages ? 1 : 0
  provider = aws.edge
  name     = "${local.name}-pages-oac"
  tags     = local.installation_tags
  template_body = jsonencode({
    AWSTemplateFormatVersion = "2010-09-09"
    Resources = { OAC = { Type = "AWS::CloudFront::OriginAccessControl", Properties = {
      OriginAccessControlConfig = { Name = "${local.name}-pages", OriginAccessControlOriginType = "s3", SigningBehavior = "always", SigningProtocol = "sigv4" }
    } } }
    Outputs = { Id = { Value = { Ref = "OAC" } } }
  })
}
# Writes and reads pages, and removes a deleted project's. The host can't purge
# the versions that S3 keeps.
resource "aws_iam_role_policy" "control_plane_pages" {
  count = local.pages ? 1 : 0
  role  = aws_iam_role.control_plane_host[0].id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Effect   = "Allow"
        Action   = ["s3:PutObject", "s3:GetObject", "s3:DeleteObject"]
        Resource = "${aws_s3_bucket.pages[0].arn}/prj_*"
      },
      {
        # Without it, S3 answers 403 instead of 404 for a page that isn't there.
        Effect   = "Allow"
        Action   = "s3:ListBucket"
        Resource = aws_s3_bucket.pages[0].arn
      },
    ]
  })
}
output "pages_bucket" {
  description = "Private bucket of single pages (AWS_PAGES_BUCKET), or null without routing and the control-plane host."
  value       = one(aws_s3_bucket.pages[*].bucket)
}
