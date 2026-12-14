# Package maintenance on systems, containers, and VMs

This milestone maintains ADPM packages on existing systems or in a prepared root.
It does not partition disks, install bootloaders, build initramfs images, or prove
that a complete OS will boot. Native RPM/pacman operations remain native operations;
these ADPM transactions do not wrap their databases or adopt their files.

## Configuration files

Declare configuration files relative to the payload tree:

```sh
adpm build --name web-config --version 1.0 --payload ./rootfs \
  --platform linux-x86_64 --config-file etc/web/service.conf --no-hooks
adpm install --root ./container-root web-config-1.0.adpm
```

The installed record retains the previous vendor bytes for declared files.
Upgrades compare those bytes with the current file and the new vendor file:

- Unmodified configuration takes the new vendor version.
- Unchanged vendor configuration retains local edits.
- Non-overlapping contiguous line edits are merged automatically.
- Overlapping, binary, or otherwise ambiguous edits retain local bytes and write
  the new vendor version to `FILE.adpmnew`; no conflict markers enter live files.
- Existing unmanaged configurations are preserved with a vendor proposal unless
  their contents already match the incoming file.

This is a conservative text merge, not a format-aware YAML/JSON/INI merger. Several
separated changes can be conservatively classified as one overlapping span.
Review proposals with your normal diff/editor tools. Install the proposed vendor
file if appropriate, or merge it manually, then remove the reviewed `.adpmnew`.
A pending conflict is automatically considered resolved on a later upgrade only
when the live file matches the recorded vendor version. Otherwise ADPM remains
conservative and may propose the next vendor file again. Existing proposals are
never overwritten: an upgrade needing the same proposal path fails before changes.

Files must be regular files, at most 1 MiB each, with at most 64 declarations per
package. Incoming declarations must exist in the payload. Local mode and numeric
ownership are preserved during merging, subject to ADPM's existing permission
policy. Symlink configurations are refused. Stop concurrent configuration writers
while upgrading; ADPM serializes its own operations, not application writes.

Removal preserves modified configurations in place and releases their ownership.
Unmodified configurations are removed. Vendor proposals remain for manual review
and are not owned package payload. An upgrade cannot turn a modified declared
configuration into an ordinary overwriteable payload file. Explicit rollback
refuses to overwrite current modified configurations; preserve or resolve them
before rolling back. Missing configuration files are recreated on install/upgrade.

Configuration files, newly generated proposals, and vendor baselines participate
in failed-install recovery. Snapshots refresh hashes only for explicitly declared
configurations; they do not accept arbitrary changes to other managed files.

## Package replacements

```sh
adpm build --name new-agent --version 2 --payload ./rootfs --no-hooks \
  --replaces 'old-agent@<2' --provides 'old-agent=1'
adpm install new-agent --repo ./repository --root ./vm-root --plan
adpm install new-agent --repo ./repository --root ./vm-root
```

`replaces` is a map of actual package names to version constraints. It does not
match virtual capabilities. A selected replacement may remove only matching
installed versions, and both packages cannot coexist in the selected set.
Replacement declarations are visible in the JSON plan. Dependent packages must
still be satisfied; use `provides` only when the replacement really supplies the
old interface. ADPM never infers compatibility from the replacement declaration.

File ownership transfers are allowed only from explicitly replaced packages and
occur in the same recoverable transaction as installation. Unrelated collisions
still fail. Modified configurations must remain declared configurations in the
new owner to avoid being overwritten. Direct archive installs do not perform
cross-package replacements: use a resolved repository transaction.

## Dependency cycles and configure ordering

The solver accepts runtime dependency cycles and produces deterministic traversal
order. Resolved installation stages and validates every selected artifact, then:

1. Runs pre-install hooks against the old system.
2. Removes obsolete files and explicitly replaced package records.
3. Unpacks every selected payload and applies configuration merges.
4. Runs all post-install/configuration hooks, validates final managed-file
   permissions/content baselines, then records the selected packages.

Post-install hooks can access all new payload files. Cyclic packages must not
require a peer's post-install hook to have already completed. Pre-dependency
semantics and hook dependency scheduling are not implemented. Host-executed hooks
must honor `ADPM_ROOT`; use existing chroot support only with suitable target
runtimes. Chroot is not a privileged-code security sandbox.

Remove a dependency cycle or another package set atomically:

```sh
adpm remove package-a package-b --root ./container-root
```

Removal validates the dependencies of the remaining system before mutation.
`adpm install --uninstall NAME` delegates to the same transaction engine.

## ELF dependencies

```sh
adpm build --name runtime --version 1 --platform linux-x86_64 \
  --payload ./rootfs --elf-dependencies --no-hooks
```

Payload-only Linux builds can generate architecture-qualified capabilities for
ELF DT_SONAME providers, DT_NEEDED requirements, and exact PT_INTERP paths.
Requirements satisfied within the same payload do not become external dependencies.
Inspection uses Go's ELF parser; it never executes ELF files or invokes `ldd`.
Wrong-architecture and malformed executable ELF files are rejected. Capabilities
use a stable SHA-256 identity with a fixed capability version of 1; the readable
mapping is retained in `elf_dependencies` metadata. The normal solver enforces
these requirements on installation, upgrade, and removal.

This checks SONAME/interpreter compatibility, not complete ABI compatibility:
GNU symbol-version constraints, dlopen dependencies, loader search paths, ISA
extensions, directory aliases in merged-/usr layouts, and scripts' interpreters
still need additional modeling. An ELF SONAME alone is not proof that the runtime
loader can locate or use a library. Prefix-only application bundles should keep
using the existing native-library bundling/relocation workflow.

## Recovery and burn-in

Install, resolved upgrade, removal, and explicit per-package rollback now use
recoverable managed-file transactions. Failed/interrupted direct upgrades also
restore the previous rollback snapshot. Managed file data and containing
filesystem directories are flushed before the commit marker is written.

```sh
adpm install --root ./vm-root --recover
ADPM_BURNIN_ITERATIONS=20 tests/maintenance_burnin.sh
```

The burn-in suite uses disposable prepared roots and actual child-process exits
at journal, file-removal, unpack, rollback, and commit checkpoints. It checks
package bytes, ownership, and the ability to perform subsequent operations.
A committed transaction survives recovery; an uncommitted transaction is restored.
These tests simulate process interruption, not storage hardware power loss.

Recovery is limited to journaled files and ledgers. Service changes, account
changes, arbitrary hook effects, and external writers remain outside that boundary.
There is no whole-VM snapshot or historical whole-system rollback. When mandatory
security policy is active, historical package rollback remains refused until its
old contents can be revalidated; recovery of an interrupted operation stays available.
