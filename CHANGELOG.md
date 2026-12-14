# Changelog

## Package maintenance and installed security advisories

- Preserve and merge declared configurations, retaining `.adpmnew` proposals on conflict.
- Support version-scoped package replacements, runtime-cycle unpack/configure phases, and atomic package-set removal.
- Journal removal, rollback, and prior rollback snapshots; flush managed changes before commit.
- Generate architecture-qualified ELF SONAME/interpreter dependencies without executing package binaries.
- Add `adpm security` with OSV/Arch matching, native Linux inventory, CISA KEV enrichment, cached/offline reports, and source-confirmed zero-day filters.
- Retain upstream advisory/SBOM identities, including original converted Arch versions and versioned Python-wheel PURLs.
- Add prepared-root burn-in and process-interruption recovery tests.

## Security policy milestone

- Add root-owned installation policy for signatures, scans, hook denial, and approved repository signers.
- Reject replayed versioned catalogs and authenticate CLI update checks.
- Report scanner failures and unknown coverage explicitly; enforce findings before installation hooks.
- Verify direct-install archives from private staged copies.
- Document activation and limits in `specs/security-policy.md`.

All notable changes to ADPM will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added
- Authenticated HTTPS repository installs with expiring Ed25519 catalogs, SHA-256 archive caching, explicit offline reuse, and configured `--repo @name` selection
- Ed25519 catalog signing through `repo generate --sign --key FILE --expires UTC`
- Remote dependency-install tests covering authentication, tampering, interrupted downloads, unsafe redirects, and offline cache reuse
- Linux/macOS build and troubleshooting guides
- Arch `.pkg.tar.xz`/`.pkg.tar.zst` conversion with metadata and native install-script preservation
- Native RPM and pacman snapshots, watch mode, update checks, configuration drift reports, and guarded vendor-config acceptance
- Pacman-backed Starlark package operations with full-system upgrades and isolated update checks
- Strict archive permission validation and `adpm permissions [package] --json --repair`, with installed mode/ownership/content baselines, guarded repair, and history events
- Trusted database/destination checks, hard-link-safe file replacement, and validated rollback permission metadata
- `adpm owns [path...]` reports which installed package owns a file
- Ed25519 package signatures (`adpm key`, `adpm sign`, `adpm verify`) checked against trusted public keys in `/etc/adpm/keys` and `~/.adpm/keys`
- `/etc/adpm/adpm.cfg` keys for trusted Ed25519 keys, command defaults, and repository locations used by `adpm update`
- Public `adpm <command> [options]` CLI for After Dark Systems Package Manager
- Bidirectional RPM, DEB, TGZ, BPM, ADPM, and CPIO conversion
- `inspect`, `validate`, and multi-platform `merge` commands
- Dependency constraint checks during install and upgrade
- Secure native tar and CPIO extraction with traversal protection
- Recursive ELF/Mach-O dependency detection and non-system library bundling
- Linux `patchelf` RPATH and macOS `install_name_tool` relocation
- Builder unit, conversion-matrix, and installer lifecycle test suites
- Initial ADPM package manager implementation
- `adpm-build.py` - Package builder script
- `adpm-install.sh` - Package installer script
- `make-self-extracting.sh` - Self-extracting installer creator
- Support for multi-platform binary distribution (darwin-arm64, darwin-x86_64, linux-x86_64, linux-aarch64)
- cpio.bz2 archive format for package distribution
- META.json package metadata format
- Python wheel bundling support
- Example build script for iCloud CLI
- Comprehensive documentation (README.md, ADPM_SPEC.md)

### Homage
- Dedicated to Todd Bennett III and the unixeng team for their Unix wisdom

## [0.1.0] - TBD

Initial release (planned)
