# minimal.hcl – Terraform core only, no provider plugins.
#
# Useful when you need to ship the terraform binary itself but resolve
# providers separately (e.g. via a mirror already present on the target host).
#
# Usage:
#   terraform-bundle package -os=linux -arch=amd64 examples/minimal.hcl

terraform {
  # Pin to an exact version.
  version = "1.9.8"
}

# No providers block – the resulting bundle will contain only the
# terraform binary at the root of the archive.
