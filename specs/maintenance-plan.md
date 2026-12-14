# Package maintenance milestone

Scope: ADPM packages on existing Linux/macOS systems and prepared container/VM
roots. No disk partitioning, bootloader, or bare-metal installer work.

Acceptance goals:
- Explicit config-file declarations retain the previous vendor version, merge
  non-overlapping edits, and preserve local data on conflict/removal.
- Explicit, version-constrained replacements can transfer file ownership within
  one resolved transaction; unrelated ownership collisions remain errors.
- Runtime dependency cycles can be unpacked together before configuration hooks;
  pre-install hooks cannot assume cyclic dependencies are already configured.
- Optional ELF inspection emits architecture-qualified SONAME/interpreter
  capabilities without executing package binaries.
- Removal and rollback use the existing durable recovery journal.
- Process-interruption tests verify restoration of package files and ledgers for
  multi-package upgrades, removal, and rollback.

Security policy stays authoritative. Hooks remain privileged code with external
side effects outside managed-file recovery. Bootable images and whole-system
snapshot rollback are later milestones after package-management burn-in.

Implemented behavior and limitations are documented in
[package maintenance](package-maintenance.md). Installed advisory reporting is
specified in [security advisories](security-advisories.md). Boot validation and
full OS installation remain outside this package-management milestone.
