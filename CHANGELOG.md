# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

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