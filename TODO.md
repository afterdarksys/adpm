# TODO

## Distro Package Management
- [x] Arch XZ/Zstandard package conversion with native metadata/script preservation and pacman inventory/configuration tracking
- [x] Native RPM inventory, configuration drift and orphan tracking, update checks, polling, and explicit backed-up configuration acceptance
- [x] Offline catalog resolution with backtracking, version ranges, providers, and conflicts
- [x] Multi-package install plans and recoverable managed-file transactions
- [x] Persist dependency metadata and protect dependents during lifecycle operations
- [x] Declare build-only requirements separately from runtime requirements
- [x] [Remote artifact fetching and authenticated repository catalogs](specs/remote-repositories.md)
  - [x] HTTPS installs with expiring trusted Ed25519 catalogs and bounded downloads
  - [x] Atomic SHA-256 archive cache, explicit offline reuse, and pre-install integrity checks
  - [x] Configured repository selection with `--repo @name` and Ed25519 catalog signing
  - [x] Tests for tampering, interrupted downloads, redirects, cache integrity, and offline dependency installs
- [ ] Replayable lockfiles and historical system rollback
- [x] Recipe-driven source compilation, checks, staging, logs, and source fingerprints
- [ ] Isolated builders, build scheduling, and compiler bootstrap stages
- [x] Optional ELF SONAME/provider and interpreter dependency metadata
- [ ] ELF symbol-version constraints and complete loader/ABI validation
- [x] Runtime-cycle unpack/configure phases and explicit version-scoped replacements
- [ ] Pre-dependency scheduling and distro-scale solver benchmarks

## Core Features
- [x] Multi-platform merge tool to combine separate platform builds into single .adpm
- [x] Dependency checks and version constraint detection for installed ADPM packages
- [ ] Delta updates using binary diffs for package updates
- [x] GPG signature and SHA-256 verification for security
- [x] Ed25519 package signatures with trusted keys, command defaults, and repository locations in `/etc/adpm`
- [x] File ownership query (`adpm owns`), equivalent to `rpm -qf`

## Repository & Distribution
- [x] Per-repository signing-key scopes and monotonic catalog replay protection
- [x] Authenticate `adpm update` catalogs using the remote install trust/cache policy
- [ ] Central package repository
- [ ] Auto-build farm for all supported platforms
- [x] Package search and discovery tools for local catalogs
- [x] Installed dependency version conflict detection

## Builder Improvements
- [x] Reusable package/system templates with inheritance, parameters, previews, and locked root assembly
- [ ] Bootable image output and package build-graph scheduling
- [x] Automatic recursive dependency detection for ELF and Mach-O binaries
- [x] RPATH/install-name rewriting for relocated Linux and macOS libraries
- [x] Strip debug symbols option to reduce size
- [x] Compression options (bzip2, gzip, xz, zstd), including modern DEB payload input

## Installer Enhancements

- [x] Permission hardening: reject unsafe archive modes and destination parents
- [x] Installed mode/ownership baselines, JSON audits, and explicit guarded file repair
- [x] Preserve baseline and numeric ownership across upgrade/rollback and target relocation
- [ ] Explicit exceptions for reviewed special modes and shared-writable payloads
- [ ] Native macOS extended ACL auditing and cross-platform ACL/capability policy management
- [x] Uninstall plus one-generation rollback snapshots for upgrades
- [x] Upgrade existing installations
- [x] System-wide installation option
- [x] Package verification before installation

## Documentation
- [ ] Complete API documentation
- [ ] More real-world examples
- [x] [Troubleshooting guide](specs/troubleshooting.md)
- [x] [Platform-specific build guides](specs/platform-builds.md)

## Testing
- [x] Unit tests for builder
- [x] Integration tests for install, upgrade, rollback, dependency, verification, and platform rejection
- [ ] Cross-platform testing automation
- [x] Package validation and inspection tools
- [x] Archive round-trip and traversal-security unit tests
- [x] Portable and native conversion-matrix tests

## Security policy milestone
- [x] Independent root-owned install policy with mandatory Ed25519 signatures, scans, hook denial, and local-source denial
- [x] Repository signing-key scopes and versioned catalog replay protection
- [x] Authenticated CLI update checks sharing the install catalog client
- [x] Explicit scanner findings, unknown coverage, and operational failure outcomes
- [ ] Hook isolation backend and declarative privileged operations
- [ ] Per-package namespace/source binding and delegated signing roles
- [ ] Vulnerability severity rules, expiring exceptions, and scanner database freshness policy
- [ ] Complete bundled-component inventory and installed-package rescanning
- [ ] Provenance enforcement and signed installation receipts

## Maintenance and advisory reporting milestone
- [x] Declared configuration files with conservative three-way merging and retained conflict proposals
- [x] Recoverable package-set removal and per-package rollback
- [x] Preserve existing rollback snapshots on failed upgrades
- [x] Process-interruption recovery tests and repeatable prepared-root burn-in runner
- [x] `adpm security` with installed/SBOM identity matching, OSV and Arch sources, and CISA KEV enrichment
- [x] Native Debian/Ubuntu, conservative Rocky/AlmaLinux, and Arch advisory inventory
- [x] Explicit unknown coverage and organization-supplied zero-day confirmations
- [ ] Full RHEL product-stream, split-RPM, macOS, and Windows native advisory adapters
- [ ] Full OS provisioning after package-management burn-in
