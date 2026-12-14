# Building packages from source

`adpm build --recipe package.yaml` compiles source, runs tests, installs into a
private staging tree, and packages that tree as an ADPM archive. Ordinary
`adpm build --binaries ...` and `--payload ...` remain available for prebuilt inputs.

Try the bundled C/Make example:

```sh
adpm build --recipe examples/source-build/package.yaml --compress gzip
adpm inspect dist/hello-source-1.0.0.adpm
adpm validate dist/hello-source-1.0.0.adpm
```

The build host needs Bash, make, and a C compiler. The recipe runs with the
caller's privileges on the host. Its fresh workspace is not a sandbox: use a
container or VM when the source or recipe is not trusted. ADPM does not install
build tools into the host automatically.

## Recipe

```yaml
schema: 1
name: example
version: "1.0.0"
source:
  path: ./source
prefix: /usr
tools: [cc, make]
environment:
  CFLAGS: "-O2 -Wall"
# Optional ADPM-managed build requirements, checked before executing phases:
# build_dependencies: ["toolchain@>=2"]
# Runtime requirements are recorded in the resulting package:
# dependencies: ["libexample@>=1"]
# config_files: [etc/example.conf]
steps:
  prepare: |
    ./configure --prefix="$PREFIX"
  build: |
    make -j"$JOBS"
  check: |
    make check
  install: |
    make DESTDIR="$DESTDIR" install
```

`schema: 1`, source selection, `steps.build`, and `steps.install` are required.
Name/version come from the recipe unless overridden by `--name`/`--version`.
Prepare and check are optional. Each phase is a separate Bash script with
`errexit`, `nounset`, and `pipefail`, executed in the copied source directory.
Failures stop later phases and packaging. Environment changes and shell functions
do not persist between phases; filesystem changes do. As with ordinary Bash,
commands used in conditionals and other shell constructs follow Bash's own
`errexit` rules. Write checks so failures propagate.

For patches, use `prepare` with `patch` and a patch file in the source tree, or
include the patch in a recipe heredoc. Declare `patch` in `tools`. The initial
source tree fingerprint covers source-contained patches; the recipe fingerprint
covers inline patch text. Arbitrary external files read by scripts are not
fingerprinted automatically.

| Variable | Meaning |
| --- | --- |
| `SOURCE_DIR` | Working source directory after selecting `source.subdir` |
| `BUILD_DIR` | Empty directory available for out-of-tree compilation |
| `DESTDIR` | Empty staging root; only this tree becomes the package payload |
| `PREFIX` | Recipe installation prefix, default `/usr` |
| `JOBS` | Requested job count from `--jobs`, default host CPU count |

Always pass `DESTDIR` to the project's install step; running a bare `make install`
can write to the host. The recipe controls the build tool and must explicitly use
`BUILD_DIR` or `JOBS` if desired. ADPM rejects a staging tree with no payload files.
The existing payload safety checks reject unsupported file types, unsafe modes,
and absolute or escaping symlinks.

The recipe environment inherits the caller's environment plus `environment`
settings and ADPM's managed variables. `PATH`, managed variables, and Bash startup
controls cannot be overridden in the recipe. `BASH_ENV`, `ENV`, `SHELLOPTS`, and
`BASHOPTS` are removed from the inherited environment. Secrets printed by build
tools can appear in build logs; ADPM does not redact arbitrary tool output.

## Sources

A directory source is copied before commands run. `.git` entries and the selected
output directory are omitted. Relative source paths resolve against the recipe's
directory. Escaping/absolute symlinks and unsupported file types are rejected.
The original directory is not used as the phase working directory. Recipes still
have ordinary host filesystem access, so this is not protection against a script
that deliberately writes elsewhere.

Local archives and HTTPS archives require a pinned SHA-256:

```yaml
source:
  path: ./downloads/example-1.0.tar.gz
  sha256: REPLACE_WITH_64_HEX_DIGITS
  subdir: example-1.0
```

```yaml
source:
  url: https://downloads.example.org/example-1.0.tar.gz
  sha256: REPLACE_WITH_64_HEX_DIGITS
  subdir: example-1.0
```

Exactly one of `path` or `url` is required. A private copy of a local archive is
hashed before extraction. Downloads use the existing HTTPS artifact client and
its checksum verification, size limit, and redirect restrictions. These source
archives are authenticated by their pinned checksum, not an ADPM catalog signature.
The safe tar/CPIO extractor supports the compression formats already understood by
ADPM. `subdir` must stay inside the extracted/copied source tree.

Directory sources do not accept `sha256`; ADPM records a fingerprint of the copied
paths, modes, contents, and symlink targets instead. Source downloads currently
live in the per-build workspace and are not reused across builds. Git fetching
is not implemented: check out a pinned revision locally and use `source.path`,
or use a checksum-pinned release archive.

## Dependencies and package options

`tools` lists executable names that must be found on the inherited `PATH`.
It checks availability, not executable versions. `build_dependencies` and repeated
`--build-dependency` options must be satisfied by installed package names or
provided capabilities in the selected ADPM database, with version constraints.
They are recorded separately from runtime dependencies. This ledger check does
not install packages, verify their files, or change PATH/library search paths.
Native toolchains can be provisioned outside ADPM and declared in `tools`.

Recipe runtime dependencies, build dependencies, and config-file declarations
combine with the corresponding CLI options. Existing packaging flags for
compression, signing, config files, runtime dependencies, ELF dependencies, and
advisory identity remain available. `--platform` labels the target; the recipe
must configure any cross-toolchain itself.

Recipe mode rejects `--payload`, `--source-dir`, `--binaries`, `--libraries`,
`--python`, `--strip`, `--detect-dependencies`, and `--relocate` rather than silently
ignoring their prebuilt-input behavior. Perform stripping or loader adjustments
explicitly in the recipe's staging step when needed. `--generate-sbom` retains
the existing limited generator; it is not a complete inventory of arbitrary
source-built payload files.

Install hooks are independent of build phases. Recipe builds contain no generated
hook by default. Explicit `--preinstall` and `--postinstall` scripts use the
existing package hook mechanism and run later on installation; they do not run
as build steps.

## Logs, timeouts, provenance, and failures

```sh
adpm build --recipe package.yaml --jobs 4 --build-timeout 30m \
  --work-dir /tmp/adpm-builds --keep-work --output ./dist
```

Every executed build uses a new workspace and a unique private
`NAME-VERSION-build-*.log` under the output directory. Logs include phase output
and survive build failures independently of the configurable CLI event log.
`--keep-work` preserves the workspace for debugging; otherwise it is removed.
The workspace must be outside the source tree. The output directory cannot be
the source directory itself.

The timeout covers source downloading and phase execution. Cancellation and
SIGINT/SIGTERM terminate the active phase's process group. Filesystem copying,
archive extraction, and the final packager do not implement interruptible I/O;
this is not a hard resource limit or sandbox. Detached processes can escape the
phase's process group. No persistent worker/daemon is started by ADPM.

Metadata includes recipe and initial source-tree hashes, the source archive hash
when applicable, completed phase names, resolved tool paths, prefix, job count,
and build log location under `provenance.recipe`. Existing Git/host provenance
and successful-build history continue to apply. This records inputs but does not
promise reproducible bytes or a hermetic toolchain. Source files and recipe text
are not bundled as a separate source package.

Failed compilation, tests, or signing never replace an existing release archive.
ADPM packages and signs in the workspace first, then publishes individual files
through temporary-file rename. An output lock serializes recipe builds of the
same name/version. Obsolete signature/checksum sidecars are removed after a
successful replacement. Archive and sidecar publication is not one atomic group:
for serving releases, publish a completed release directory atomically. Failures
during publication or build-ledger recording can leave published files; inspect
the error and build log. Only successful packaging/publication reaches build
history; failed phase details remain in the log.

Not included: RPM spec parsing, source-RPM output, automatic build-dependency
installation, isolated builders, build-graph scheduling, or compiler bootstrap
stages. The recipe runner supplies the source-to-ADPM package workflow.
