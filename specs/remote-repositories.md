# Authenticated remote repositories

The Go CLI can resolve dependencies from an HTTPS repository and install the
selected set in its existing managed-file transaction. Every remote install or
plan requires an Ed25519-signed, unexpired catalog. Its SHA-256 entries authenticate
the selected archives before extraction or hooks. Local catalogs retain their
existing behavior.

## Publish a repository

Build packages into a directory, generate the catalog, and sign it using a private
key stored outside the published directory:

```sh
adpm key generate --out ./release.json --comment "Package publisher"
adpm repo generate ./repo --sign --key ./release.json \
  --expires 2027-01-01T00:00:00Z
```

Choose a future expiry appropriate to your publishing schedule; the date above
is illustrative. Re-sign before expiry, including for clients using offline mode.
The command writes `index.json`, `index.json.adpmsig`, and a checksum sidecar.
You can also sign an existing catalog with `adpm sign repo/index.json --key ...
--expires ...`. GPG catalog signing remains available for legacy consumers, but
remote resolved installs require the Ed25519 signature.

Serve the directory on a static HTTPS server with a valid certificate. Publish
archives before the catalog/signature pair. Switching complete release directories
atomically avoids clients observing a mismatched pair during publication; a
mismatch fails authentication and can be retried after publication finishes.
Publish only the intended artifacts, never the private key.

Repository paths are relative to the catalog directory. They may contain
subdirectories but not traversal segments, absolute paths, URLs, percent escapes,
queries, or fragments. Cross-origin redirects and redirects away from HTTPS are
refused. URL credentials, query parameters, and fragments are unsupported.

## Trust and install

Verify the publisher's public-key fingerprint through your trusted channel before
adding the public key:

```sh
adpm key trust ./release.pub
adpm install app --repo https://packages.example.com/adpm --plan
adpm install app --repo https://packages.example.com/adpm
```

Both a repository directory URL and an explicit `/index.json` URL work. `--repo`
is repeatable and can mix local and remote catalogs. Only selected packages are
downloaded. `--plan` fetches, authenticates, and caches catalogs but does not fetch
archive payloads, execute hooks, or install files. It retains the existing target
bookkeeping behavior described in [dependency resolution](dependency-resolution.md).

System installs use system trust directories. User installs use the usual system,
user, and configured Ed25519 trust directories. For target roots, trust is evaluated
on the host executing ADPM, not from keys inside the target image.

To select an entry from the existing `repositories` configuration, prefix its
name with `@`:

```yaml
repositories:
  - name: upstream
    url: https://packages.example.com/adpm
```

```sh
adpm install app --repo @upstream
```

A local path entry can be selected the same way. `./name` explicitly selects a
local directory; repository names do not implicitly override filesystem paths.

## Cache and offline installs

Catalogs and archives are cached under `DATABASE/repository-cache`, including
`ROOT/var/lib/adpm/repository-cache` for target roots. Archive cache filenames use
the full SHA-256 digest. Catalog cache keys use the normalized index URL.

```sh
adpm install app --repo @upstream --offline
```

Offline mode requires a previously cached catalog and every selected archive.
It rechecks the current trust store, signature expiry, and archive hashes. A plan
alone does not populate archive content. The same URL and database must be used
to reuse its catalog. Installation hooks remain executable code and can themselves
access the network: `--offline` controls repository fetching, not hook networking.

Online mode refreshes the catalog and never silently falls back to stale data.
Already cached archives are rehashed and reused. Downloads use private temporary
files and become cache entries only after a complete, matching SHA-256 check.
Interruptions restart downloads on retry; byte-range resume is not implemented.
Failed refreshes preserve the last authenticated catalog for explicit offline use.

A corrupt cached archive is an error even online. Remove that specific cache entry
after reviewing the reported path, then retry online. No automatic cache eviction
is implemented. Catalogs are limited to 8 MiB and 10,000 entries, signatures to
16 KiB, and compressed archives to 2 GiB. HTTP requests have a five-minute maximum
timeout. Normal installation locks serialize operations sharing a database.

## Additional package signatures and limits

The signed catalog plus archive hash authenticates remote package content without
per-package signature flags. For remote selections, `--verify` or
`--verify-required` additionally requires a trusted Ed25519 `.adpmsig` for each
selected archive. Sign those archives with `adpm sign` before publishing. These
signatures are cached only after verification and are reverified offline. The
authenticated catalog supplies the package checksum; a separate remote checksum
sidecar is not required. Local archive flags retain their existing Ed25519/GPG
and checksum-sidecar behavior.

All trusted Ed25519 keys can currently sign any configured repository. There is
no per-repository key pinning or monotonic catalog version protection: an older
valid catalog can be replayed until its signature expires. Expiry relies on the
host clock. Use appropriately short catalog validity periods and remove revoked
keys from the trust store. This is not a full TUF implementation.

`adpm update` remains a version-reporting command using its existing HTTPS catalog
reader; it does not authenticate signed catalogs or populate this install cache.
Use `install --repo ... --plan` for an authenticated dependency selection.
Remote installs do not provide historical rollback or replayable lockfiles yet.
