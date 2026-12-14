# Binary package dependency resolution

ADPM can bootstrap a target filesystem from a local or authenticated HTTPS binary repository, resolve
transitive runtime requirements, and install the selected set in one recoverable
transaction. The host runs ADPM and decompressors; an empty target needs no shell
or Python unless its package hooks explicitly require them.

## Build and install

```sh
# Package payload trees use the intended filesystem layout (usr/, etc/, lib/...).
adpm build --name musl --version 1.2.5 --platform linux-x86_64 \
  --payload staging/musl --provides libc=1 --output repo
adpm build --name shell --version 1.0 --platform linux-x86_64 \
  --payload staging/shell --dependency 'libc@>=1, <2' \
  --build-dependency 'compiler@>=1' --output repo
adpm repo generate repo
mkdir -p rootfs
adpm install shell --repo repo --root rootfs --platform linux-x86_64 --plan
adpm install shell --repo repo --root rootfs --platform linux-x86_64
```

`--repo` accepts a local repository directory or index.json, an HTTPS repository,
or `@name` from configured repositories, and is repeatable. Remote catalogs require
an expiring trusted Ed25519 signature. See [remote repositories](remote-repositories.md)
for publishing, trust, caching, and `--offline` use.
Package requests accept `NAME`, `NAME=VERSION`, or `NAME@CONSTRAINT`. Multiple
requests are solved together. Direct `adpm install file.adpm` remains available;
it validates the final installed system but does not fetch missing dependencies.

`--plan` outputs the selected system as JSON, including retained installed
packages and the archive path/URL and SHA-256 of new candidates. It does not install
payload files or execute hooks. It can create the ledger directory and initialize
or rebase target-root bookkeeping, and fetch/cache authenticated remote catalogs.
It does not download remote archives. The JSON is a review artifact, not a replayable
lockfile. Use exact version requests to pin selections.

## Metadata

```json
{
  "name": "shell",
  "version": "1.0",
  "platforms": ["linux-x86_64"],
  "dependencies": {"libc": {"type": "adpm", "version": ">=1, <2"}},
  "build_dependencies": {"compiler": ">=1"},
  "provides": {"posix-shell": "1"},
  "conflicts": {"other-shell": "*"}
}
```

Dependency and conflict values can be constraint strings or ADPM dependency
objects. Python dependency objects retain their legacy meaning and are excluded
from the ADPM solver. Resolved transactions reject wheel installation: stage
Python files in package payloads instead. Build dependencies are recorded only;
they are not added to the target's runtime closure. Capability names follow the
same identity rules as package names. Each provider declares an exact capability
version, independent of its package version.

Builder flags: `--dependency`, `--build-dependency`, `--provides NAME=VERSION`,
and `--conflicts NAME@CONSTRAINT` are repeatable.

Versions are numeric dotted releases with optional SemVer-style prerelease and
build suffixes. Numeric comparison is overflow-safe; trailing release zeroes are
insignificant (`1.0 == 1.0.0`). Prereleases sort below their final release and build
metadata does not affect precedence. Supported operators: `=`, `==`, `!=`, `<`,
`<=`, `>`, `>=`; comma joins constraints with AND and `||` joins alternatives.
`*`, empty constraints, and legacy `latest` are unconstrained. Caret, tilde,
wildcard segments, epochs, and distro-specific revision syntax are unsupported
and rejected. Prereleases are eligible when they satisfy the written constraints.

## Selection and execution

- One selected version per package name. Parallel ABI versions need distinct
  package names and explicit versioned capabilities.
- Explicit package requests prefer the newest compatible candidate. Other
  packages prefer their installed version, avoiding unnecessary upgrades.
- Installed names stay in the result unless an explicitly selected package declares
  a version-matching replacement. Remaining dependents must still be satisfied.
- Provider choices and package ordering are deterministic. Incompatible
  requirements report the requiring package and unsatisfied constraint.
- Runtime dependency cycles are supported by unpacking the selected payload set
  before configuration hooks. Search has a finite work limit; the solver is not
  yet benchmarked for a full distro catalog.
- All selected archives are staged and checked against catalog SHA-256 values.
  Their dependency metadata must match the catalog. Existing signature options
  (`--verify`, `--verify-required`) also apply; remote selections require Ed25519
  package signatures when either flag is set. Local unsigned catalog hashes establish
  consistency, not publisher authenticity. Remote catalog signatures authenticate
  their hashes before downloads are used.
- Platform compatibility, hooks, file ownership and collisions are checked before
  payload mutation. File transfers require an explicit version-matching replacement.
- One installer lock and recovery journal cover the selected package set. Failure
  restores managed files and installed records. Hook effects outside those paths
  are not reversible. Recovery uses `adpm install --recover` with the same root.
- Successful resolved transactions do not create per-package rollback snapshots.
  `--rollback` continues to use snapshots from individual `--upgrade` operations;
  there is no historical whole-system rollback command yet.

Dependency, provider, conflict, and build dependency metadata are retained in new
installed records. Single-package installs, upgrades, removals, and rollbacks
validate runtime dependencies and conflicts against the resulting installed set.
Older records lack these declarations; reinstall those packages from current
metadata before relying on complete reverse-dependency protection.

## Remaining distro work

- Delegated signing roles and per-package source binding (repository key scopes
  and versioned catalog replay protection are available through security policy).
- Replayable lockfiles and historical whole-system rollback.
- Build graph scheduling, isolated build roots, and compiler bootstrap stages.
- ELF symbol-version requirements, loader path validation, and broader ABI modeling
  beyond the optional SONAME/interpreter metadata generator.
- Pre-dependency/configure-hook ordering rules, distro version policy extensions,
  and solver scale benchmarks.

Native library bundling retains its existing behavior of excluding known system
libraries. That exclusion does **not** prove those libraries exist in a target
root. Distro packages must explicitly declare libc, loader, and ABI requirements;
Use `--elf-dependencies` for SONAME/interpreter inference on Linux payloads;
other ABI/runtime requirements still need explicit declarations. The old Python and shell installers do not implement
this solver; use the Go CLI for distro workflows.
