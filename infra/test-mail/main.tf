# Test inboxes for SSO acceptance (Okta, Keycloak): SES receives mail for a
# fixed list of addresses on a Route 53 domain and stores each message in a
# private S3 bucket for 30 days. It is separate from the app2it stack in
# infra/aws and never sends mail. Read messages with scripts/test-mail.sh.

terraform {
  required_version = ">= 1.10"
  backend "s3" {}
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
  }
}

variable "account_id" {
  type = string
}

variable "region" {
  type        = string
  default     = "us-east-1"
  description = "An SES region that receives email."
}

variable "domain" {
  type        = string
  description = "A domain whose public hosted zone is in this account."
}

variable "addresses" {
  type        = list(string)
  description = "Local parts to accept, such as [\"admin\", \"viewer\"]. Mail to any other address is refused."
  validation {
    condition     = length(var.addresses) > 0 && alltrue([for a in var.addresses : can(regex("^[a-z0-9][a-z0-9._+-]*$", a))])
    error_message = "List at least one lowercase local part (letters, digits, . _ + -)."
  }
}

variable "retention_days" {
  type    = number
  default = 30
}

provider "aws" {
  region              = var.region
  allowed_account_ids = [var.account_id]
  default_tags {
    tags = {
      "app2it:managed-by" = "terraform"
      "app2it:purpose"   = "test-mail"
    }
  }
}

locals {
  name   = "test-mail-${replace(var.domain, ".", "-")}"
  bucket = "${local.name}-${var.account_id}"
}

data "aws_route53_zone" "domain" {
  name         = var.domain
  private_zone = false
}

resource "aws_sesv2_email_identity" "domain" {
  email_identity = var.domain
}

# Easy DKIM records verify the domain identity, which SES requires before it
# accepts mail for the domain.
resource "aws_route53_record" "dkim" {
  count   = 3
  zone_id = data.aws_route53_zone.domain.zone_id
  name    = "${aws_sesv2_email_identity.domain.dkim_signing_attributes[0].tokens[count.index]}._domainkey.${var.domain}"
  type    = "CNAME"
  ttl     = 600
  records = ["${aws_sesv2_email_identity.domain.dkim_signing_attributes[0].tokens[count.index]}.dkim.amazonses.com"]
}

resource "aws_route53_record" "mx" {
  zone_id = data.aws_route53_zone.domain.zone_id
  name    = var.domain
  type    = "MX"
  ttl     = 600
  records = ["10 inbound-smtp.${var.region}.amazonaws.com"]
}

resource "aws_s3_bucket" "mail" {
  bucket        = local.bucket
  force_destroy = true
}

resource "aws_s3_bucket_public_access_block" "mail" {
  bucket                  = aws_s3_bucket.mail.id
  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true
}

resource "aws_s3_bucket_ownership_controls" "mail" {
  bucket = aws_s3_bucket.mail.id
  rule {
    object_ownership = "BucketOwnerEnforced"
  }
}

resource "aws_s3_bucket_server_side_encryption_configuration" "mail" {
  bucket = aws_s3_bucket.mail.id
  rule {
    apply_server_side_encryption_by_default {
      sse_algorithm = "AES256"
    }
  }
}

resource "aws_s3_bucket_lifecycle_configuration" "mail" {
  bucket = aws_s3_bucket.mail.id
  rule {
    id     = "expire"
    status = "Enabled"
    filter {}
    expiration {
      days = var.retention_days
    }
  }
}

resource "aws_ses_receipt_rule_set" "mail" {
  rule_set_name = local.name
}

data "aws_iam_policy_document" "mail" {
  statement {
    sid       = "SESWritesReceivedMail"
    actions   = ["s3:PutObject"]
    resources = ["${aws_s3_bucket.mail.arn}/inbox/*"]
    principals {
      type        = "Service"
      identifiers = ["ses.amazonaws.com"]
    }
    condition {
      test     = "StringEquals"
      variable = "AWS:SourceAccount"
      values   = [var.account_id]
    }
    condition {
      test     = "StringEquals"
      variable = "AWS:SourceArn"
      values   = ["arn:aws:ses:${var.region}:${var.account_id}:receipt-rule-set/${local.name}:receipt-rule/inbox"]
    }
  }
  statement {
    sid       = "TLSOnly"
    effect    = "Deny"
    actions   = ["s3:*"]
    resources = [aws_s3_bucket.mail.arn, "${aws_s3_bucket.mail.arn}/*"]
    principals {
      type        = "*"
      identifiers = ["*"]
    }
    condition {
      test     = "Bool"
      variable = "aws:SecureTransport"
      values   = ["false"]
    }
  }
}

resource "aws_s3_bucket_policy" "mail" {
  bucket = aws_s3_bucket.mail.id
  policy = data.aws_iam_policy_document.mail.json
}

resource "aws_ses_receipt_rule" "inbox" {
  name          = "inbox"
  rule_set_name = aws_ses_receipt_rule_set.mail.rule_set_name
  recipients    = [for a in var.addresses : "${a}@${var.domain}"]
  enabled       = true
  scan_enabled  = true
  tls_policy    = "Require"

  s3_action {
    bucket_name       = aws_s3_bucket.mail.id
    object_key_prefix = "inbox/"
    position          = 1
  }

  depends_on = [aws_s3_bucket_policy.mail]
}

# Only one rule set can be active per region; this account has none.
resource "aws_ses_active_receipt_rule_set" "mail" {
  rule_set_name = aws_ses_receipt_rule_set.mail.rule_set_name
}

output "bucket" {
  value = aws_s3_bucket.mail.id
}

output "addresses" {
  value = [for a in var.addresses : "${a}@${var.domain}"]
}
