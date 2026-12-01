# ADPM Configuration Contract

Both configuration files use YAML syntax despite their `.cfg` extension. They
are data only; tags, executable expressions, and command interpolation are not
supported.

Precedence is: built-in defaults, `/etc/adpm/<file>`,
`$HOME/.adpm/<file>`, an environment override, then an explicit CLI path.
Later mappings merge recursively and later scalar/list values replace earlier
ones.

`adpm.cfg` controls the CLI and installer:

```yaml
database: ~/.local/share/adpm
prefix: ~/.local
trusted_keys: ~/.adpm/trustedkeys.gpg
trusted_key_dir: /etc/adpm/keys
defaults:
  build:
    compress: zstd
  install:
    verify: true
  sign:
    key: ~/.adpm/keys/release.json
repositories:
  - name: local
    path: /var/lib/adpm/repo
  - name: upstream
    url: https://packages.example.com/adpm
```

`trusted_keys` is a GPG keyring file used when a package has a `.asc` signature.
`trusted_key_dir` is an additional directory of Ed25519 public keys (`*.pub`).
It must be absolute after `~` expansion. User commands also read
`/etc/adpm/keys` and `~/.adpm/keys`. `adpm install --system` and
`adpm verify --system` do not read the home directory. A missing directory is
skipped. A directory or key file that is writable by group or others is an
error.

`repositories` tells `adpm update` where to read an `index.json` catalog.
Each entry has a name and exactly one of `path` (absolute directory or index
file) or `url` (`https`, no credentials). Later configuration files replace
the whole list. `adpm update` reports versions. It does not install packages.

`defaults` map command names to flag names (`sign.key`, `install.verify`).
An explicit CLI flag wins. Unknown default flags are errors.

`adpm_auto.cfg` controls automation behavior and reusable answers:

```yaml
enabled: true
non_interactive: true
assume_yes: false
answers:
  replace_modified_file: false
defaults:
  install:
    verify: true
```

Automation answers never bypass signature, checksum, platform, dependency, or
file-ownership safety checks. Unknown keys are preserved so future automation
features can consume them without breaking older clients. When automation is
enabled, child processes receive the resolved policy as `ADPM_AUTO_ENABLED`,
`ADPM_NON_INTERACTIVE`, `ADPM_ASSUME_YES`, and JSON `ADPM_AUTO_ANSWERS`.
