variable "region" {
  description = "AWS region. Lambda Web Functions launched only in these regions (October 2026)."
  type        = string
  default     = "us-east-1"

  validation {
    condition     = contains(["us-east-1", "us-east-2", "us-west-2", "ap-northeast-1", "eu-west-1"], var.region)
    error_message = "Lambda Web Functions are available in us-east-1, us-east-2, us-west-2, ap-northeast-1, and eu-west-1."
  }
}

variable "name_prefix" {
  description = "Prefix for resource names."
  type        = string
  default     = "appit"
}

variable "environment" {
  description = "Environment name, used in resource names and tags (e.g. dev, prod)."
  type        = string
  default     = "dev"
}

variable "force_destroy" {
  description = "Allow `terraform destroy` to delete the artifact bucket even when it contains bundles. Keep false for production."
  type        = bool
  default     = true
}

variable "create_operator_policy" {
  description = "Create an IAM policy with the permissions the control plane (and the real-AWS test) needs, to attach to a user or role."
  type        = bool
  default     = true
}

variable "operator_role_names" {
  description = "Optional IAM role names to attach the operator policy to (e.g. the control plane's instance or task role)."
  type        = list(string)
  default     = []
}

variable "operator_user_names" {
  description = "Optional IAM user names to attach the operator policy to."
  type        = list(string)
  default     = []
}
