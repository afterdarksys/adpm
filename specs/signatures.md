# ADPM Ed25519 signatures

A signed package has two sidecars next to the archive:

- `<archive>.adpmsig` — the signature document
- `<archive>.sha256` — `hex  <basename>`

The signature document is JSON, at most 16 KiB, with no unknown fields:

```json
{
  "version": 1,
  "algorithm": "ed25519",
  "hash": "sha256",
  "key_id": "<sha256 of the raw 32-byte public key, hex>",
  "public_key": "<standard base64 of the raw public key>",
  "sha256": "<sha256 of the archive bytes, hex>",
  "signature": "<standard base64 of the 64-byte Ed25519 signature>",
  "expires": "2026-12-31T00:00:00Z"
}
```

`expires` is optional. When present it is UTC RFC3339 (`Z`, no fractional
seconds). The signature is over this exact payload, with `-` when there is no
expiry:

```text
ADPM-SIG-v1
hash=sha256
digest=<sha256 hex of the archive>
key=<hex of the raw public key>
expires=<UTC RFC3339 or ->
```

Verification recomputes the archive digest, rebuilds that payload, checks the
Ed25519 signature, rejects an expiry that is not strictly in the future, and
accepts the signer only when the same public key is in a trusted-key
directory. Trusted keys are `<key-id>.pub` files. User commands search
`trusted_key_dir`, `/etc/adpm/keys`, and `~/.adpm/keys`. System install and
`adpm verify --system` skip the home directory.

Private keys are JSON files mode `0600`. A private key that group or other
users can read is refused. Trust directories and public key files that group
or other users can write are refused.
