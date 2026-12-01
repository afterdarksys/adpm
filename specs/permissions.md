# Permission hardening

ADPM's Go CLI enforces a strict portable permission policy when building,
extracting, validating, converting, and installing packages. The shell installer
forwards to that CLI. This policy is mandatory; automation cannot disable it.

## Prevention

Regular files and directories must not be group- or other-writable. Setuid,
setgid, and sticky payload modes are rejected, rather than silently stripped.
Symlink modes are excluded because their mode bits do not control target access.
Only regular files, directories, and contained relative symlinks are supported.
Tar ACL/xattr metadata is rejected. Raw archive modes are checked before umask
can hide unsafe bits. The builder also checks source modes before copying.

Install destinations must have trusted parent directories, owned by root or the
installer user and not writable by group/others. Sticky temporary directories
are permitted above an explicit install/database anchor, not at the anchor or
within the installed tree. Existing files are replaced by rename from a temporary
file so an existing hard link cannot redirect a write to another file.

Managed files are checked after post-install hooks, before committing the
transaction. Insecure modes, hard links, unsupported types, and unsafe parents
cause installation to fail. Normal managed-file recovery applies. Privileged
hooks remain trusted code and can affect files outside that recovery boundary.

## Audit and repair

```sh
adpm permissions                     # all installed packages
adpm permissions package-name --json
adpm permissions --root ./target
adpm permissions package-name --repair
adpm permissions --system --repair
adpm permissions --db /path/to/state --json
```

New installs record mode, numeric UID/GID, file type, symlink target, regular-file
SHA-256, and the mode/owner of containing directories. Paths in this baseline are
relative to the installation prefix and survive target-root relocation. Audits
use each package's recorded prefix. The command takes the lifecycle lock and
refuses unfinished transactions; target-root relocation may update ledger paths.
Without `--repair`, it does not change installed files or their permissions.

The command reports missing files, content changes, mode/ownership drift,
type/link changes, hard links, and directory drift. Unresolved findings give a
nonzero exit status. JSON findings contain `package`, `path`, `problem`, and
`repaired`. Successful repairs remain visible in the report and append
`permissions-repair` history events. A clean report is an empty JSON array.

Repair restores mode and numeric ownership only on regular files whose content
still matches the baseline. It uses descriptor-relative, no-follow traversal
and the same open file descriptor for hashing and permission changes. It refuses
unsafe parents, symlinks, hard links, content changes, and missing or malformed
baselines. Ownership repair requires the corresponding OS privilege. Files
unreadable to the caller are reported, not blindly chmodded to make them readable.
Shared directories and symlinks require manual review; repair does not change
them. Repairs are per file, can partially succeed, and can be retried.

Older installations have no baseline and are reported as such. Reinstall from a
trusted archive to establish one; ADPM never adopts current disk state as the
expected state through an audit. Upgrade snapshots carry original modes and
numeric ownership separately from private backup files. Rollback validates its
backups before removing the current installation.

## Trust and limits

The database is the authority for the baseline. Lifecycle and audit operations
reject unsafe database permissions, ownership, symlinks, and hard-linked state
files. Root or a process running as the database owner can still alter that
authority; it is not a signed independent integrity store. Hash checks do not
make an actively compromised machine trustworthy or revoke already-open file
descriptors held by another process.

Linux POSIX ACLs and file capabilities on inspected files/directories are detected
and refused for automatic handling. ADPM does not synthesize or repair ACLs,
capabilities, SELinux policy, or macOS extended ACLs. The macOS audit covers Unix
mode and numeric ownership, not the complete effective-access policy. Special
mode/shared-writable package exceptions are not supported in this milestone;
packages needing them require a future explicit, reviewable policy.

Package authenticity still requires signature verification, and hooks execute
with installer privileges. Permission validation is not malware detection or a
hook sandbox. Pip-managed files and arbitrary hook-created files outside the
managed file list are not permission-baselined. Empty payload directories are
not managed by the existing installer.
