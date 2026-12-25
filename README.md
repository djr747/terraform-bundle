# terraform-bundle

[![CI](https://github.com/djr747/terraform-bundle/actions/workflows/ci.yml/badge.svg)](https://github.com/djr747/terraform-bundle/actions/workflows/ci.yml)
[![Release](https://github.com/djr747/terraform-bundle/actions/workflows/release.yml/badge.svg)](https://github.com/djr747/terraform-bundle/actions/workflows/release.yml)

A standalone, maintained fork of HashiCorp's historical `tools/terraform-bundle`
CLI (extracted from the Terraform `v0.15.5` monorepo).

`terraform-bundle` creates "bundle archives" — zip files that contain a pinned
Terraform binary alongside a curated set of provider plugins.  These bundles
are the standard way to supply Terraform and providers to environments that
cannot reach the public registry at runtime (air-gapped systems, locked-down
Terraform Enterprise instances, etc.).

---

## Table of contents

- [Supported platforms](#supported-platforms)
- [Installation](#installation)
- [Usage](#usage)
- [Configuration format](#configuration-format)
- [Examples](#examples)
- [Custom providers](#custom-providers)
- [Installing a bundle in Terraform Enterprise](#installing-a-bundle-in-terraform-enterprise)
- [Build from source](#build-from-source)
- [Running tests](#running-tests)
- [CI/CD](#cicd)

---

## Supported platforms

Pre-built binaries for the following platforms are published on the
[Releases](https://github.com/djr747/terraform-bundle/releases) page.

| OS      | Architecture          |
|---------|-----------------------|
| Linux   | amd64, arm64, arm, 386 |
| macOS   | amd64, arm64           |
| Windows | amd64, 386             |
| FreeBSD | amd64                  |

---

## Installation

Download the binary for your platform from the
[Releases](https://github.com/djr747/terraform-bundle/releases) page, extract
the zip, and place the binary on your `PATH`.

Verify the checksum using the `SHA256SUMS` file published with each release:

```bash
sha256sum --check terraform-bundle_<version>_SHA256SUMS
```

---

## Usage

```text
terraform-bundle [-version] package [options] <config-file>

Options:
  -version          Print the terraform-bundle version and exit
  -os=<name>         Target operating system (default: current OS)
  -arch=<name>       Target CPU architecture (default: current arch)
  -plugin-dir=<path> Directory containing locally-built provider plugins
                     (default: ./.plugins)
```

Release builds inject the version from the `VERSION` manifest at compile time
(see "Build from source"); unversioned local builds report `dev`.

Build a bundle for the current platform:

```bash
terraform-bundle package my-bundle.hcl
```

Build a bundle targeting Terraform Enterprise (Linux / amd64):

```bash
terraform-bundle package -os=linux -arch=amd64 my-bundle.hcl
```

The resulting zip file is named:

```
terraform_<version>-bundle<YYYYMMDDHH>_<os>_<arch>.zip
```

---

## Configuration format

Create an HCL file that declares the Terraform version and the providers to
include.

```hcl
terraform {
  # Exact version required.
  version = "1.9.8"
}

providers {
  # Official registry provider – fetches the newest 5.x release.
  aws = {
    versions = ["~> 5.0"]
  }

  # Multiple constraints add multiple provider versions to the same archive,
  # useful when workspaces need to migrate gradually.
  kubernetes = {
    versions = ["~> 3.0", "~> 4.0"]
  }

  # Custom / internal provider with a specific source address.
  # The binary must exist under the -plugin-dir directory.
  myprovider = {
    versions = ["1.2.3"]
    source   = "example.com/myorg/myprovider"
  }
}
```

### `terraform` block

| Field     | Required | Description                                     |
|-----------|----------|-------------------------------------------------|
| `version` | yes      | Exact Terraform version to include (≥ 0.13.0). |

### `providers` block

Each key is a provider short name.  The value is an object with:

| Field      | Required | Description                                                      |
|------------|----------|------------------------------------------------------------------|
| `versions` | yes      | List of version constraints.  Each resolves independently.      |
| `source`   | no       | Full provider source (`namespace/type` or `host/namespace/type`). Defaults to `registry.terraform.io/hashicorp/<name>`. |

---

## Examples

Ready-to-use configuration files are in the [`examples/`](examples/) directory:

| File | Description |
|------|-------------|
| [`examples/minimal.hcl`](examples/minimal.hcl) | Terraform core binary only, no providers. |
| [`examples/aws-enterprise.hcl`](examples/aws-enterprise.hcl) | AWS + null + random; typical for TFE deployments. |
| [`examples/multi-cloud.hcl`](examples/multi-cloud.hcl) | AWS, Azure, GCP, Kubernetes, and utilities. |
| [`examples/custom-provider.hcl`](examples/custom-provider.hcl) | Mixing an internal provider with an official one. |

Build the AWS Enterprise bundle for TFE:

```bash
terraform-bundle package -os=linux -arch=amd64 examples/aws-enterprise.hcl
```

---

## Custom providers

To include a locally-built provider, place the binary under the `.plugins`
directory (or the path passed to `-plugin-dir`) using this layout:

```
.plugins/
└── <host>/
    └── <namespace>/
        └── <type>/
            └── <version>/
                └── <os>_<arch>/
                    └── terraform-provider-<type>
```

For a provider with `source = "example.com/myorg/myprovider"` and
`versions = ["1.2.3"]` targeting `linux_amd64`:

```
.plugins/example.com/myorg/myprovider/1.2.3/linux_amd64/terraform-provider-myprovider
```

See [`examples/custom-provider.hcl`](examples/custom-provider.hcl) for a
complete example.

---

## Installing a bundle in Terraform Enterprise

1. Build for `linux/amd64`:

   ```bash
   terraform-bundle package -os=linux -arch=amd64 my-bundle.hcl
   ```

2. Compute the SHA-256 checksum:

   ```bash
   sha256sum terraform_<version>-bundle*_linux_amd64.zip
   ```

3. In the TFE admin console click **Add Terraform Version** and fill in:
   - **Version**: the bundle version string (e.g. `1.9.8-bundle2026041622`)
   - **URL**: where you have hosted the zip file
   - **SHA-256 Checksum**: the value from step 2

---

## Build from source

```bash
git clone https://github.com/djr747/terraform-bundle.git
cd terraform-bundle

# Development build (reports version "dev")
go build -o terraform-bundle .

# Release-style build (binary self-reports the VERSION manifest value)
go build -trimpath -ldflags="-s -w -X main.bundleVersion=v$(cat VERSION)" -o terraform-bundle .
```

Cross-compile for a specific platform:

```bash
GOOS=linux GOARCH=amd64 go build -o terraform-bundle_linux_amd64 .
```

---

## Running tests

Unit tests (no network required):

```bash
go test ./...
```

Integration tests (requires outbound network access to
`releases.hashicorp.com` and `registry.terraform.io`):

```bash
TF_ACC=1 go test -v -timeout 15m -run TestIntegration_ ./...
```

---

## CI/CD

| Workflow | Trigger | What it does |
|----------|---------|--------------|
| [CI](.github/workflows/ci.yml) | Every push / PR | Unit tests + cross-compile matrix build; release-readiness gate on PRs targeting `main` |
| [CI (integration)](.github/workflows/ci.yml) | Push to any branch or PR with `run-integration` label | Full bundle-build integration tests (`TF_ACC=1`) |
| [Release](.github/workflows/release.yml) | `VERSION` change merged to `main`, or manual dispatch | Validate version + CHANGELOG, unit tests, cross-compile, create the git tag, publish GitHub Release with SHA-256 checksums |
| [Merge main to develop](.github/workflows/merge-main-to-develop.yml) | Push to `main` | Fast-forward `develop` to `main` |

## Releasing

Releases are cut by merging a version bump — never by pushing a tag by hand.
The process mirrors the `edtw`/`koir` repositories:

1. On a branch off `develop`, update the `VERSION` file (plain SemVer, e.g.
   `0.2.0`) and add a matching unique, non-empty `## [0.2.0] - YYYY-MM-DD`
   section to `CHANGELOG.md`.
2. Open a PR `develop` → `main`. The `release-readiness` CI job validates the
   inputs up front: SemVer version, unique non-empty CHANGELOG section, and no
   existing tag. PRs that don't change `VERSION` skip validation.
3. Merge. The Release workflow then validates the version again, runs unit
   tests, cross-compiles all platforms, creates the `vX.Y.Z` tag, and publishes
   the GitHub Release with per-platform archives, per-file checksums, and a
   combined `SHA256SUMS`. Release notes come from the CHANGELOG section.

The `vX.Y.Z` tag is a byproduct of the release run; tags pushed by hand produce
no release. `workflow_dispatch` on the Release workflow (with an explicit
version) is the manual fallback for completing or re-cutting a release; runs are
idempotent — an existing tag is reused, and an already-published version is
skipped as a no-op.
