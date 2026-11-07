# Opt-in per-project Lambda runtime roles. The deployer creates role instances;
# Terraform supplies their immutable ceiling and scoped controller permissions.
variable "enable_project_execution_roles" {
  type    = bool
  default = false
}
locals {
  project_role_prefix  = "${local.name}-runtime-"
  project_boundary_arn = var.project_execution_boundary_arn != "" ? var.project_execution_boundary_arn : (var.enable_project_execution_roles ? aws_iam_policy.project_execution_boundary[0].arn : "")
  project_role_arn     = "arn:${local.partition}:iam::${local.account_id}:role/app2it/${local.project_role_prefix}*"
}
resource "aws_iam_policy" "project_execution_boundary" {
  count       = var.enable_project_execution_roles && var.project_execution_boundary_arn == "" ? 1 : 0
  name        = "${local.name}-project-execution-boundary"
  description = "Project runtimes may write only their own home-region Web Function logs"
  policy = jsonencode({ Version = "2012-10-17", Statement = [{
    Effect = "Allow"
    Action = ["logs:CreateLogGroup", "logs:CreateLogStream", "logs:PutLogEvents"]
    Resource = [
      "arn:${local.partition}:logs:${var.region}:${local.account_id}:log-group:/aws/lambda/web/$${aws:PrincipalTag/app2it:function}:*",
      "arn:${local.partition}:logs:${var.region}:${local.account_id}:log-group:/aws/lambda/web/$${aws:PrincipalTag/app2it:function}.local:*"
    ]
  }] })
  lifecycle {
    precondition {
      condition     = var.enable_control_plane_host && length(local.project_role_prefix) <= 32
      error_message = "Project execution roles require a hosted controller and a role prefix of at most 32 characters."
    }
  }
}
resource "aws_iam_role_policy" "project_execution_manager" {
  count = var.enable_project_execution_roles ? 1 : 0
  name  = "project-execution-roles"
  role  = aws_iam_role.control_plane_host[0].id
  policy = jsonencode({ Version = "2012-10-17", Statement = [
    { Sid = "CreateBoundedProjectRoles", Effect = "Allow", Action = ["iam:CreateRole"], Resource = local.project_role_arn, Condition = {
      StringEquals = { "iam:PermissionsBoundary" = local.project_boundary_arn, "aws:RequestTag/app2it:role-prefix" = local.project_role_prefix }
      Null         = { "aws:RequestTag/app2it:project" = "false", "aws:RequestTag/app2it:function" = "false" }
    } },
    { Sid = "TagProjectRoleOwnership", Effect = "Allow", Action = ["iam:TagRole"], Resource = local.project_role_arn, Condition = {
      StringEquals = { "aws:RequestTag/app2it:role-prefix" = local.project_role_prefix }
      Null         = { "aws:RequestTag/app2it:project" = "false", "aws:RequestTag/app2it:function" = "false" }
    } },
    # GetRole on a role that does not exist yet is evaluated without its /app2it/
    # path (AWS acceptance, D57); creation itself stays path- and boundary-bound.
    { Sid = "ReadProjectRoles", Effect = "Allow", Action = ["iam:GetRole"], Resource = [local.project_role_arn, "arn:${local.partition}:iam::${local.account_id}:role/${local.project_role_prefix}*"] },
    { Sid = "SetProjectLogPolicy", Effect = "Allow", Action = ["iam:PutRolePolicy"], Resource = local.project_role_arn, Condition = {
      StringEquals = { "aws:ResourceTag/app2it:role-prefix" = local.project_role_prefix, "iam:PermissionsBoundary" = local.project_boundary_arn }
    } },
    # Deleting a project removes its role (D62); only roles carrying this
    # installation's project-role tag.
    { Sid = "DeleteProjectRoles", Effect = "Allow", Action = ["iam:DeleteRolePolicy", "iam:DeleteRole"], Resource = local.project_role_arn, Condition = {
      StringEquals = { "aws:ResourceTag/app2it:role-prefix" = local.project_role_prefix }
    } },
    { Sid = "PassProjectRolesToLambda", Effect = "Allow", Action = ["iam:PassRole"], Resource = local.project_role_arn, Condition = {
      StringEquals = { "iam:PassedToService" = "lambda.amazonaws.com" }
    } }
  ] })
  lifecycle {
    precondition {
      condition     = var.enable_control_plane_host && length(local.project_role_prefix) <= 32
      error_message = "Project roles require a hosted controller and a role prefix of at most 32 characters."
    }
  }
}

variable "platform_permissions_boundary_arn" {
  type        = string
  default     = ""
  description = "Customer-owned maximum permissions for all platform roles created by Terraform. The customer maintains this policy outside appit."
  validation {
    condition     = var.platform_permissions_boundary_arn == "" || can(regex("^arn:[a-z0-9-]+:iam::[0-9]{12}:policy/[A-Za-z0-9_+=,.@/-]+$", var.platform_permissions_boundary_arn))
    error_message = "Platform boundary must be a concrete IAM managed-policy ARN."
  }
}
variable "project_execution_boundary_arn" {
  type        = string
  default     = ""
  description = "Optional customer-owned project runtime boundary. Must enforce the documented project-log policy; empty creates the appit template."
  validation {
    condition     = var.project_execution_boundary_arn == "" || can(regex("^arn:[a-z0-9-]+:iam::[0-9]{12}:policy/[A-Za-z0-9_+=,.@/-]+$", var.project_execution_boundary_arn))
    error_message = "Project boundary must be a concrete IAM managed-policy ARN."
  }
}
