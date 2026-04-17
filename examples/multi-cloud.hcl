# multi-cloud.hcl – A bundle covering AWS, Azure, and GCP alongside the
# common Terraform utility providers.
#
# Intended for organisations that run workloads across multiple cloud
# providers and want a single, versioned bundle to distribute to all their
# Terraform Enterprise workspaces.
#
# Build for TFE (linux/amd64):
#   terraform-bundle package -os=linux -arch=amd64 examples/multi-cloud.hcl
#
# Including multiple version constraints for the same provider adds BOTH
# the newest matching release for each constraint to the archive, giving
# configurations a choice when migrating between major versions.

terraform {
  version = "1.9.8"
}

providers {
  aws = {
    versions = ["~> 5.0"]
  }

  azurerm = {
    versions = ["~> 3.0"]
  }

  google = {
    versions = ["~> 5.0"]
  }

  # Include both the 3.x and 4.x series of the kubernetes provider so
  # that teams upgrading can co-exist in the same workspace pool.
  kubernetes = {
    versions = ["~> 3.0", "~> 4.0"]
  }

  null = {
    versions = ["~> 3.0"]
  }

  random = {
    versions = ["~> 3.0"]
  }

  template = {
    versions = ["~> 2.0"]
  }
}
