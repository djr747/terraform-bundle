# custom-provider.hcl – Demonstrates bundling a locally-built provider binary
# alongside an official provider fetched from the registry.
#
# Useful when your organisation distributes internal providers that are not
# published to any Terraform registry.
#
# Directory layout for the custom provider binary:
#
#   .plugins/
#   └── example.com/
#       └── myorg/
#           └── myprovider/
#               └── 1.2.3/
#                   └── linux_amd64/
#                       └── terraform-provider-myprovider
#
# Build for TFE (linux/amd64) with the default .plugins directory:
#   terraform-bundle package -os=linux -arch=amd64 examples/custom-provider.hcl
#
# Or specify a custom plugin directory:
#   terraform-bundle package -os=linux -arch=amd64 \
#     -plugin-dir=/opt/my-providers examples/custom-provider.hcl

terraform {
  version = "1.9.8"
}

providers {
  # This provider is fetched from the official registry.
  aws = {
    versions = ["~> 5.0"]
  }

  # This provider must exist under the .plugins directory (or the path
  # passed to -plugin-dir).  The source must match the subdirectory path.
  myprovider = {
    versions = ["1.2.3"]
    source   = "example.com/myorg/myprovider"
  }
}
