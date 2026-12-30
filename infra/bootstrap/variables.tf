variable "name_prefix" {
  type        = string
  default     = "app2it"
  description = "The main stack's name_prefix. Resource names are <name_prefix>-<environment>-…"
  validation {
    condition     = can(regex("^[a-z0-9-]+$", var.name_prefix))
    error_message = "name_prefix may contain only a-z, 0-9 and -."
  }
}

variable "environment" {
  type        = string
  description = "The main stack's environment, for example acc or prod."
  validation {
    condition     = can(regex("^[a-z0-9-]+$", var.environment))
    error_message = "environment may contain only a-z, 0-9 and -."
  }
  validation {
    # The generators' limit for project runtime role names.
    condition     = length("${var.name_prefix}-${var.environment}") <= 23
    error_message = "<name_prefix>-<environment> must be at most 23 characters."
  }
}

variable "region" {
  type        = string
  description = "The main stack's Region."
  validation {
    condition     = can(regex("^[a-z]{2}(-[a-z]+)+-[0-9]+$", var.region))
    error_message = "region must be an AWS Region name."
  }
}

variable "installer_trusted_principal_arns" {
  type        = list(string)
  description = "IAM roles or users allowed to assume the installer role."
  validation {
    condition = length(var.installer_trusted_principal_arns) > 0 && alltrue([for a in var.installer_trusted_principal_arns :
      can(regex("^arn:(aws|aws-us-gov|aws-cn):iam::[0-9]{12}:(role|user)/[A-Za-z0-9_+=,.@-]+(/[A-Za-z0-9_+=,.@-]+)*$", a)) ||
      can(regex("^arn:(aws|aws-us-gov|aws-cn):iam::[0-9]{12}:root$", a)) || can(regex("^[0-9]{12}$", a))
    ])
    error_message = "Name at least one exact IAM role or user ARN (or account root with allow_account_root_trust); empty, malformed, unsupported and wildcard principals are not allowed."
  }
  validation {
    # A bare account ID in a trust policy means the account root.
    condition = var.allow_account_root_trust || alltrue([for a in var.installer_trusted_principal_arns :
    !can(regex("^(arn:[a-z0-9-]+:iam::[0-9]{12}:root|[0-9]{12})$", a))])
    error_message = "Account-root trust lets every identity in the account that IAM allows assume the installer. Name roles or users, or set allow_account_root_trust = true."
  }
}

variable "allow_account_root_trust" {
  type        = bool
  default     = false
  description = "Allow account-root principals in installer_trusted_principal_arns."
}

variable "require_mfa" {
  type        = bool
  default     = true
  description = "Require aws:MultiFactorAuthPresent to assume the installer. Role sessions (including IAM Identity Center and role chaining) don't carry MFA context; set false when the trusted principals are roles."
}

variable "external_id" {
  type        = string
  default     = ""
  description = "When set, assuming the installer requires this sts:ExternalId."
}

variable "installer_max_session_hours" {
  type        = number
  default     = 4
  description = "The installer role's maximum session duration, 1–12 hours."
  validation {
    condition     = var.installer_max_session_hours >= 1 && var.installer_max_session_hours <= 12 && floor(var.installer_max_session_hours) == var.installer_max_session_hours
    error_message = "installer_max_session_hours must be a whole number from 1 to 12."
  }
}

variable "policy_dir" {
  type        = string
  description = "The generator output directory (make installer-policies ENV=<env>): managed-NN.json, optional inline-01.json, manifest.json, platform-boundary.json and project-boundary.json."
}

variable "accept_default_boundaries" {
  type        = bool
  default     = false
  description = "Set true after your security team has reviewed platform-boundary.json and project-boundary.json in policy_dir."
}

variable "platform_boundary_json" {
  type        = string
  default     = ""
  description = "A custom platform boundary document. With project_boundary_json, overrides the generated defaults."
}

variable "project_boundary_json" {
  type        = string
  default     = ""
  description = "A custom project boundary document. With platform_boundary_json, overrides the generated defaults."
}

variable "create_data_key" {
  type        = bool
  default     = true
  description = "Create the customer data key and alias/<name_prefix>-<environment>-data."
}

variable "create_apps_key" {
  type        = bool
  default     = true
  description = "Create the key that encrypts apps' settings, and alias/<name_prefix>-<environment>-apps."
}

variable "data_key_deletion_window_days" {
  type        = number
  default     = 30
  description = "The data key's deletion window, 7–30 days."
  validation {
    condition     = var.data_key_deletion_window_days >= 7 && var.data_key_deletion_window_days <= 30 && floor(var.data_key_deletion_window_days) == var.data_key_deletion_window_days
    error_message = "data_key_deletion_window_days must be a whole number from 7 to 30."
  }
}

variable "create_zone" {
  type        = bool
  default     = false
  description = "Create a delegated public hosted zone for the platform domain."
}

variable "zone_name" {
  type        = string
  default     = ""
  description = "The delegated zone's name, which becomes the main stack's app_domain. Required with create_zone."
}

variable "parent_zone_id" {
  type        = string
  default     = ""
  description = "The parent hosted zone that receives the NS record. Required with create_zone."
}

variable "service_linked_roles" {
  type        = set(string)
  default     = []
  description = "Service-linked roles to create, from elasticloadbalancing, rds, lambda, cloudfront-logger and cloudfront-vpc. Name only those missing from the account (aws iam list-roles --path-prefix /aws-service-role/); they are account-wide."
  validation {
    condition     = alltrue([for r in var.service_linked_roles : contains(["elasticloadbalancing", "rds", "lambda", "cloudfront-logger", "cloudfront-vpc"], r)])
    error_message = "service_linked_roles may contain only elasticloadbalancing, rds, lambda, cloudfront-logger and cloudfront-vpc."
  }
}

variable "tags" {
  type        = map(string)
  default     = {}
  description = "Tags for every bootstrap resource. app2it:installation is added by the module where it is safe; don't set it here."
  validation {
    condition     = !contains([for k in keys(var.tags) : lower(k)], "app2it:installation")
    error_message = "Don't set app2it:installation in tags: the installer grant manages resources that carry it, and the module adds it only where that grants nothing."
  }
}
