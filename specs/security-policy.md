# Security policy (first milestone)

ADPM loads `/etc/adpm/security.json` on the host independently of normal
configuration for direct installs, upgrades, resolved installs, and rollback.
`adpm update` uses the same policy and authenticated remote catalog client.
There is no environment, user configuration, target-root, or CLI override.
Absent policy preserves existing installation defaults. Invalid policy fails
closed. Policy and ancestors must be root owned and not group/other writable.
Symlinks are refused except the OS `/etc` alias.

Administrators can provision the following JSON (replace the example URL,
64-character key fingerprint, and scanner path before activating):

```json
{
  "version": 1,
  "require_signatures": true,
  "deny_hooks": true,
  "require_scan": true,
  "scanner": "/usr/local/bin/trivy",
  "deny_local": true,
  "require_catalog_version": true,
  "repositories": {
    "https://packages.example.com/adpm": [
      "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
    ]
  }
}
```

The file should be root:root mode 0644 (or the platform's root group).
Provision trusted Ed25519 public keys in `/etc/adpm/keys`. When policy is present,
install/update trust excludes user and configured key directories. A repository
key must both be trusted and appear in that repository's allowed key IDs.
An omitted `repositories` field leaves repository selection unrestricted;
an empty object denies all remote repositories. Directory and `/index.json`
forms identify the same repository. `deny_local` additionally prevents direct
archives and local catalogs. Package signatures are required separately when
`require_signatures` is enabled; these must be Ed25519 signatures, with no GPG
fallback. All boolean controls default to false.

Policy is an ADPM enforcement boundary, not a restriction on root or a user who
can execute other installers. Native RPM/pacman commands and Starlark scripts
are not governed by this policy. Removal and interrupted-transaction recovery
remain available. Historical rollback is refused whenever policy is present:
existing snapshots cannot supply fresh artifact authentication and scan evidence.
Reinstall an approved artifact instead. A resolution plan authenticates catalogs
but does not fetch/scan payloads and is not an installation approval.

## Catalog replay protection

Publish with an explicitly increasing positive integer:

```sh
adpm repo generate ./repo --catalog-version 1 --sign --key ./release.json \
  --expires 2027-01-01T00:00:00Z
```

Choose a future expiry and increment the version whenever catalog bytes change
(including generated timestamps). The catalog version is inside the signed
content. ADPM records a high-water version and digest separately from the cached
catalog. Older versions and different content at the same version are rejected,
including offline. Re-signing identical bytes with a later expiry is allowed.
Unversioned catalogs retain compatibility until a versioned catalog has been
accepted, unless policy requires versions immediately. Online failures do not
silently fall back to stale catalogs. Per-catalog locks serialize cache updates.

Replay state belongs to the selected database's repository cache. A fresh or
removed database has no previous version knowledge. This does not protect against
the database owner deleting state, first-use replay, clock compromise, or a
compromised signing key issuing a higher version. This is not full TUF: threshold
signatures, delegated roles, and automatic key rotation are future work.

## Scans and hook denial

`adpm scan package.adpm --fail-on-violation` prints JSON with `passed`, `findings`,
`unknown`, or `error`, counts, and the underlying Trivy report. Missing scanners,
nonzero scanner exits, malformed reports, and no identified packages fail even
without `--fail-on-violation`. Findings fail with that flag; otherwise they are
reported successfully. Mandatory installation scanning rejects any vulnerability,
regardless of severity, including unfixed vulnerabilities.

Scans use explicit vulnerability-only JSON output and parse findings independently
of Trivy's vulnerability exit-code setting. ADPM excludes `TRIVY_*` environment
overrides, uses an empty config in a private working directory, and ignores local
`.trivyignore` files. Required scans use the administrator's absolute, root-owned,
non-symlink scanner path. Scans time out after five minutes and reports are bounded
to 32 MiB. `--offline` skips scanner database updates and online dependency lookup;
it requires usable cached databases. This is not an OS network sandbox.

`passed` means no reported vulnerabilities in identified packages, not complete
coverage of every payload file. Native libraries may not be identified. Database
age policy, signed scan receipts, advisory exceptions, and component-complete
inventory remain future work. Administrators must maintain the scanner and its
databases; ADPM does not independently authenticate Trivy's local cache.

Install scans run against the staged payload before any package hooks or managed
file changes, for every newly selected package in a dependency transaction.
Already-installed dependencies are not rescanned by resolution. `deny_hooks`
rejects all recognized PREINSTALL/POSTINSTALL alternatives and `INSTALL.sh`,
including generated default scripts. Use `adpm build --no-hooks` to omit generated scripts; combining it with explicit
install scripts is rejected.
Pip wheel installation is refused when hook denial or scanning is required;
stage Python files in the payload instead. Hook sandboxing is not implemented.
