# Platform build guide

Build and run the Go CLI on Linux or macOS. The package platform names are
`linux-x86_64`, `linux-aarch64`, `darwin-x86_64`, and `darwin-arm64`.
Windows installation is not supported by the current Unix permission layer.

## Build the CLI

From the repository root, with the Go toolchain required by `go.mod` installed:

```sh
go version
./build.sh
./adpm --help
./adpm doctor
```

The first build needs access to the Go module dependencies. `build.sh` writes
`./adpm` and uses a temporary-directory build cache; set `ADPM_BUILD_CACHE` to
choose another cache. Building the CLI does not install packages or require root.

## Linux

Use native binaries compiled for the target architecture. For a minimal package,
gzip avoids requiring an external compressor:

```sh
./adpm build --name echo-demo --version 1.0.0 --binaries /bin/echo \
  --compress gzip --output dist
./adpm validate dist/echo-demo-1.0.0.adpm
```

The builder detects the host platform when `--platform` is omitted. Linux native
dependency discovery uses `ldd` with a `readelf` fallback; relocation requires
`patchelf`. Supply these tools before using `--detect-dependencies --relocate`.
Inspect only trusted native binaries with host dependency-discovery tools.

For a target filesystem, use `--payload` and `install --root` as shown in the
[dependency resolution guide](dependency-resolution.md). Declare the target's
libc, loader, and ABI requirements explicitly; excluding system libraries from
bundling does not establish that they exist in that target.

## macOS

Build with the same `./build.sh` command. Use `darwin-arm64` for Apple Silicon
payloads and `darwin-x86_64` for Intel payloads. Native library discovery requires
`otool`, and relocation requires `install_name_tool`, available with Apple's
developer tools. Check that the intended tools are on `PATH` using `adpm doctor`.

```sh
./adpm build --name echo-demo --version 1.0.0 --binaries /bin/echo \
  --compress gzip --output dist
./adpm validate dist/echo-demo-1.0.0.adpm
```

When packaging third-party libraries, supply paths from the installation that
matches the desired architecture. Do not infer architecture solely from a
Homebrew prefix. A Rosetta process and a native process can select different
toolchains and dependencies.

## Optional package tools

| Operation | Tools |
| --- | --- |
| Default Zstandard archives | `zstd` |
| XZ archives | `xz` |
| Legacy bzip2 creation | `bzip2` |
| Arch output | `bsdtar` and the selected `xz` or `zstd` compressor |
| RPM input | `rpm2cpio` |
| RPM/DEB output | `fpm` and its native packaging prerequisites |
| GPG signatures | `gpg` and a configured signing key |
| Shell/Python hooks | The hook's Bash, Python 3, or sash runtime |

Install the tools for the features you use through your host's normal tooling.
Ed25519 signing and gzip archive handling are implemented by the Go CLI.

## Cross-building and multi-platform payloads

Go architecture names differ from ADPM package platform names:

| ADPM platform | GOOS | GOARCH |
| --- | --- | --- |
| `linux-x86_64` | `linux` | `amd64` |
| `linux-aarch64` | `linux` | `arm64` |
| `darwin-x86_64` | `darwin` | `amd64` |
| `darwin-arm64` | `darwin` | `arm64` |

For example, to compile the CLI for Linux ARM64:

```sh
mkdir -p dist
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o dist/adpm-linux-arm64 ./cmd/adpm
```

Cross-compilation is a build check, not a runtime test. Run tests on the target
OS and architecture before distribution. `adpm build --platform` labels and
selects payloads; it does not recompile them. Build application binaries and
libraries with their native toolchains first, package each platform separately,
then combine them with `adpm merge`.

## Verification

```sh
tests/run.sh
```

The suite runs Go unit/conversion tests and shell lifecycle integration tests.
Integration tests need Bash, Python 3, and `zstd`; optional conversion tests can
skip when their external tools are absent. Inspect skips with `go test -v ./...`
when validating conversion coverage. Test both Linux and macOS; one host cannot
exercise the other's native behavior.

Native RPM and pacman integration scripts mutate the native package database.
Run them only in the disposable containers described in the README, with their
explicit container opt-in variables. They are separate from `tests/run.sh`.
