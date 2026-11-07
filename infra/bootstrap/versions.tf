terraform {
  required_version = ">= 1.10"

  # Partial S3 backend, configured by scripts/tf.sh <env>-bootstrap with the
  # existing <env>.tfbackend bucket and the key <prefix>/<env>/bootstrap.tfstate.
  # This state belongs to the customer admin, never to the installer.
  backend "s3" {}

  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
  }
}

provider "aws" {
  region = var.region

  # No app2it:installation here: the installer grant manages resources that carry
  # it (for example KMS keys), so it is added only where it grants nothing (see
  # local.installation_tags in main.tf).
  default_tags {
    tags = local.default_tags
  }
}
