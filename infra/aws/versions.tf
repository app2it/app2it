terraform {
  required_version = ">= 1.10"

  # Shared, durable state in S3. The backend is a partial configuration: each
  # installation and environment supplies its own bucket, key and region with
  # `terraform init -backend-config=<env>.tfbackend`, a file written by
  # scripts/bootstrap-state.sh. use_lockfile takes an S3 lock object, so no
  # DynamoDB table is needed.
  backend "s3" {}

  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
  }
}

provider "aws" {
  region              = var.region
  allowed_account_ids = [var.account_id]

  default_tags {
    tags = {
      "app2it:managed-by"   = "terraform"
      "app2it:environment"  = var.environment
      "app2it:installation" = local.name
    }
  }
}
