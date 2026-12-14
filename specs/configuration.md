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
the whole list. `adpm repo refresh`, `adpm list`, and `adpm search QUERY` use
these same entries. `adpm update` refreshes catalogs and reports versions. None
of these commands installs packages. See [cache and cron setup](remote-repositories.md#list-search-and-scheduled-refresh).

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

## File logging

Enable structured command logging by selecting a file. The directory and filename
are configurable; the extension is arbitrary. Each line contains one JSON event.

```yaml
# /etc/adpm/adpm.cfg
logging:
  enabled: true
  file: /var/log/adpm/actions.jsonl
  level: info
```

`file` alone enables logging. `enabled: false` disables configuration-based
logging. Logging is disabled by default, keeping existing installations unchanged.
`level: info` records command starts and completions; `level: error` records failed
completions only. Other levels and unknown logging keys are errors.

The file location accepts an absolute path or `~/...`. For ordinary user commands,
use a writable location such as `~/.local/state/adpm/actions.jsonl`. For a shared
system configuration under `/var/log/adpm`, run with an identity permitted to
write there. ADPM creates missing directories with mode `0750` and files with
mode `0640`, subject to umask. It never elevates privileges or changes permissions
on existing files. Unsafe writable directories/files, symlink log files, and
multiply linked or nonregular files are rejected.

Override the configured location with `ADPM_LOG_FILE` or `--log-file`, with the
CLI flag taking precedence. Either override explicitly enables logging even if
the configuration disables it. `--log-level info|error` overrides the threshold.

```sh
adpm repo refresh --log-file /var/log/adpm/repositories.jsonl
ADPM_LOG_FILE="$HOME/.local/state/adpm/actions.jsonl" adpm list
```

Events contain UTC timestamp, level, event name, command path (such as
`adpm repo refresh`), invocation ID, PID, and effective UID. Completion records
also include exit status and elapsed milliseconds. Full command arguments,
configuration contents, stdout/stderr, and raw error messages are not copied into
the log; consult stderr for detailed diagnostics. This avoids recording secrets
passed to commands and keeps JSON command output separate from logging. The
package lifecycle history remains in the state database.

Logging begins after the main configuration is loaded. Help/version requests,
argument/flag errors rejected before configuration loading, and unreadable or
malformed main configuration are not logged. A killed/crashed process may leave
only a start event. Start-log failures stop the command before its operation;
completion-log failures are reported with a nonzero exit status even though the
operation may already have completed. Events are locked during append and synced
to disk. These local logs are not tamper-evident.

ADPM reopens the file for each event, supporting external rename/create rotation.
For example, install a logrotate configuration with the actual writer identity:

```text
/var/log/adpm/*.jsonl {
    daily
    rotate 14
    compress
    delaycompress
    missingok
    notifempty
    create 0640 root root
}
```

This example assumes root runs ADPM; adjust ownership for your deployment. No
rotation job or system logging directory is installed automatically. Logging
covers the Go CLI; standalone generated installers and arbitrary hook output
are not captured by this command-event logger. There is no built-in syslog sink.

## Distribution detection, display, and verification

```sh
adpm config --show                       # Same merged view as plain adpm config
adpm config --auto-detect                # Print a loadable proposed adpm.cfg
adpm config --auto-detect --output ./detected.cfg
adpm config --config ./detected.cfg --dist-show
adpm config --config ./detected.cfg --verify
```

`--auto-detect` reads local host identity and native configuration files. It does
not execute shell code or package-manager commands, contact repositories, or
modify native settings. Linux uses `/etc/os-release`, falling back to
`/usr/lib/os-release` when absent. `ID` and then `ID_LIKE` determine the family.

| Family | Native configuration inventory |
| --- | --- |
| Red Hat and derivatives | `/etc/dnf/dnf.conf`, `/etc/yum.conf`, `/etc/yum.repos.d/*.repo` |
| Debian and derivatives | `/etc/apt/sources.list`, `sources.list.d/*.list`, `sources.list.d/*.sources` |
| Arch and derivatives | `/etc/pacman.conf`, `/etc/pacman.d/mirrorlist` |
| Alpine | `/etc/apk/repositories` |
| macOS | Host OS identity and a possible Homebrew backend; installation is not assumed |

The generated `distribution` section records identity, family, expected backend,
detection time, and source paths with SHA-256 hashes. Native repository URLs,
authentication, and trust keys are not copied into ADPM's `repositories` list:
APT, RPM, and pacman repository formats are not ADPM catalogs. Source contents
are not embedded. Custom native include paths, alternate repository directories,
and environment overrides are not expanded. Unknown systems remain explicitly
unknown rather than guessing a backend.

Existing effective settings are preserved, including repositories and logging.
Only absent `database`, `prefix`, and `logging` sections receive defaults. For
root these are `/var/lib/adpm`, `/usr/local`, and
`/var/log/adpm/actions.jsonl`; for other users they are `~/.local/share/adpm`,
`~/.local`, and `~/.local/state/adpm/actions.jsonl`. These defaults depend on the
execution identity, not native database locations. The previous `distribution`
observation is replaced with the current detection result.

Without `--output`, the proposal goes to stdout. `--output` creates a new mode
`0600` configuration file and refuses to overwrite an existing file. The output
contains merged CLI settings, including any sensitive settings already present;
store it accordingly. Automation settings remain in their separate file.
Load the result with `--config`, or place it in a normal configuration location
after reviewing it. Nothing is automatically activated or installed system-wide.

`--dist-show` displays the saved imported observation and the loaded configuration
source files. It does not rerun detection or claim the snapshot is current. Run
`--auto-detect` again to get a fresh observation and compare source hashes.

`--verify` checks repository definitions and URL rules, path value syntax, logging
settings, imported identity structure, command-default names/types, and automation
booleans/defaults. It does not create log files, require configured paths to exist,
check write permissions, verify repository signatures or reachability, or detect
changes to native source files. Unknown top-level extension keys remain accepted.
Errors return nonzero. Use `adpm doctor` for local operational diagnostics and
`adpm repo refresh` to check access to authenticated catalogs.

The four mode flags are mutually exclusive. `--output` requires `--auto-detect`.
