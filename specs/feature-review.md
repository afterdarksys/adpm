# ADPM feature review

Reviewed December 14, 2026 against the Go CLI and bundled installer sources.
This is a feature inventory and gap review, not a full security audit.

## Logging and storage

Configurable JSON Lines command logging is now available via `logging.file`,
`ADPM_LOG_FILE`, and `--log-file`; see [file logging](configuration.md#file-logging).
There is no built-in syslog or journald action sink. CLI output can be collected
by a service manager or external logging wrapper, but that is not structured
ADPM audit logging. Repository refresh/search/list do not append package lifecycle
history events. History is not a complete record of every command or failure.

ADPM has a file-backed state database, not SQLite or a database server:

| Data | Location relative to the database directory |
| --- | --- |
| Durable lifecycle/build event history | `history.jsonl` |
| Current installed package records | `installed/<package>.json` |
| Managed-file ownership | `owners.json` |
| Build records | `builds/<package>/<version>/<checksum>.json` |
| Pending transaction recovery journal | `transaction/journal.json` |
| Repository metadata and downloaded archives | `repository-cache/` |
| Native package observations | `rpm/snapshot.json`, `pacman/snapshot.json` |

The normal default is `~/.local/share/adpm`; `database` in configuration,
`ADPM_DB`, and supported `--db` flags select another location. System installs
use `/var/lib/adpm`; target-root installs use `ROOT/var/lib/adpm`. Read history
for a system installation explicitly with `adpm history --db /var/lib/adpm`.

History appends are locked and synced to disk. Recovery journals protect ADPM
managed files and ledgers and are retired after successful transactions. They
are not retained as permanent audit logs. A pending transaction blocks further
mutations until recovery. Arbitrary external effects of hooks are not rolled back.
The history is locally writable by its owner, not tamper-evident, and no built-in
rotation/retention policy was found.

Implementation: `internal/state/state.go`, `internal/install/transaction.go`,
`internal/install/install.go`, and `internal/cmd/state.go`.

## Native system databases and derived caches

| Operation | Current behavior |
| --- | --- |
| Install an `.adpm` archive | Updates ADPM's ledger and ownership records; does not register the package in RPM/dpkg/pacman |
| `adpm rpm install/upgrade/remove` | Invokes DNF/YUM, which manages its native database; refreshes ADPM's observation afterward |
| `adpm pacman install/upgrade/remove` | Invokes pacman, which manages its native database; refreshes ADPM's observation afterward |
| `rpm sync` / `pacman sync` | Observes native state; does not adopt packages as ADPM-owned |
| Starlark `sys.packages` | Delegates to detected apt, DNF, YUM, pacman, brew, or apk tools when execution is enabled |
| `.adpm` system cache maintenance | No automatic trigger framework found for ldconfig, MIME/icon/desktop caches, depmod, initramfs, or systemd daemon reload |

Explicit install hooks can invoke appropriate system tools. The package author
must account for the target root, available tools, failures, and external side
effects. Native package manager operations retain that manager's own triggers.
Converting a native package into ADPM does not automatically port its lifecycle
semantics. See the conversion and hook limitations in README.md.

Implementation: `internal/cmd/rpm.go`, `internal/cmd/pacman.go`,
`internal/sysscript/sys_packages_containers.go`, and `internal/install/`.

## Features present

- Package build, inspection, validation, format conversion, and platform merging.
- Source-build recipes with host prepare/build/check/install phases, checksum-pinned
  archives, staged payloads, retained logs, and checked build requirements. See
  [source builds](source-builds.md); isolated builders remain future work.
- Dependency resolution, signed remote catalogs, archive hashes, explicit offline
  operation, scoped repository trust, and catalog replay protection.
- Recoverable install/remove/upgrade/rollback, file ownership tracking, and
  configuration-file conflict handling.
- Installed security advisory checks, package scanning, permission auditing and
  repair, and local diagnostics.
- Native RPM and pacman inventory, configuration drift, and explicit operations.
- Configured repository list/search, metadata refresh, local cache snapshots,
  and a cron wrapper added in this change. Publisher indexing uses `repo generate`.

## Recommended next work

1. Extend the implemented command start/result logging with an optional syslog
   sink and package-level audit correlation. Command logs now use invocation IDs,
   exclude raw arguments/error text, and report unavailable destinations.
2. Add declared, deduplicated system maintenance triggers with target-root
   handling, ordering, failure reporting, and retry state. Run each trigger once
   for a package transaction; document which effects cannot be rolled back.
3. Add cache status/age reporting and safe cleanup that preserves catalog replay
   high-water marks. Define history retention separately from recovery journals.
4. Add repository configuration editing commands. `adpm config` now supports
   show/verify, distribution detection, new-file generation, and saved import
   provenance. Repository entries are still edited in YAML; whole-list replacement
   precedence must remain visible to users.
5. Harden publisher automation: `repo generate` currently writes the index before
   signing, and skips unreadable/invalid archives with warnings. Add staged
   publication and a strict failure mode before treating it as unattended release
   automation. Existing documentation recommends atomic release-directory swaps.

These recommendations are not implemented by the repository-discovery change.
