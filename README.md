ADPM - After Dark Systems Package Manager
=================================

**Homage to Todd Bennett III, unixeng**

A lightweight package manager for bundling complex dependencies (especially C libraries) with Python projects.

For distro bootstrapping, the Go CLI also resolves binary package dependencies from
local or authenticated HTTPS catalogs and installs the selected set transactionally into a target root.
See [dependency resolution](specs/dependency-resolution.md) for usage and current limits.
See [security policy](specs/security-policy.md) for mandatory install controls,
repository key scopes, catalog replay protection, and vulnerability scanning.
See [package maintenance](specs/package-maintenance.md) for configuration merges,
replacements, runtime dependency cycles, ELF dependencies, and recoverable removal.
See [installed security advisories](specs/security-advisories.md) for OSV, CISA KEV,
native inventories, and source-confirmed zero-day reporting.
See [remote repositories](specs/remote-repositories.md) for catalog signing,
HTTPS downloads, verified caching, and offline installs.

See the [platform build guide](specs/platform-builds.md) for Linux/macOS setup
and the [troubleshooting guide](specs/troubleshooting.md) for common failures.

The public executable is `adpm` and every operation follows `adpm <command> [options]`.

```bash
./build.sh
./adpm --help
./adpm inspect package.adpm
./adpm validate package.adpm
./adpm status
./adpm history
```

## Package Conversion

`adpm convert` reads and writes RPM, DEB, Arch (`.pkg.tar.xz` and
`.pkg.tar.zst`), TGZ, BPM, ADPM, raw CPIO,
gzip CPIO, and bzip2 CPIO. `tar.gz` is accepted as an alias for `tgz`.

```bash
adpm convert app.rpm --inpkg rpm --outpkg adpm --output dist/
adpm convert app.adpm --inpkg adpm --outpkg deb --output dist/
adpm convert payload.cpio.gz --inpkg cpio.gz --outpkg tgz --output payload.tgz
adpm convert app.pkg.tar.xz --inpkg arch --outpkg adpm --output dist/
adpm convert app.adpm --inpkg adpm --outpkg arch.xz --output dist/
adpm convert app.adpm --inpkg adpm --outpkg arch.zst --output dist/
```

RPM input requires `rpm2cpio`; RPM and DEB output require `fpm`. BPM has
no universal archive standard, so input is detected as tar or CPIO and ADPM
emits BPM as gzip-compressed SVR4 `newc` CPIO.

Arch input detects compression from the archive bytes. `arch`, `pacman`,
`arch.xz`, `arch.zst`, `pkg.tar.xz`, and `pkg.tar.zst` are accepted format names;
`--outpkg arch` defaults to Zstandard. Reading/writing these formats requires
`xz` or `zstd`; Arch output also requires `bsdtar` to generate `.MTREE`.
Output names include architecture and `pkgrel`. Generic input without a release
gets `-1`. Use `--arch linux-x86_64` (or another Linux target) for generic input
on a non-Linux conversion host. Conversion does not recompile binaries.

Arch input uses `.PKGINFO` for identity, architecture, dependencies, optional
dependencies, provides/conflicts/replacements, and backup declarations. These
native declarations, `.INSTALL`, and the original `.BUILDINFO` are retained in
ADPM's `arch_package` metadata, outside the installed payload. Converting back
to Arch restores the declarations and install script, and regenerates manifests
and conversion build information. Package signatures are not carried across:
converted packages have new bytes and must be signed separately if required.

**Conversion is not automatic lifecycle migration.** ADPM does not enforce
retained Arch dependency constraints, apply pacman's backup rules, or execute
retained `.INSTALL` functions when installing an ADPM archive. Review and port
these declarations before using the converted package as an ADPM replacement.
Installing the native Arch output through pacman uses native dependencies,
scripts, and backup handling. Simple ADPM dependency constraints can be emitted
as Arch dependencies; unsupported compound constraints are rejected.

Arch epochs and arbitrary native version strings remain in the retained metadata.
When an Arch version is incompatible with ADPM's resolver, conversion to ADPM
requires an explicit `--version` mapping. A subsequent conversion back to Arch
uses the retained native identity unless overridden again. An `any` package is
staged for a Linux platform when converted to ADPM; select it with `--arch` when
needed. Native Arch output retains `any` unless overridden.

Platform packages can be combined without rebuilding:

```bash
adpm merge darwin.adpm linux.adpm --output app-universal.adpm
```

## Native Dependency Portability

ADPM can recursively inspect ELF and Mach-O payloads, bundle non-system shared
libraries, and rewrite loader paths on the staged copies:

```bash
adpm build --name app --version 1.0.0 --binaries ./app \
  --detect-dependencies --relocate
```

Linux discovery uses `ldd` with an optional `readelf` fallback; relocation
requires `patchelf`. macOS discovery uses `otool -L`, including `LC_RPATH`
resolution, and relocation uses `install_name_tool`. `adpm validate` rejects a
package whose native-dependency report contains unresolved libraries.

## Local Diagnostics

For installed permission checks and controlled repair, use `adpm permissions`:

```bash
adpm permissions --json
adpm permissions package-name --repair
adpm permissions --root ./target
```

New installations record file modes, numeric ownership, and content hashes.
Repair requires unchanged content and a trusted baseline. Unsafe archive modes
are rejected before installation. See [permission hardening](specs/permissions.md)
for policy, migration, directory handling, and platform limits.

Run `adpm doctor` to check the host platform, configured database and prefix,
shell PATH, readable installed/ownership ledgers, pending installation journals,
and optional archive/hook/native-library tools. macOS checks include `otool` and
`install_name_tool`; Linux checks include `ldd` and `patchelf`.

```bash
adpm doctor
adpm doctor --json
adpm doctor --db /path/to/adpm-state
```

Diagnostics read local state without running external tools or modifying files.
Errors produce a nonzero exit status; missing optional tools and fresh-install
directories are warnings. Tool presence does not guarantee that the tool works.
This checks ledger readability, not installed-file integrity or write permissions.
Normal configuration loading applies; malformed configuration fails before checks
run. For a custom database, recovery must use the original install settings.

## Tests

Run the complete builder, conversion, archive, and installer suite with:

```bash
tests/run.sh
```

## Lifecycle State and Ownership

### Native RPM inventory and migration

ADPM can observe the host RPM database alongside its own packages. This gives
you a native inventory and configuration drift report while migrating to ADPM.

```bash
adpm rpm sync                       # Record installed RPMs and inspect configs
adpm rpm sync --updates              # Also query DNF/YUM for available updates
adpm rpm sync --updates --watch 5m   # Keep observing external package changes
adpm rpm status --json               # Export the last snapshot for migration
adpm rpm install nginx              # Native DNF/YUM install, then synchronize
adpm rpm upgrade nginx              # Native upgrade, then synchronize
adpm rpm remove nginx               # Native removal, then synchronize
```

Native operations retain DNF/YUM's confirmation prompts; `--yes` passes `-y`.
Run them with the privileges required by the native package manager. Use the
same explicit `--db /path/to/state` when switching between users or using sudo.
Watch mode is foreground polling, stops on SIGINT/SIGTERM, and can be run under
your service manager. It reports errors and retries on the next interval. It
does not install a background service. Changes between polls that leave the
same final state cannot be reconstructed.

Snapshots live in `$ADPM_DB/rpm/snapshot.json` (the usual ADPM database default
applies). RPM epoch, version, release, architecture, and multiple installed
versions are preserved. The first observation reports packages as discovered;
later observations report installs, removals, and version/install-time changes.
Each snapshot contains the changes since the previous observation, rather than
an accumulated transaction history. ADPM's managed-file ownership ledger remains
separate: observing a native package does not adopt or convert it. Plan removal
and replacement explicitly when migrating overlapping files.

Configuration inspection reads RPM-marked config files, compares content with
the packaged digest, and reports missing, modified, unreadable, or unverifiable
files plus `.rpmnew` and `.rpmsave` companions. Previously observed configuration
paths remain tracked after removal while files or companions remain. It cannot
discover leftovers from packages removed before the first observation. Symlinks
and nonregular files are reported as unreadable; files over 16 MiB are not read.
This is a content audit, not a permissions, ACL, or service validation audit.

Review a vendor configuration before explicitly accepting it:

```bash
adpm rpm sync --db /var/lib/adpm
diff -u /etc/example.conf /etc/example.conf.rpmnew
sudo adpm rpm accept-config /etc/example.conf --db /var/lib/adpm
```

Acceptance replaces the entire current file; it does not merge local edits.
The current file and `.rpmnew` must match the reviewed snapshot and the path
must still have one matching RPM owner. ADPM creates a private
`.adpm-backup-*` sibling first, retains the live inode's permissions, ownership,
ACLs and labels, and refreshes the snapshot. The `.rpmnew` is retained for review.
Stop concurrent package transactions/configuration writers before acceptance:
the in-place write preserves metadata but is not crash-atomic. A failed write
attempts to restore the backup. Missing files, symlinks, and multiply linked
files require manual resolution. No configuration is automatically overwritten.

Update checks use native DNF/YUM decisions, including their dependency and
repository policies; ADPM does not compare RPM versions as semantic versions.
Checks may refresh repository caches and require network access. A repository
failure is reported as an error, never as “up to date”; the successfully read
inventory is still saved. A failed or changing RPM query preserves the previous
snapshot. `rpm status` is a cached observation; use `rpm sync` for fresh data.

The optional real-RPM integration test is `tests/rpm_integration.sh`. Run it
only in a disposable RPM-based container with `rpm-build`, Python 3, and a Linux
ADPM binary, setting `ADPM_RPM_TEST_CONTAINER=1` and `ADPM_BIN` to that binary.

### Native Arch inventory and migration

```bash
adpm pacman sync                         # Observe installed packages and configs
adpm pacman sync --updates               # Check repository updates safely
adpm pacman sync --updates --watch 5m     # Foreground polling
adpm pacman status --json                # Export the most recent observation
adpm pacman install nginx                # pacman -Syu nginx (includes full upgrade)
adpm pacman install-file ./app.pkg.tar.xz # pacman -U for a local package
adpm pacman upgrade                      # Full system upgrade, no package argument
adpm pacman remove nginx                 # Native removal with state refresh
adpm pacman accept-config /etc/example.conf
```

`adpm arch` is an alias for `adpm pacman`. Operations preserve pacman's prompts;
`--yes` passes `--noconfirm`. The install and upgrade commands explicitly perform
full-system upgrades rather than creating partial Arch upgrades. The Starlark
`sys.packages` API also detects pacman: `upgrade()` requires no package name,
and `update()` uses `checkupdates` rather than refreshing the live sync database.

The observer reads the installed database and root configured by `pacman-conf`.
It tracks full versions, architecture, installation time, and config paths from
pacman's backup records. `.pacnew`, `.pacsave`, and previously observed leftover
configs remain visible during migration. Missing vendor checksums are reported
as unverifiable. Transaction locks, corrupt records, and changes during a scan
prevent replacing the previous snapshot. Snapshots are separate from both RPM
and ADPM ownership state, under `$ADPM_DB/pacman/snapshot.json`. Use a separate
ADPM database when switching native roots/databases.

`--updates` requires `checkupdates` from `pacman-contrib` and its `fakeroot`
runtime dependency. It uses a separate
temporary repository database, handles “no updates” separately from failures,
and does not update the system's repository database. It covers configured
repositories, not AUR updates. Native database/version semantics are retained;
the observer does not compare these versions as SemVer. See the
[checkupdates manual](https://man.archlinux.org/man/checkupdates.8.en).

Review a `.pacnew` against its current file after syncing, then explicitly use
`accept-config` with the same `--db` under the needed privileges. It replaces the
entire file, creates a private `.adpm-backup-*`, retains the vendor companion,
and uses the same stale-file checks and in-place write limits as RPM acceptance.
It does not merge local edits. No background service is installed, no packages
are automatically adopted, and no config files are automatically overwritten.

The optional `tests/arch_integration.sh` exercises both archive formats, native
install scripts, pacman verification, upgrades, and config acceptance/removal.
Run it only in a disposable Arch container with Python 3 and a Linux ADPM binary,
setting `ADPM_ARCH_TEST_CONTAINER=1` and `ADPM_BIN` as needed.

### ADPM-managed packages

ADPM keeps current installations, durable lifecycle history, build records, and
file ownership under `${ADPM_DB:-~/.local/share/adpm}`. Builds capture source
provenance and the archive SHA-256; installs retain that provenance and record
the exact files copied. Removal deletes the current installed record but leaves
the append-only history intact.

```bash
adpm status                 # all currently installed packages
adpm status package-name    # one current installation record
adpm history                # builds, installs, upgrades, rollbacks, removals
adpm history package-name   # history for one package
adpm owns /path/to/file     # package that owns a file, like rpm -qf
```

Before copying files, the installer rejects paths owned by another ADPM package.
Uninstall only removes paths still owned by that package. Existing 0.3.0
installed records remain readable and gain ownership state on their next
install or upgrade.

## OS Roots, Install Hooks, and Recovery

Build a filesystem tree with its original directory layout, and package multiple
implementations of each hook:

```bash
adpm build --name base-system --version 1.0.0 --payload ./rootfs \
  --preinstall ./examples/os-installer/preinstall.sash \
  --postinstall ./examples/os-installer/postinstall.sash \
  --postinstall ./examples/os-installer/postinstall.sh \
  --postinstall ./examples/os-installer/postinstall.py

mkdir -p ./target
adpm install --root ./target dist/base-system-1.0.0.adpm
adpm install --root ./target --upgrade dist/base-system-2.0.0.adpm
adpm install --root ./target --rollback base-system
adpm install --root ./target --list
```

`--root` preserves payload paths (`usr/bin`, `etc`, and so on) and uses
`ROOT/var/lib/adpm` for the ledger, ignoring host `ADPM_DB`/`ADPM_PREFIX` defaults.
It cannot be combined with `--system` or API prefix/database overrides. The root
must already exist. `--platform linux-x86_64` (or another ADPM platform) selects
an image target instead of the host. A clean root can be moved; the next root
operation rebases ownership and rollback paths. After boot, use `--root /`.
Recover unfinished transactions before moving an image. History keeps the
original event data.

Without `--root`, existing prefix installation behavior remains unchanged.
`--payload DIR` packages a tree under `payload/PLATFORM`; ordinary prefix mode
still strips leading `usr`/`usr/local`. Payload links must be relative and stay
inside the package tree. Target paths with symlink parents are rejected, including
merged-usr aliases; package the actual destination directories. Payloads cannot
write ADPM's target database. Wheel installation in root mode is rejected;
stage Python files into the payload instead of running host pip.

### Hook runtimes

Hook flags are repeatable. `.sash` sources use **sash --local** (the
[After Dark sash project](https://github.com/afterdarksys/sash)); `.py` sources
use `python3`; other source names use Bash. Archives contain `PREINSTALL.sash`,
`POSTINSTALL.py`, etc. Source files need not be executable.

For each phase ADPM chooses the first packaged implementation whose runtime is
available: **sash, Bash, Python**. Alternatives must be separate scripts written
for their runtimes. Missing runtimes permit fallback; a script's nonzero exit
never does. Both phases are checked before file changes. An explicit post-install
implementation supersedes legacy `INSTALL.sh`; the legacy hook runs only when
no explicit post-install implementation exists. New builds with an explicit
post-install script do not generate a no-op legacy fallback.

Hooks run after package validation. Pre-install precedes payload changes;
post-install follows payload installation and precedes success recording. During
upgrades, the incoming pre-install hook sees the old files. Rollback and uninstall
do not execute these hooks. Hooks run from the extracted package directory and
inherit installer privileges, environment, stdout, and stderr. Use `set -e` in
sash/Bash hooks when failed commands must abort the script. Sash native `fs`
operations and local pipefail support are documented in its `docs/INSTALLER.md`.

| Environment variable | Value |
| --- | --- |
| `ADPM_PACKAGE_NAME`, `ADPM_PACKAGE_VERSION` | Incoming package identity |
| `PACKAGE_NAME`, `PACKAGE_VERSION` | Compatibility aliases |
| `ADPM_PREFIX` | Effective absolute prefix; `/` inside chroot |
| `ADPM_ROOT` | Target root; `/` inside chroot; empty in ordinary prefix mode |
| `ADPM_DB` | Effective state directory |
| `ADPM_PACKAGE_ROOT` | Extracted package directory, also working directory |
| `ADPM_PLATFORM` | Selected platform |
| `ADPM_ACTION` | `install` or `upgrade` |
| `ADPM_HOOK` | `preinstall` or `postinstall` |

### Chroot execution

By default hooks execute on the host and must use `ADPM_ROOT`/`ADPM_PREFIX` when
addressing target files. On Linux, `--root DIR --chroot` executes hooks inside
that root and requires root privileges. The target must already contain a
working hook runtime and its loader/libraries. Runtime lookup checks target
`/usr/bin`, `/bin`, and `/usr/local/bin`; ADPM does not inject a shell or silently
switch to host execution. Cross-architecture chroot requires execution support
provided by the host (for example, configured binfmt emulation). ADPM does not
mount `/proc`, `/sys`, or `/dev` or configure namespaces. Chroot is filesystem
relocation, not a security sandbox for privileged scripts.

### Transaction recovery

Install and upgrade journal the old managed files, files about to be replaced,
and ownership/installed records before executing hooks. On an error ADPM restores
those files and records and removes newly installed files. An install lock
serializes mutations per database. A durable journal blocks subsequent mutations
if the process is interrupted:

```bash
adpm install --root ./target --recover
# Ordinary prefix installs: use the original ADPM_DB and ADPM_PREFIX.
adpm install --recover
```

Recovery is retryable. A committed journal is cleaned up without undoing the
successful installation. Recovery appends a history event; history is not erased.
This is recovery of ADPM-managed files, not a whole-filesystem snapshot: arbitrary
hook-created files, account/service changes, Python pip effects in prefix mode,
and other external side effects are not undone or automatically owned/uninstalled.
Use idempotent hooks. Removal and explicit per-package rollback also use recovery
transactions. Failed direct upgrades preserve the previous rollback snapshot. Disk partitioning, bootloader setup,
and boot validation remain OS-installer work beyond package installation.

## Package Maintenance and Security Reports

```bash
adpm build --name service --version 1 --payload ./rootfs --no-hooks \
  --config-file etc/service.conf --platform linux-x86_64 --elf-dependencies
adpm install service --repo ./repository --root ./container-root
adpm remove service helper --root ./container-root
adpm security --show-all
adpm security --native --show-affected --json
adpm security --show-exploited
adpm security --show-0day --zero-day-feed https://security.example.com/zero-days.json
```

Configuration conflicts retain local bytes and create `.adpmnew` proposals.
Resolved transactions support explicit version-scoped replacements and unpack
runtime dependency cycles before configuration hooks. Advisory checks use exact
upstream identities and expose unknown coverage; KEV membership is not interpreted
as zero-day status. Native inventory support varies by distribution. See the linked
maintenance and advisory specifications for limits and burn-in instructions.

## Configuration and Automation

ADPM reads YAML configuration (with a `.cfg` extension) from `/etc/adpm/` and
then `$HOME/.adpm/`. `adpm.cfg` controls CLI paths and command defaults;
`adpm_auto.cfg` supplies non-interactive policy, reusable answers, and
automation-specific defaults. User values override system values, while
`--config`, `--auto-config`, `ADPM_CONFIG`, and `ADPM_AUTO_CONFIG` can select
additional higher-precedence files.

```yaml
# /etc/adpm/adpm.cfg
database: ~/.local/share/adpm
prefix: ~/.local
trusted_key_dir: /etc/adpm/keys
defaults:
  build:
    compress: zstd
  install:
    verify: true
repositories:
  - name: local
    path: /var/lib/adpm/repo
  - name: upstream
    url: https://packages.example.com/adpm
```

```yaml
# ~/.adpm/adpm_auto.cfg
enabled: true
non_interactive: true
assume_yes: false
answers:
  replace_modified_file: false
```

Use `adpm config` to inspect the effective merged configuration and its source
files. When enabled, resolved automation policy and answers are passed to ADPM
subprocesses as environment data, not executable snippets. Automation settings
never disable package verification, dependency, platform, or ownership safety
checks.

`repositories` is where `adpm update` looks for an `index.json` catalog.
Resolved installs can select the same entries with `adpm install NAME --repo @NAME`.
Remote installs require expiring Ed25519 catalog signatures; `adpm update` uses the same authenticated remote catalog client as installs.
`trusted_key_dir` adds Ed25519 public keys. `/etc/adpm/keys` and
`~/.adpm/keys` are always part of the user trust set. `defaults` sets flag
values for a command (`install.verify`, `sign.key`) unless the flag is passed
on the command line.

Package discovery and cache maintenance use those configured repositories:

```sh
adpm repo generate /srv/adpm/packages  # Build a local repository index
adpm repo refresh                    # Create/update the catalog cache
adpm list                            # Available packages across repositories
adpm search nginx --repo upstream
adpm search nginx --offline --json
```

The bundled `scripts/adpm-refresh` runs metadata refreshes from cron without
installing packages. See [scheduled refresh setup](specs/remote-repositories.md#list-search-and-scheduled-refresh)
for configuration, trust requirements, cache behavior, and a crontab example.

File logging can write to any configured absolute path:

```yaml
logging:
  file: /var/log/adpm/actions.jsonl
  level: info
```

Use a path writable by the account running ADPM. `--log-file` or `ADPM_LOG_FILE`
overrides the location. See [file logging](specs/configuration.md#file-logging)
for event fields, permissions, filtering, and rotation.

Inspect, validate, or generate configuration from the host:

```sh
adpm config --show
adpm config --verify
adpm config --auto-detect --output ./detected.cfg
adpm config --config ./detected.cfg --dist-show
```

Detection preserves existing settings and records distro identity plus native
configuration source hashes. It does not convert native repositories into ADPM
catalogs. See [distribution detection](specs/configuration.md#distribution-detection-display-and-verification).

## Package signatures

Creators sign the archive bytes with Ed25519. The signature is
`<archive>.adpmsig` and covers the archive digest, the signer key, and any
expiry. Verification succeeds only when that public key is in the trust store.

```bash
adpm key generate --out ~/.adpm/keys/release.json --comment "After Dark release"
adpm key trust --system ~/.adpm/keys/release.pub   # writes /etc/adpm/keys
adpm sign dist/demo-1.0.0.adpm --key ~/.adpm/keys/release.json
adpm verify dist/demo-1.0.0.adpm
adpm install --verify-required dist/demo-1.0.0.adpm
adpm update
```

`adpm build --sign --key ~/.adpm/keys/release.json` signs during the build. A
`--key` value without a path is still a GPG key id and writes `<archive>.asc`.
`adpm key list` prints trusted key ids. Private keys stay mode `0600` and are
not written under `/etc`.

## The Problem

Python packages with C dependencies are a pain:

```bash
pip install icloud-cli[full]
# Error: libimobiledevice not found
# Solution: brew install libimobiledevice  # macOS
# Solution: apt install libimobiledevice6  # Linux
# Solution: ??? # Windows... good luck
```

Different package managers, different paths, version conflicts, compilation failures...

## The ADPM Solution

Bundle pre-compiled binaries in a platform-aware archive:

```bash
./icloud-cli-installer
# ✓ Auto-detects your platform
# ✓ Installs appropriate binaries
# ✓ No external dependencies
# ✓ Just works™
```

## Package Format

`.adpm` files are compressed SVR4 `newc` CPIO archives (zstd by default;
gzip, xz, and bzip2 are supported) containing:

```
package.adpm (cpio.zst)
├── META.json           # Package metadata
├── INSTALL.sh          # Installation logic
├── .ADPM_STATE.py      # Embedded lifecycle support for self-extracting use
├── bin/                # Platform-specific binaries
│   ├── darwin-arm64/
│   ├── darwin-x86_64/
│   ├── linux-x86_64/
│   └── linux-aarch64/
├── lib/                # Platform-specific libraries
│   └── [same structure]
└── python/             # Python wheels
    └── *.whl
```

### Why compressed CPIO?

- **Standard Unix format** - Available everywhere
- **Better than tar** for special files
- **Good compression** - zstd by default; `adpm build --legacy` selects bzip2
- **Easy scripting** - Standard tools

## Quick Start

### Compiling from source

Reusable package templates and system profiles can build packages and assemble a
new root filesystem with pinned package locks. See [build templates](specs/build-templates.md)
for inheritance, parameters, builtins, and a complete example.

```sh
adpm template list
adpm build --template package.yaml --set version=1.2.0
adpm system plan system.yaml --output system.lock.json
adpm system build system.yaml --locked system.lock.json --output ./target-root
```

Use a build recipe to compile, test, stage, and package source:

```sh
adpm build --recipe examples/source-build/package.yaml --compress gzip
adpm build --recipe package.yaml --jobs 4 --build-timeout 30m --keep-work
```

Recipes run `prepare`, `build`, `check`, and `install` phases on the build host.
Only the managed `DESTDIR` tree becomes the package payload. Source archives
require SHA-256 checksums; logs survive failures, and successful packages record
source/recipe fingerprints. See [source builds](specs/source-builds.md) for the
recipe schema, dependency checks, host-execution limits, and a complete example.

### Building a Package

```bash
# Build package with libimobiledevice binaries
./builder/adpm-build.py \
  --name icloud-cli-full \
  --version 0.1.0 \
  --libraries /opt/homebrew/lib/libimobiledevice* \
  --libraries /opt/homebrew/lib/libusbmuxd* \
  --libraries /opt/homebrew/lib/libplist* \
  --python pymobiledevice3 \
  --python pyicloud

# Creates: dist/icloud-cli-full-0.1.0.adpm
```

### Installing a Package

```bash
# Method 1: Standalone archive
adpm install icloud-cli-full-0.1.0.adpm

# Method 2: Self-extracting installer
./builder/make-self-extracting.sh \
  dist/icloud-cli-full-0.1.0.adpm \
  icloud-cli-installer

./icloud-cli-installer  # One-command install!
```

## Example: Packaging libimobiledevice

```bash
# On macOS ARM64, package homebrew libs
./builder/adpm-build.py \
  --name libimobiledevice \
  --version 1.3.0 \
  --platform darwin-arm64 \
  --binaries /opt/homebrew/bin/idevice* \
  --libraries /opt/homebrew/lib/libimobiledevice* \
  --libraries /opt/homebrew/lib/libusbmuxd* \
  --libraries /opt/homebrew/lib/libplist* \
  --libraries /opt/homebrew/lib/libssl* \
  --libraries /opt/homebrew/lib/libcrypto*

# On Linux x86_64, package system libs
./builder/adpm-build.py \
  --name libimobiledevice \
  --version 1.3.0 \
  --platform linux-x86_64 \
  --binaries /usr/bin/idevice* \
  --libraries /usr/lib/x86_64-linux-gnu/libimobiledevice*

# Combine platform packages
adpm merge dist/libimobiledevice-darwin.adpm dist/libimobiledevice-linux.adpm \
  --output dist/libimobiledevice-universal.adpm
```

## Example: iCloud CLI Full Package

Here's how to create a complete iCloud CLI package with all dependencies:

```bash
#!/bin/bash
# build-icloud-cli-package.sh

# Detect current platform
PLATFORM=$(python3 -c "
import platform
s = platform.system().lower()
m = platform.machine().lower()
if s == 'darwin':
    print('darwin-arm64' if m in ['arm64', 'aarch64'] else 'darwin-x86_64')
elif s == 'linux':
    print('linux-aarch64' if m in ['arm64', 'aarch64'] else 'linux-x86_64')
")

echo "Building for platform: $PLATFORM"

# Find libimobiledevice libraries
if [[ "$PLATFORM" == darwin-* ]]; then
    LIB_PATH="/opt/homebrew/lib"
    BIN_PATH="/opt/homebrew/bin"
else
    LIB_PATH="/usr/lib/x86_64-linux-gnu"
    BIN_PATH="/usr/bin"
fi

# Build package
./builder/adpm-build.py \
  --name icloud-cli-full \
  --version 0.1.0 \
  --platform "$PLATFORM" \
  --binaries "$BIN_PATH"/idevice* \
  --libraries "$LIB_PATH"/libimobiledevice* \
  --libraries "$LIB_PATH"/libusbmuxd* \
  --libraries "$LIB_PATH"/libplist* \
  --python pyicloud \
  --python pymobiledevice3 \
  --python click \
  --python rich \
  --python keyring

# Create self-extracting installer
./builder/make-self-extracting.sh \
  dist/icloud-cli-full-0.1.0.adpm \
  icloud-cli-installer

echo "✓ Self-extracting installer ready: ./icloud-cli-installer"
```

## Installation Behavior

When a user runs the installer:

1. **Platform detection** - Automatically detects OS and architecture
2. **Extract** - Unpacks cpio.bz2 archive to temp directory
3. **Install binaries** - Copies platform-specific binaries to `~/.local/bin`
4. **Install libraries** - Copies platform-specific libs to `~/.local/lib`
5. **Install Python packages** - Uses pip to install bundled wheels
6. **Setup** - Runs any post-install scripts
7. **Cleanup** - Removes temp directory

Default install location: `~/.local` (override with `ADPM_PREFIX` env var)

## Advanced Usage

### Custom Install Prefix

```bash
ADPM_PREFIX=/opt/myapp ./installer
```

### Inspecting a Package

```bash
# Extract without installing
bunzip2 -c package.adpm | cpio -idm -D /tmp/inspect

# View metadata
cat /tmp/inspect/META.json | python3 -m json.tool
```

### Building Multi-Platform Packages

```bash
# Build for each platform
for platform in darwin-arm64 darwin-x86_64 linux-x86_64; do
  ./builder/adpm-build.py \
    --name mypackage \
    --version 1.0.0 \
    --platform $platform \
    --libraries /path/to/$platform/libs \
    --output packages/$platform
done

adpm merge packages/*/*.adpm --output packages/mypackage-universal.adpm
```

## Comparison to Other Solutions

| Feature | pip | brew/apt | ADPM |
|---------|-----|----------|------|
| Python deps | ✓ | Partial | ✓ |
| C library deps | Manual | ✓ | ✓ Bundled |
| Cross-platform | ✓ | ✗ | ✓ |
| Offline install | Partial | ✗ | ✓ |
| No root required | ✓ | ✗ | ✓ |
| Self-extracting | ✗ | ✗ | ✓ |
| Size | Small | N/A | Large |

## Future Enhancements

- [ ] Multi-platform merge tool
- [ ] Delta updates (binary diffs)
- [ ] GPG signature verification
- [ ] Central package repository
- [x] Offline dependency resolution between binary packages
- [ ] Auto-build farm for all platforms

## Philosophy

ADPM supports application bundles and binary packages for a custom Linux userland.
Application bundles can ship their native libraries; distro packages declare shared
runtime dependencies and install into an explicit target root. The Go CLI's offline
resolver is the first foundation for that distro workflow. Python wheel resolution
continues to use pip in the legacy application-bundle workflow.

## Credits

Homage to **Todd Bennett III** and the unixeng team for teaching us that sometimes the old Unix ways (cpio archives, shell scripts, platform detection) are still the best ways.

## License

MIT
