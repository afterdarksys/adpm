# Troubleshooting

Start with the exact command, its error output, and the effective configuration:

```sh
adpm config
adpm doctor --json
adpm status
adpm history
```

Use the original `--db` for a custom database. `doctor` checks local setup and
ledger readability; it does not verify every installed file or execute the tools
it finds. Missing optional tools and a prefix not yet created are warnings.
Malformed configuration must be corrected before diagnostics can run.

## Build or archive failures

If Go cannot download dependencies, check network access and the Go module proxy
settings. Check the toolchain requirement in `go.mod`. For archive failures,
install the named missing compressor, or build a new package with
`--compress gzip`. Changing an archive's extension does not change compression.

Use `adpm inspect package.adpm` and `adpm validate package.adpm` to examine a
package. Do not use a hard-coded `bunzip2` pipeline for a default Zstandard
archive. See [platform builds](platform-builds.md) for optional conversion tools.

An unresolved native library needs a valid library input or a corrected loader
search path. Check the native-dependency report before distributing the package.
`--platform` does not cross-compile binaries or make foreign libraries runnable.

## Dependency or platform rejection

For repository installs, examine a plan with the same root and platform:

```sh
adpm install shell --repo ./repo --root ./rootfs --platform linux-x86_64 --plan
```

The target root must already exist. Planning executes no package hooks and
installs no payload, but may initialize or rebase target bookkeeping. Check that
the catalog contains every required package/provider and compatible versions.
Regenerate a stale local catalog with `adpm repo generate ./repo`.

Direct archive installs do not fetch missing dependencies. Removal or downgrade
can fail when installed dependents would break. Supply a compatible package set;
do not edit installed records to bypass dependency checks. Cycles remain unsupported.
For remote downloads, see [repository authentication and caching](remote-repositories.md).
An expired catalog must be re-signed by its publisher; offline mode does not bypass
expiry or trust checks. A corrupt cached archive must be reviewed and removed
before an online retry. See
[dependency resolution](dependency-resolution.md) for supported constraints.

## Verification failure

Confirm that the signature belongs to the exact archive bytes and that its signer
is trusted. `adpm key list` shows trusted Ed25519 keys. Obtain and verify the
publisher's public key through your established trusted channel before adding it.
An archive changed by conversion or rebuilding needs a new signature.

`--verify-required` requires a signature; a checksum alone is insufficient.
Ed25519 verification enforces ADPM's trusted-key set. GPG verification uses the
configured GPG keyring and `gpg --verify`; review the signer identity yourself.
If a digest mismatches, obtain a fresh artifact from the publisher and investigate
the discrepancy rather than regenerating the checksum around suspect bytes.

## Interrupted installation

If no installation is still running, recover with the original target settings:

```sh
adpm install --root ./rootfs --recover
# For an ordinary prefix, restore its original ADPM_DB and ADPM_PREFIX first:
adpm install --recover
```

Do not delete the journal or move a root with an unfinished transaction. Recovery
restores managed files and records and is retryable. It cannot undo arbitrary
hook effects, account/service changes, or external package-manager operations.
A failed hook requires correcting the hook or its prerequisites before retrying.

## Permissions and ownership

```sh
adpm permissions --json
adpm owns /absolute/path/to/file
```

Unsafe payload modes, symlink parents, shared-writable directories, and conflicting
file owners are rejected. Correct the reviewed source or destination rather than
using a broad recursive permission change. A second package cannot take over a
managed file merely by overwriting it.

`adpm permissions package-name --repair` can restore mode/ownership on unchanged
regular files with a valid baseline. Content changes, hard links, missing files,
unsafe parents, and absent baselines require review. Reinstall an older package
from a trusted archive to establish a baseline. See [permission policy](permissions.md)
for ACL/capability limits and the privileges ownership repair may need.

## Rollback and native package configuration

`adpm install --rollback NAME` uses the snapshot from an individual upgrade;
resolved multi-package transactions do not create these snapshots. History is an
event log, not a whole-system backup or historical restore facility.

For RPM/pacman configuration acceptance, sync first and review the current file
against its `.rpmnew`/`.pacnew` companion. A stale observation is rejected: sync
and review again. Acceptance replaces the whole file, retains a private backup,
and does not merge edits. Stop concurrent writers before acceptance.

## Reporting a reproducible issue

Include the OS/architecture, ADPM revision, exact command, error, relevant
diagnostic output, and a minimal package recipe. State whether this uses a target
root, custom prefix/database, native package manager, or hooks. Review logs and
configuration for secrets before sharing them; never include private signing keys.
