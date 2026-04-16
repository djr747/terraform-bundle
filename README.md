# terraform-bundle

This repository contains a standalone fork of HashiCorp Terraform's historical `tools/terraform-bundle` CLI (from the Terraform `v0.15.5` era), maintained independently so dependency and security updates can continue.

## Build

```bash
go build ./...
```

## Test

```bash
go test ./...
```

## Usage

```bash
terraform-bundle package [options] <config-file>
```

Example config:

```hcl
terraform {
  version = "1.8.5"
}

providers {
  aws = {
    versions = ["~> 5.0"]
  }
}
```
