# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [1.1.0] - 2026-12-30

### Added

- Package OpenTofu from an `opentofu` block using its official release archives
  and default provider registry.
- Add Terraform and OpenTofu examples with offline `init` and `plan` tests for
  both bundles.

### Changed

- Update the Go toolchain and module lock, pin the Snyk CLI version, and run
  both Snyk scans in the configured organization.
- Add links to coverage, maintainability, duplication, and code scanning reports.

### Fixed

- Pin release builds and recovery to the validated commit. Verify the archives
  and stage all assets before publishing direct download and checksum links.
- Keep `-plugin-dir` overrides local to the invocation and reject null versions
  in bundle configuration.

### Security

- Override the vulnerable transitive Goldmark version with v1.8.8 (CVE-2026-5160).
- Restrict registry and archive requests to direct HTTPS connections to public
  addresses. Apply the same policy to redirects and check the resolved address
  at connection time (CWE-918).
- Confine ZIP extraction and local provider lookup to their respective roots.
  Reject unsafe ZIP names, special files and duplicate file entries (CWE-23).
- Stage the output ZIP before moving it into place so a failed write leaves no
  partial bundle and an existing output symlink is never followed.

## [1.0.0] - 2026-12-24

### Added

- `VERSION` manifest drives releases: merging a version bump to `main` cuts
  the release (the git tag and GitHub Release are pipeline byproducts; manual
  tag pushes no longer produce releases). See README "Releasing".
- `release-readiness` CI gate validates VERSION + CHANGELOG + tag state on
  pull requests targeting `main`.
- `merge-main-to-develop` workflow fast-forwards `develop` after `main` moves.
- Snyk Code (SAST) scan in CI: static analysis of the source tree with
  findings logged in the job, uploaded as SARIF to code scanning, and
  summarised as an in-place PR comment. Report-only on pull requests;
  blocks pushes at the high-severity threshold — same semantics as the
  dependency scan. Consumes Snyk Code quota only; open-source
  (dependency) scans are unchanged.
- `terraform-bundle -version` reports the release version, injected at build
  time from the VERSION manifest via ldflags.
- End-to-end integration test (`TestIntegration_BundleUsable`) proving a
  produced bundle is usable offline: package, extract, execute the bundled
  terraform binary, then `init -plugin-dir` + `plan` against the bundled
  provider with the registry unreachable.

### Changed

- Version series moves to an independent `1.x` line. The fork originated from
  HashiCorp's `tools/terraform-bundle` (Terraform v0.15.5 era); the earlier
  `0.1.x` releases sorted below that lineage, misrepresenting the fork's
  provenance. `1.0.0` supersedes them.
- Consolidated dependabot bumps (supersedes PRs #3–#9): hcl/v2 v2.24.0 →
  v2.26.0 and go-cty v1.18.1 → v1.20.1 (currency-only; OSV-clean at the
  target pins, plus one new indirect dep go-textseg/v17 v17.0.1, also
  OSV-clean), and SHA-pinned every GitHub Action in ci.yml/release.yml to
  its latest stable release — checkout v7.0.1, setup-go v7.1.0,
  upload-artifact v7.0.2, download-artifact v8.0.2, action-gh-release
  v3.0.6, codeql upload-sarif v4.39.7 — no mutable tag refs remain.

### Fixed

- Release workflow hardening from PR review: version-change detection now
  compares the VERSION manifest across the full push range (before → after
  SHAs) instead of only the last commit, so multi-commit pushes, rebase
  merges, and range pushes that bump VERSION earlier in the range still cut
  the release.
- Recovery re-cuts now build the tagged commit: when `vX.Y.Z` already exists
  (e.g. re-run after a failed publication, with `main` advanced since), every
  downstream job checks out the tagged commit, so published binaries always
  match the release's source.
- `merge-main-to-develop` ahead-count comparison fixed: `git rev-list --count
  ... > 0` was shell redirection to a file named `0` (always true); now a real
  `-gt 0` test.
- Checksum merge step uses a `./`-prefixed glob (SonarCloud S6573).
- Security hardening of untrusted-input paths: provider-source host
  segments are now validated (dot-separated labels, optional numeric
  port) — a host like `..` could traverse out of the bundle's plugin
  directory; `-os`/`-arch` flag values are restricted to lowercase
  alphanumerics for the same reason; extracted zip entries keep
  permission bits only (setuid/setgid/sticky bits embedded in an
  archive are no longer propagated).

## [0.1.1] - 2026-12-24

### Security

- Bumped the Go toolchain directive from 1.26.2 to 1.26.12, clearing the open
  Go toolchain advisories (cgo code execution, checksum-bypass, sumdb fixes).
- Bumped `golang.org/x/mod` from 0.35.0 to 0.44.0 (GO-2026-6179, GO-2026-6180).
- Bumped `golang.org/x/text` from 0.36.0 to 0.45.0 (GO-2026-5970, GO-2026-6629);
  `govulncheck` now reports no reachable vulnerabilities.
- Pinned the Snyk CI action to an immutable commit SHA (v1.0.0).

### Fixed

- Repaired `.github/dependabot.yml`: an empty `package-ecosystem` had silently
  disabled all dependency update checks. Restored the `gomod` and
  `github-actions` ecosystems.

## [0.1.0] - 2026-04-17

### Added

- Initial pre-release: standalone fork of HashiCorp's `tools/terraform-bundle`
  CLI with the full `package` command set and cross-platform release builds.