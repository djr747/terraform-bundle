# terraform-bundle

[![CI](https://github.com/djr747/terraform-bundle/actions/workflows/ci.yml/badge.svg)](https://github.com/djr747/terraform-bundle/actions/workflows/ci.yml)
[![Release](https://github.com/djr747/terraform-bundle/actions/workflows/release.yml/badge.svg)](https://github.com/djr747/terraform-bundle/actions/workflows/release.yml)
[![Quality Gate](https://sonarcloud.io/api/project_badges/measure?project=djr747_terraform-bundle&metric=alert_status)](https://sonarcloud.io/dashboard?id=djr747_terraform-bundle)
[![Maintainability Rating](https://sonarcloud.io/api/project_badges/measure?project=djr747_terraform-bundle&metric=sqale_rating)](https://sonarcloud.io/component_measures?id=djr747_terraform-bundle&metric=sqale_rating)

A standalone, maintained fork of HashiCorp's historical `tools/terraform-bundle`
CLI (extracted from the Terraform `v0.15.5` monorepo).

`terraform-bundle` creates "bundle archives" — zip files that contain a pinned
Terraform or OpenTofu binary alongside a curated set of provider plugins.
Use them to run Terraform or OpenTofu offline or to supply a custom Terraform
version to Terraform Enterprise.

---

## Table of contents

- [Supported platforms](#supported-platforms)
- [Installation](#installation)
- [Usage](#usage)
- [Configuration format](#configuration-format)
- [Examples](#examples)
- [Custom providers](#custom-providers)
- [Using a bundle offline](#using-a-bundle-offline)
- [Installing a bundle in Terraform Enterprise](#installing-a-bundle-in-terraform-enterprise)
- [Build from source](#build-from-source)
- [Running tests](#running-tests)
- [Code quality and security](#code-quality-and-security)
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
[Releases](https://github.com/djr747/terraform-bundle/releases) page using the download links in the release notes. Extract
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
tofu_<version>-bundle<YYYYMMDDHH>_<os>_<arch>.zip
```

The prefix identifies the CLI in the archive. The timestamp uses UTC.

---

## Configuration format

Create an HCL file with exactly one `terraform` or `opentofu` block. Add a
`providers` block to bundle one or more plugins.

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

### Core block

| Block | Required field | Description |
|-------|----------------|-------------|
| `terraform` | `version` | Exact Terraform release version, starting at 0.13.0. |
| `opentofu` | `version` | Exact OpenTofu release version, starting at 1.6.0. Use the published version without the leading `v`. |

```hcl
opentofu {
  version = "1.11.7"
}
```

### `providers` block

Each key is a provider short name.  The value is an object with:

| Field      | Required | Description                                                      |
|------------|----------|------------------------------------------------------------------|
| `versions` | yes      | List of version constraints.  Each resolves independently.      |
| `source`   | no       | Provider source (`namespace/type` or `host/namespace/type`). When omitted, the namespace is `hashicorp` and the type is the provider key. |

---

A source without a hostname uses `registry.terraform.io` for Terraform or
`registry.opentofu.org` for OpenTofu. An explicit hostname overrides that
default. Registry lookups and downloads require direct HTTPS access to public
addresses. For providers on a private network, place the provider binary in
the local plugin directory before running the bundler.

## Examples

Ready-to-use configuration files are in the [`examples/`](examples/) directory:

| File | Description |
|------|-------------|
| [`examples/minimal.hcl`](examples/minimal.hcl) | Terraform core binary only. |
| [`examples/terraform-null.hcl`](examples/terraform-null.hcl) | Terraform with the Null provider. |
| [`examples/opentofu-null.hcl`](examples/opentofu-null.hcl) | OpenTofu with the Null provider. |
| [`examples/aws-enterprise.hcl`](examples/aws-enterprise.hcl) | AWS + null + random; typical for TFE deployments. |
| [`examples/multi-cloud.hcl`](examples/multi-cloud.hcl) | AWS, Azure, GCP, Kubernetes, and utilities. |
| [`examples/custom-provider.hcl`](examples/custom-provider.hcl) | Mixing an internal provider with an official one. |

Build the AWS Enterprise bundle for TFE:

```bash
terraform-bundle package -os=linux -arch=amd64 examples/aws-enterprise.hcl
```

---

Build an OpenTofu bundle for the current platform:

```bash
terraform-bundle package examples/opentofu-null.hcl
```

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

## Using a bundle offline

Extract the ZIP on the target machine. In your configuration directory, run
one of these commands with the absolute path to the extracted bundle:

```bash
/path/to/bundle/terraform init -plugin-dir=/path/to/bundle/plugins
/path/to/bundle/tofu init -plugin-dir=/path/to/bundle/plugins
```

Use the same CLI for subsequent commands. Your configuration must use the
provider source addresses and versions available in the bundle.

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

Integration tests (requires outbound network access to GitHub Releases,
`releases.hashicorp.com`, `registry.terraform.io` and `registry.opentofu.org`).
The suite packages both example bundles and runs each CLI's `init` and `plan`
against the bundled provider with registry access disabled.

```bash
TF_ACC=1 go test -v -timeout 15m -run TestIntegration_ ./...
```

---

## Code quality and security

| Report | Where to find it |
|--------|------------------|
| Unit-test coverage | Open a [CI run](https://github.com/djr747/terraform-bundle/actions/workflows/ci.yml?query=branch%3Amain) to see the total in its summary. Download the `coverage-report` artifact for function-level coverage and the raw Go profile. |
| Quality gate, code smells, and duplication | [SonarQube Cloud dashboard](https://sonarcloud.io/dashboard?id=djr747_terraform-bundle), [maintainability issues](https://sonarcloud.io/project/issues?id=djr747_terraform-bundle&impactSoftwareQualities=MAINTAINABILITY&issueStatuses=OPEN%2CCONFIRMED), and [duplication details](https://sonarcloud.io/component_measures?id=djr747_terraform-bundle&metric=duplicated_lines_density). |
| Security findings | [GitHub code scanning](https://github.com/djr747/terraform-bundle/security/code-scanning) and the Snyk Open Source and Snyk Code jobs in [CI](https://github.com/djr747/terraform-bundle/actions/workflows/ci.yml). |

The Snyk jobs use the repository's `SNYK_TOKEN` secret, which needs access
to the organization configured in [CI](.github/workflows/ci.yml).
The Open Source scan tests `go.mod` and uses the repository URL and default
branch to select the monitored target's policies. Pushes to the default
branch also update the [Snyk CLI monitor project](https://app.snyk.io/org/djr747/projects)
using the public repository URL. The Code scan analyzes the
checked-out repository and publishes its SARIF to GitHub. Pull requests report
medium and higher findings. Push scans fail at high severity.

## CI/CD

| Workflow | Trigger | What it does |
|----------|---------|--------------|
| [CI](.github/workflows/ci.yml) | Every push / PR | Unit tests + cross-compile matrix build; release-readiness gate on PRs targeting `main` |
| [CI (integration)](.github/workflows/ci.yml) | Push to any branch or PR with `run-integration` label | Full bundle-build integration tests (`TF_ACC=1`) |
| [Release](.github/workflows/release.yml) | `VERSION` change on `main`, or manual dispatch on `main` | Validate inputs, run unit and integration tests, build and verify all archives, and publish the GitHub Release with direct download links and SHA-256 checksums |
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
3. After CI passes, merge the PR. The Release workflow validates the version
   and changelog, runs `go vet` and both test suites, builds each supported
   platform, and verifies the archives and checksums. It creates the
   `vX.Y.Z` tag, uploads the files to a draft release, and publishes the draft
   when every asset is present. Release notes link each archive and
   checksum and include the matching changelog section.

For recovery, run the Release workflow on `main` with the explicit version.
An existing tag pins the build to its original commit. The version must match
`VERSION` at that commit, or at the dispatch commit for a new tag. The workflow
reuses an existing draft and skips versions that are already published.
