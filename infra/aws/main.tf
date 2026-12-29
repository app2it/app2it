# Prerequisites for DEPLOYER=lambdaweb:
#   * a versioned S3 bucket for build bundles that Lambda can read
#   * the execution role every Web Function assumes
#   * optionally, an IAM policy for the control plane / operator
#
# Web Functions themselves are created by app2it's deployer at deploy time, not
# by Terraform. First and subsequent releases passed against real AWS on
# Oct 13, 2026; see docs/research/lambda-web-functions.md for evidence and
# the execution-role trust correction.

data "aws_caller_identity" "current" {}
data "aws_partition" "current" {}

locals {
  name              = "${var.name_prefix}-${var.environment}"
  account_id        = data.aws_caller_identity.current.account_id
  partition         = data.aws_partition.current.partition
  installation_tags = { "app2it:installation" = local.name }
}

# ---------------------------------------------------------------------------
# Artifact bucket
# ---------------------------------------------------------------------------

resource "aws_s3_bucket" "artifacts" {
  bucket_prefix = "${local.name}-bundles-"
  force_destroy = var.force_destroy
}

# Web Functions load code by S3 object version.
resource "aws_s3_bucket_versioning" "artifacts" {
  bucket = aws_s3_bucket.artifacts.id
  versioning_configuration {
    status = "Enabled"
  }
}

resource "aws_s3_bucket_public_access_block" "artifacts" {
  bucket                  = aws_s3_bucket.artifacts.id
  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true
}

resource "aws_s3_bucket_server_side_encryption_configuration" "artifacts" {
  bucket = aws_s3_bucket.artifacts.id
  rule {
    apply_server_side_encryption_by_default {
      sse_algorithm = "AES256"
    }
  }
}

resource "aws_s3_bucket_ownership_controls" "artifacts" {
  bucket = aws_s3_bucket.artifacts.id
  rule {
    object_ownership = "BucketOwnerEnforced"
  }
}

# Every deployment writes a new key (<project_id>/<deployment_id>.zip), so
# objects rarely get noncurrent versions; these rules only clean up overwrites
# and abandoned multipart uploads. Old bundles are kept: a bundle-retention
# policy is a separate decision.
resource "aws_s3_bucket_lifecycle_configuration" "artifacts" {
  bucket = aws_s3_bucket.artifacts.id

  rule {
    id     = "cleanup"
    status = "Enabled"
    filter {}

    abort_incomplete_multipart_upload {
      days_after_initiation = 7
    }
    noncurrent_version_expiration {
      noncurrent_days = 30
    }
  }

  depends_on = [aws_s3_bucket_versioning.artifacts]
}

# Lambda reads bundles from this bucket when creating a revision. Limited to
# requests made on behalf of this account.
data "aws_iam_policy_document" "artifacts_bucket" {
  statement {
    sid       = "LambdaReadBundles"
    actions   = ["s3:GetObject", "s3:GetObjectVersion"]
    resources = ["${aws_s3_bucket.artifacts.arn}/*"]

    principals {
      type        = "Service"
      identifiers = ["lambda.amazonaws.com"]
    }
    condition {
      test     = "StringEquals"
      variable = "aws:SourceAccount"
      values   = [local.account_id]
    }
  }

  statement {
    sid       = "DenyInsecureTransport"
    effect    = "Deny"
    actions   = ["s3:*"]
    resources = [aws_s3_bucket.artifacts.arn, "${aws_s3_bucket.artifacts.arn}/*"]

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

resource "aws_s3_bucket_policy" "artifacts" {
  bucket     = aws_s3_bucket.artifacts.id
  policy     = data.aws_iam_policy_document.artifacts_bucket.json
  depends_on = [aws_s3_bucket_public_access_block.artifacts]
}

# ---------------------------------------------------------------------------
# Execution role assumed by every Web Function (V1 shares one role)
# ---------------------------------------------------------------------------

data "aws_iam_policy_document" "lambda_assume" {
  statement {
    actions = ["sts:AssumeRole"]
    principals {
      type        = "Service"
      identifiers = ["lambda.amazonaws.com"]
    }
    # Match the documented execution-role trust. Web Functions cannot assume
    # this role with an aws:SourceAccount condition (real-AWS test, Oct 13).
    # iam:PassRole remains scoped to this role and lambda.amazonaws.com.
  }
}

# Only when apps share one role (enable_project_execution_roles = false).
resource "aws_iam_role" "execution" {
  count                = var.enable_project_execution_roles ? 0 : 1
  permissions_boundary = var.platform_permissions_boundary_arn != "" ? var.platform_permissions_boundary_arn : null
  name                 = "${local.name}-webfunction-execution"
  description          = "Assumed by app2it Lambda Web Functions"
  assume_role_policy   = data.aws_iam_policy_document.lambda_assume.json
}

# CloudWatch Logs (/aws/lambda/web/<function>[.local]).
resource "aws_iam_role_policy_attachment" "execution_logs" {
  count      = var.enable_project_execution_roles ? 0 : 1
  role       = aws_iam_role.execution[0].name
  policy_arn = "arn:${local.partition}:iam::aws:policy/service-role/AWSLambdaBasicExecutionRole"
}

# ---------------------------------------------------------------------------
# Operator policy: what the control plane's credentials need
# ---------------------------------------------------------------------------

data "aws_iam_policy_document" "operator" {
  statement {
    sid       = "EncryptPlatformSecrets"
    actions   = ["kms:Encrypt", "kms:Decrypt"]
    resources = [aws_kms_key.secrets.arn]
  }

  dynamic "statement" {
    for_each = var.enable_databases ? [1] : []
    content {
      sid       = "ReadAuroraMasterCredentials"
      actions   = ["secretsmanager:GetSecretValue"]
      resources = [aws_rds_cluster.database[0].master_user_secret[0].secret_arn]
    }
  }

  dynamic "statement" {
    for_each = var.enable_databases ? [1] : []
    content {
      sid     = "PassDatabaseConnector"
      actions = ["lambda:PassNetworkConnector"]
      resources = [
        join(":", slice(split(":", aws_cloudformation_stack.connector[0].outputs["VersionArn"]), 0, 7)),
        "${join(":", slice(split(":", aws_cloudformation_stack.connector[0].outputs["VersionArn"]), 0, 7))}:*",
      ]
    }
  }

  statement {
    sid = "ManageApp2itWebFunctions"
    actions = [
      "lambda:CreateWebFunction", "lambda:GetWebFunction", "lambda:DeleteWebFunction",
      "lambda:CreateWebFunctionRevision", "lambda:GetWebFunctionRevision", "lambda:DeleteWebFunctionRevision", "lambda:ListWebFunctionRevisions",
      "lambda:CreateWebFunctionEndpoint", "lambda:GetWebFunctionEndpoint", "lambda:UpdateWebFunctionEndpoint", "lambda:DeleteWebFunctionEndpoint", "lambda:ListWebFunctionEndpoints",
      "lambda:PutResourcePolicy", "lambda:GetResourcePolicy", "lambda:DeleteResourcePolicy",
      "lambda:TagResource", "lambda:UntagResource", "lambda:ListTags",
    ]
    resources = ["arn:${local.partition}:lambda:${var.region}:${local.account_id}:web-function/${var.function_prefix}prj-*"]
  }

  statement {
    sid = "ReadWebAccountInventory"
    # AWS does not support resource-level authorization for these read APIs.
    actions   = ["lambda:GetWebAccountSettings", "lambda:ListWebFunctions"]
    resources = ["*"]
  }

  dynamic "statement" {
    for_each = var.enable_routing ? [1] : []
    content {
      sid       = "PublishProjectRoutes"
      actions   = ["cloudfront-keyvaluestore:DescribeKeyValueStore", "cloudfront-keyvaluestore:GetKey", "cloudfront-keyvaluestore:ListKeys", "cloudfront-keyvaluestore:PutKey", "cloudfront-keyvaluestore:DeleteKey"]
      resources = [aws_cloudfront_key_value_store.routes[0].arn]
    }
  }

  dynamic "statement" {
    for_each = var.enable_project_execution_roles ? [] : [1]
    content {
      sid       = "PassExecutionRole"
      actions   = ["iam:PassRole"]
      resources = [aws_iam_role.execution[0].arn]
      condition {
        test     = "StringEquals"
        variable = "iam:PassedToService"
        values   = ["lambda.amazonaws.com"]
      }
    }
  }

  statement {
    sid       = "ReadApplicationLogs"
    actions   = ["logs:FilterLogEvents"]
    resources = ["arn:aws:logs:${var.region}:${data.aws_caller_identity.current.account_id}:log-group:/aws/lambda/web/${var.function_prefix}*:*"]
  }

  statement {
    sid       = "ReadApplicationMetrics"
    actions   = ["cloudwatch:GetMetricData"]
    resources = ["*"] # GetMetricData has no resource-level permissions
  }

  # Each app's log group: created before first use, with the installation's
  # retention, whether or not the log forwarder is on.
  statement {
    sid       = "ManageRuntimeLogGroups"
    actions   = ["logs:CreateLogGroup", "logs:PutRetentionPolicy"]
    resources = ["arn:aws:logs:${var.region}:${local.account_id}:log-group:/aws/lambda/web/${var.function_prefix}*:*"]
  }

  dynamic "statement" {
    for_each = var.enable_log_forwarder ? [1] : []
    content {
      sid       = "RegisterRuntimeLogSubscriptions"
      actions   = ["logs:CreateLogGroup", "logs:PutSubscriptionFilter"]
      resources = ["arn:aws:logs:${var.region}:${local.account_id}:log-group:/aws/lambda/web/${var.function_prefix}*:*"]
    }
  }

  statement {
    sid = "WriteBundles"
    actions = [
      "s3:PutObject",
      "s3:GetObject",
      "s3:GetObjectVersion",
      "s3:AbortMultipartUpload",
      "s3:ListMultipartUploadParts",
    ]
    resources = ["${aws_s3_bucket.artifacts.arn}/*"]
  }

  statement {
    sid       = "ReadBucket"
    actions   = ["s3:ListBucket", "s3:GetBucketVersioning", "s3:ListBucketMultipartUploads"]
    resources = [aws_s3_bucket.artifacts.arn]
  }

  # Deleting a project removes its bundles. DeleteObject only adds a
  # delete marker in this versioned bucket; old versions stay until the
  # lifecycle rule expires them, and versions can never be purged.
  statement {
    sid       = "DeleteProjectBundles"
    actions   = ["s3:DeleteObject"]
    resources = ["${aws_s3_bucket.artifacts.arn}/prj_*"]
  }

  # Deleting a project removes its runtime log groups.
  statement {
    sid     = "DeleteProjectLogGroups"
    actions = ["logs:DeleteLogGroup"]
    resources = [
      "arn:aws:logs:${var.region}:${local.account_id}:log-group:/aws/lambda/web/${var.function_prefix}*",
      "arn:aws:logs:${var.region}:${local.account_id}:log-group:/aws/lambda/web/${var.function_prefix}*:*",
    ]
  }

  # The opt-in test removes only its own versioned bundles. Production
  # artifacts retain their versions for rollback.
  statement {
    sid       = "CleanupTestBundles"
    actions   = ["s3:DeleteObjectVersion"]
    resources = ["${aws_s3_bucket.artifacts.arn}/prj_test*/*"]
  }
}

resource "aws_iam_policy" "operator" {
  count       = var.create_operator_policy ? 1 : 0
  name        = "${local.name}-control-plane"
  description = "Lets the app2it control plane upload bundles and manage Lambda Web Functions"
  policy      = data.aws_iam_policy_document.operator.json
}

resource "aws_iam_role_policy_attachment" "operator" {
  for_each   = var.create_operator_policy ? toset(var.operator_role_names) : toset([])
  role       = each.value
  policy_arn = aws_iam_policy.operator[0].arn
}

resource "aws_iam_user_policy_attachment" "operator" {
  for_each   = var.create_operator_policy ? toset(var.operator_user_names) : toset([])
  user       = each.value
  policy_arn = aws_iam_policy.operator[0].arn
}
