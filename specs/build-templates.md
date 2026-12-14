# Package and system build templates

ADPM templates are YAML documents with `schema: 1`, `kind: package` or
`kind: system`, and a `recipe` or `system` body. They support local inheritance,
embedded starter templates, declared string parameters, resolved previews, and
input locks. Rendering and validation do not execute build commands.

## Quick start

From the repository root:

```sh
adpm template list
adpm template render examples/build-templates/package.yaml
adpm build --template examples/build-templates/package.yaml \
  --platform linux-x86_64 --output dist/templates --compress gzip
adpm repo generate dist/templates
adpm system plan examples/build-templates/system.yaml --output system.lock.json
adpm system build examples/build-templates/system.yaml \
  --locked system.lock.json --output ./demo-root
cat demo-root/usr/share/adpm-demo/message.txt
adpm install --root ./demo-root --list
```

The output root must not already exist, and its parent must exist. System builds
produce populated directories, not bootable images. The example contains only a
text package and a hostname file; it is not a complete operating system.

## Package templates

```yaml
schema: 1
kind: package
extends: builtin:go
values:
  name: my-service
  version: '1.0.0'
  source: ./source
recipe:
  dependencies: ['runtime-data@>=1']
  steps:
    check: go test -race ./...
```

```sh
adpm template validate package.yaml
adpm template render package.yaml --set version=1.1.0
adpm build --template package.yaml --set version=1.1.0 --compress gzip
```

Builtins: `go`, `rust`, `cmake`, `autotools`, `python`, `prebuilt`, and
`base-system`, all addressed with the `builtin:` prefix. Package starters require
`name` and `version`; `source` defaults to `.`. The system starter requires `name`
and `platform`. Go and Rust starters expect a single executable matching the
package name; customize `steps` for different layouts. Python requires pip and
the project's build backend already installed, and stages a wheel into the target
prefix. These are starter recipes, not automatic project detection.

Package bodies use the existing [source recipe schema](source-builds.md).
`adpm build --recipe` continues to accept plain recipes. `--template` and
`--recipe` are mutually exclusive. Existing packaging options, signing, logs,
timeouts, and build provenance apply. Build commands still run on the host;
these templates do not provide isolated or hermetic toolchains.

## Inheritance and parameters

`extends: ./base.yaml` inherits one local template, or use an embedded builtin.
Mappings merge recursively; scalar values and lists replace the inherited value.
Use `[]` to clear an inherited list. A child's parameter declaration replaces the
whole inherited declaration for that parameter. Inheritance is limited to 16
levels, and cycles and mixed package/system inheritance are rejected.

Declare parameters with defaults, required values, or enumerated choices:

```yaml
parameters:
  flavor:
    default: release
    enum: [release, debug]
  hostname:
    required: true
values:
  hostname: app01
```

Precedence: parameter default, inherited `values`, child `values`, then repeated
CLI `--set NAME=VALUE`. Undeclared parameters, duplicate CLI assignments, missing
required values, and invalid enum values fail. Parameters are strings.

Use `${{ hostname }}` within YAML scalar values. Substitution happens after YAML
parsing, so multiline parameter values cannot inject additional YAML keys. No
expressions, includes, environment lookups, or substitutions in mapping keys are
supported. Shell `$VARIABLE` expressions are left intact. Substitution is not
shell escaping: put untrusted values in recipe `environment` entries and quote
shell variable references, as the builtins do, rather than injecting values into
shell command text.

Relative `extends` paths resolve from the declaring template. All body input paths
(`source.path`, `repositories`, and `overlays`), including inherited paths, resolve
from the leaf template's directory. For direct builtin invocation, they resolve
from the current directory. Rendered definitions contain absolute input paths.
Lists in system profiles replace base lists; repeat the base packages explicitly
when adding packages to a derived profile.

## Template locks

```sh
adpm template render package.yaml --lock package.template-lock.json > resolved.yaml
adpm build --template package.yaml --locked package.template-lock.json
```

Template locks record the resolved body and SHA-256 of every inherited template.
Changes to either fail `--locked`. These locks pin template definitions, not the
contents of local source directories, build flags, environment, or host tools.
Use a checksum-pinned source archive for source integrity. The existing recipe
provenance records the actual copied source tree. Locks contain resolved values;
do not put secrets in parameters or commit sensitive values in lockfiles.

## System templates and profiles

```yaml
schema: 1
kind: system
extends: builtin:base-system
values:
  name: application-server
  platform: linux-x86_64
system:
  repositories: [./repo, '@company']
  packages: ['base-files=1.0', 'my-service@>=2']
  overlays: [./overlay]
  files:
    - path: etc/hostname
      content: "application-server\n"
      mode: 0644
```

Repositories use the existing local catalogs, authenticated HTTPS catalogs, and
configured `@name` repositories. Package requests use the existing dependency
solver, including transitive dependencies, providers, and conflicts. System
builds reuse installer policy, checksum checks, and optional
`--verify-required`. Package hooks retain existing target-root semantics;
`--chroot` requests Linux chroot execution with its existing requirements.
Provisioning can be packaged as install hooks; there is no separate arbitrary
system provisioning script phase.

`system plan` resolves the package set and prints a JSON lock, or writes it with
`--output`. Planning uses a temporary root and may fetch catalogs and update its
private cache; it does not install packages or run hooks. `system build --locked`
checks template and overlay inputs, requests the locked package versions, and
compares the complete resolved package metadata, locations, and checksums before
installation. Newer versions in a catalog do not change a locked build. Locked
artifacts must still be available, and remote catalog authentication/expiry still
applies. This is not a vendored offline dependency bundle.

Overlays are copied into private staging before they are hashed. Regular files
and directories are supported; links, special files, special modes, and group- or
world-writable files/directories are rejected. Inline files default to `0644`.
Paths must stay within the root and cannot write `var/lib/adpm`. Overlay and
inline-file collisions fail, including collisions with installed package files.
Supply package configuration through a dedicated package or an unoccupied path;
overlays do not silently overwrite package-owned configuration. Overlay files
are recorded in the system lock but are not package-owned in the ADPM ledger.

The system is assembled in a private directory beside the output. Failed builds
remove staging and leave the requested output absent; successful builds rename
the root into place. The final lock is stored at
`ROOT/var/lib/adpm/system-lock.json`. The existing target-root relocation support
rebases package records on the next install/lifecycle operation. Package hooks
can have side effects outside staging; this publication mechanism is not a host
snapshot or a sandbox.

Not included: partitioning, bootloader installation, initramfs generation,
bootability checks, automatic package compilation from system manifests,
build-graph scheduling, or whole-system rollback.
