# How long CloudWatch keeps each app's logs. The control plane sets it on each
# app's log group at deploy. 0 keeps logs indefinitely.
variable "app_log_retention_days" {
  type    = number
  default = 90
  validation {
    condition     = contains([0, 1, 3, 5, 7, 14, 30, 60, 90, 120, 150, 180, 365, 400, 545, 731, 1096, 1827, 2192, 2557, 2922, 3288, 3653], var.app_log_retention_days)
    error_message = "app_log_retention_days must be 0 (keep forever) or a CloudWatch Logs retention, such as 30, 90 or 365."
  }
}
variable "enable_log_forwarder" {
  type    = bool
  default = false
}
variable "log_ingest_url" {
  type    = string
  default = ""
}
variable "log_forwarder_bundle" {
  type        = string
  default     = "../../dist/log-forwarder.zip"
  description = "Zip containing Linux arm64 bootstrap, relative to infra/aws."
}
# The ingestion token never passes through Terraform (or its state):
# cmd/host-config --log-ingest-secret generates it into this secret and the
# control plane's configuration. Until then the forwarder fails to start
# and CloudWatch retries delivery.
resource "aws_secretsmanager_secret" "log_ingest" {
  count = var.enable_log_forwarder ? 1 : 0
  name  = "${local.name}-log-ingest"
  tags  = local.installation_tags
}
resource "aws_iam_role" "log_forwarder" {
  permissions_boundary = var.platform_permissions_boundary_arn != "" ? var.platform_permissions_boundary_arn : null
  count                = var.enable_log_forwarder ? 1 : 0
  name                 = "${local.name}-log-forwarder"
  assume_role_policy   = jsonencode({ Version = "2012-10-17", Statement = [{ Effect = "Allow", Principal = { Service = "lambda.amazonaws.com" }, Action = "sts:AssumeRole" }] })
}
resource "aws_iam_role_policy" "log_forwarder" {
  count = var.enable_log_forwarder ? 1 : 0
  role  = aws_iam_role.log_forwarder[0].id
  policy = jsonencode({ Version = "2012-10-17", Statement = [
    { Effect = "Allow", Action = ["secretsmanager:GetSecretValue"], Resource = aws_secretsmanager_secret.log_ingest[0].arn },
    { Effect = "Allow", Action = ["logs:CreateLogGroup", "logs:CreateLogStream", "logs:PutLogEvents"], Resource = "arn:aws:logs:${var.region}:${local.account_id}:log-group:/aws/lambda/${local.name}-log-forwarder:*" }
  ] })
}
resource "aws_lambda_function" "log_forwarder" {
  count            = var.enable_log_forwarder ? 1 : 0
  function_name    = "${local.name}-log-forwarder"
  role             = aws_iam_role.log_forwarder[0].arn
  runtime          = "provided.al2023"
  handler          = "bootstrap"
  architectures    = ["arm64"]
  filename         = "${path.module}/${var.log_forwarder_bundle}"
  source_code_hash = var.enable_log_forwarder ? filebase64sha256("${path.module}/${var.log_forwarder_bundle}") : null
  timeout          = 30
  memory_size      = 256
  tags             = local.installation_tags
  environment {
    variables = {
      LOG_INGEST_URL        = var.log_ingest_url
      LOG_INGEST_SECRET_ARN = aws_secretsmanager_secret.log_ingest[0].arn
      LOG_OWNER_ACCOUNT     = local.account_id
    }
  }
  depends_on = [aws_iam_role_policy.log_forwarder]
  lifecycle {
    precondition {
      condition     = can(regex("^https://[^/]+/internal/logs$", var.log_ingest_url))
      error_message = "Set log_ingest_url to the control plane's https://<host>/internal/logs."
    }
  }
}
resource "aws_lambda_permission" "runtime_logs" {
  count          = var.enable_log_forwarder ? 1 : 0
  statement_id   = "App2itRuntimeLogs"
  action         = "lambda:InvokeFunction"
  function_name  = aws_lambda_function.log_forwarder[0].function_name
  principal      = "logs.${var.region}.amazonaws.com"
  source_account = local.account_id
  source_arn     = "arn:aws:logs:${var.region}:${local.account_id}:log-group:/aws/lambda/web/${var.function_prefix}*:*"
}
output "log_ingest_secret_arn" { value = var.enable_log_forwarder ? aws_secretsmanager_secret.log_ingest[0].arn : null }
output "log_forwarder_arn" { value = var.enable_log_forwarder ? aws_lambda_function.log_forwarder[0].arn : null }
