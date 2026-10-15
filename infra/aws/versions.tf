terraform {
  required_version = ">= 1.10"

  # Shared, durable state (created outside this configuration with the AWS
  # CLI: versioned, AES256, public access blocked, TLS only, 90-day history).
  # use_lockfile takes an S3 lock object, so no DynamoDB table is needed.
  backend "s3" {
    bucket       = "appit-tfstate-123456789012"
    key          = "appit/dev/terraform.tfstate"
    region       = "us-east-1"
    encrypt      = true
    use_lockfile = true
  }

  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
  }
}

provider "aws" {
  region = var.region

  default_tags {
    tags = {
      "appit:managed-by"  = "terraform"
      "appit:environment" = var.environment
    }
  }
}
