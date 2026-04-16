# aws-enterprise.hcl – A bundle for AWS-centric Terraform Enterprise
# environments that cannot reach the public Terraform registry at runtime.
#
# Includes a pinned AWS provider and the null/random helpers that most
# Terraform configurations pull in transitively.
#
# Build for the platform that Terraform Enterprise runs on:
#   terraform-bundle package -os=linux -arch=amd64 examples/aws-enterprise.hcl
#
# Then upload the resulting .zip to TFE/TFC as a custom Terraform version.

terraform {
  version = "1.9.8"
}

providers {
  # AWS provider – include the two latest patch releases in the 5.x series
  # so that configurations with either constraint can resolve without a
  # network call.
  aws = {
    versions = ["~> 5.0"]
  }

  # These two are present in virtually every workspace.
  null = {
    versions = ["~> 3.0"]
  }

  random = {
    versions = ["~> 3.0"]
  }
}
