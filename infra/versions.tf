terraform {
  required_version = ">= 1.17"

  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.75"
    }
    random = {
      source  = "hashicorp/random"
      version = "~> 3.9"
    }
  }

  # Bucket name comes from backend.hcl. See docs/deploy.md.
  backend "s3" {
    key          = "payment-books-sync/terraform.tfstate"
    region       = "ap-south-1"
    encrypt      = true
    use_lockfile = true
  }
}

provider "aws" {
  region = var.region

  default_tags {
    tags = { Project = local.name }
  }
}

data "aws_availability_zones" "available" { state = "available" }

locals {
  name = "payment-books-sync"
  port = 8080
}
