# Nice Day Cloud on AWS (Terraform / OpenTofu). Same shape as
# deploy/aws/cloudformation.yaml. Configure your own backend (encrypted S3
# state): state holds the generated database passwords.
terraform {
  required_version = ">= 1.6"
  required_providers {
    aws    = { source = "hashicorp/aws", version = ">= 5.80, < 7.0" }
    random = { source = "hashicorp/random", version = "~> 3.6" }
  }
}

provider "aws" {
  default_tags {
    tags = { app = "niceday-cloud", stack = var.name }
  }
}
