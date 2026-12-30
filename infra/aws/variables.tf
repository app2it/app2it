variable "region" {
  description = "AWS region. Lambda Web Functions launched only in these regions (October 2026)."
  type        = string
  default     = "us-east-1"

  validation {
    condition     = contains(["us-east-1", "us-east-2", "us-west-2", "ap-northeast-1", "eu-west-1"], var.region)
    error_message = "Lambda Web Functions are available in us-east-1, us-east-2, us-west-2, ap-northeast-1, and eu-west-1."
  }
}

variable "account_id" {
  description = "AWS account this environment belongs to. Terraform refuses to run with credentials for any other account."
  type        = string

  validation {
    condition     = can(regex("^[0-9]{12}$", var.account_id))
    error_message = "account_id must be a 12-digit AWS account ID."
  }
}

variable "name_prefix" {
  description = "Prefix for resource names."
  type        = string
  default     = "app2it"
}

variable "database_name_prefix" {
  description = "Starts the names of the metadata database, its roles and every project database (\"<prefix>_control_plane\", \"<prefix>_<project ID>\"). Keep the prefix an installation was created with: changing it would replace the database cluster."
  type        = string
  default     = "app2it"
  validation {
    condition     = can(regex("^[a-z][a-z0-9]{0,15}$", var.database_name_prefix))
    error_message = "database_name_prefix must be a lowercase letter followed by up to 15 lowercase letters or digits."
  }
}

variable "function_prefix" {
  description = "Starts project Web Function names. Keep the prefix an installation was created with: changing it would strand its apps."
  type        = string
  default     = "app2it-"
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

variable "enable_databases" {
  type        = bool
  default     = false
  description = "Provision the shared private database and Lambda network connector."
}
variable "database_engine" {
  type        = string
  default     = "aurora"
  description = "aurora, or postgres for one small RDS for PostgreSQL instance, which costs about $14 a month instead of about $46 but doesn't scale by itself. Choose before the first apply: changing it later makes a new, empty database."
  validation {
    condition     = contains(["aurora", "postgres"], var.database_engine)
    error_message = "Use aurora or postgres."
  }
}
variable "database_storage_gib" {
  type        = number
  default     = 20
  description = "Disk of a postgres database. AWS adds space by itself when it runs low, up to five times this. Aurora's storage needs no size."
  validation {
    condition     = var.database_storage_gib >= 20 && floor(var.database_storage_gib) == var.database_storage_gib
    error_message = "Use a whole number of GiB, at least 20."
  }
}
variable "database_vpc_cidr" {
  type    = string
  default = "10.42.0.0/16"
}
variable "database_engine_version" {
  type    = string
  default = "18.6"
}
variable "database_min_capacity" {
  type    = number
  default = 0.5
  validation {
    condition     = var.database_min_capacity >= 0.5 && var.database_min_capacity <= var.database_max_capacity
    error_message = "Capacity must be at least 0.5 ACU and no larger than the maximum."
  }
}
variable "database_max_capacity" {
  type    = number
  default = 16
}
variable "database_instance_class" {
  type        = string
  default     = "db.serverless"
  description = "Database instance class. On Aurora, db.serverless scales between the capacity limits; a fixed class such as db.t4g.medium costs less for a small, steady installation (dev). With database_engine postgres, the default means db.t4g.micro."
  validation {
    condition     = can(regex("^db\\.[a-z0-9]+\\.[a-z0-9]+$", var.database_instance_class)) || var.database_instance_class == "db.serverless"
    error_message = "Use db.serverless or an instance class such as db.t4g.medium."
  }
}
variable "database_apply_immediately" {
  type        = bool
  default     = false
  description = "Apply writer changes such as the instance class now (a short outage) instead of in the next maintenance window."
}
variable "database_deletion_protection" {
  type    = bool
  default = true
}
variable "enable_database_nat" {
  type        = bool
  default     = true
  description = "Outbound internet for the host, builds and VPC-connected apps, through one NAT gateway or a NAT instance (database_nat_instance_type)."
}
variable "enable_secrets_endpoint" {
  type        = bool
  default     = true
  description = "Interface endpoint for Secrets Manager in three zones (about $22 a month). Set false to reach Secrets Manager through NAT instead; requires enable_database_nat."
  validation {
    condition     = var.enable_secrets_endpoint || var.enable_database_nat
    error_message = "Without the Secrets Manager endpoint, enable_database_nat must be true so the host can reach Secrets Manager."
  }
}

variable "enable_routing" {
  type        = bool
  default     = false
  description = "Provision the wildcard CloudFront distribution and platform DNS."
}
variable "app_domain" {
  type        = string
  description = "One platform domain for all projects (apps at <slug>.<app_domain>, the API at api.<app_domain>); no per-project custom domains. Required."
  validation {
    # ACM limits a certificate's first name ("*.<app_domain>") to 64
    # characters. The route function embeds the domain and must stay within
    # CloudFront's 10 KB limit; pkg/router/edge_size_test.go reads this bound.
    condition     = length(var.app_domain) <= 62
    error_message = "app_domain must be at most 62 characters."
  }
}
variable "app_hosted_zone_id" {
  type        = string
  default     = ""
  description = "Route 53 public hosted zone for app_domain, delegated by its registrar."
}
