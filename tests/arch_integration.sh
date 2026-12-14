#!/usr/bin/env bash
# Only for disposable Arch containers: this installs/upgrades/removes a fixture.
set -euo pipefail
[[ "${ADPM_ARCH_TEST_CONTAINER:-}" == 1 ]] || { echo 'Run in a disposable Arch container with ADPM_ARCH_TEST_CONTAINER=1' >&2; exit 1; }
ADPM_BIN="${ADPM_BIN:-/usr/local/bin/adpm}"
TEST_ROOT="$(mktemp -d)"
export ADPM_DB="$TEST_ROOT/db"
for version in 1 2; do
    stage="$TEST_ROOT/stage-$version"
    mkdir -p "$stage/etc" "$stage/usr/share/adpm-arch-fixture"
    cat > "$stage/.PKGINFO" <<EOF
pkgname = adpm-arch-fixture
pkgbase = adpm-arch-fixture
pkgver = $version.0-1
pkgdesc = ADPM disposable Arch fixture
arch = x86_64
builddate = 1700000000
packager = ADPM integration test
size = 100
license = MIT
backup = etc/adpm-arch-fixture.conf
xdata = pkgtype=pkg
EOF
    cat > "$stage/.INSTALL" <<'SCRIPT'
post_install() { echo "installed $1" > /tmp/adpm-arch-hook; }
post_upgrade() { echo "upgraded $1 from $2" > /tmp/adpm-arch-hook; }
post_remove() { echo "removed $1" > /tmp/adpm-arch-hook; }
SCRIPT
    echo "vendor $version" > "$stage/etc/adpm-arch-fixture.conf"
    echo 'payload' > "$stage/usr/share/adpm-arch-fixture/file"
    ln "$stage/usr/share/adpm-arch-fixture/file" "$stage/usr/share/adpm-arch-fixture/hardlink"
    ln -s file "$stage/usr/share/adpm-arch-fixture/symlink"
    if [[ $version == 1 ]]; then
        bsdtar -cJf "$TEST_ROOT/native-1.pkg.tar.xz" -C "$stage" .PKGINFO .INSTALL etc usr
    else
        bsdtar --zstd -cf "$TEST_ROOT/native-2.pkg.tar.zst" -C "$stage" .PKGINFO .INSTALL etc usr
    fi
done
"$ADPM_BIN" convert "$TEST_ROOT/native-1.pkg.tar.xz" --inpkg arch --outpkg adpm --output "$TEST_ROOT/converted.adpm"
[[ ! -e /tmp/adpm-arch-hook ]]
for format in xz zst; do
    "${ADPM_BIN}" convert "$TEST_ROOT/converted.adpm" --inpkg adpm --outpkg "arch.$format" --output "$TEST_ROOT/roundtrip.pkg.tar.$format"
    pacman -Qip "$TEST_ROOT/roundtrip.pkg.tar.$format" > /dev/null
done
"$ADPM_BIN" pacman sync --json > "$TEST_ROOT/baseline.json"
"$ADPM_BIN" pacman install-file "$TEST_ROOT/roundtrip.pkg.tar.xz" --yes --json > "$TEST_ROOT/installed.json"
[[ "$(cat /tmp/adpm-arch-hook)" == 'installed 1.0-1' ]]
pacman -Qkk adpm-arch-fixture
echo 'local edits' > /etc/adpm-arch-fixture.conf
pacman -U --noconfirm "$TEST_ROOT/native-2.pkg.tar.zst"
[[ "$(cat /tmp/adpm-arch-hook)" == 'upgraded 2.0-1 from 1.0-1' ]]
"$ADPM_BIN" pacman sync --json > "$TEST_ROOT/upgraded.json"
"$ADPM_BIN" pacman accept-config /etc/adpm-arch-fixture.conf --json > "$TEST_ROOT/accepted.json"
[[ "$(cat /etc/adpm-arch-fixture.conf)" == 'vendor 2' ]]
echo 'edits after upgrade' > /etc/adpm-arch-fixture.conf
"$ADPM_BIN" pacman remove adpm-arch-fixture --yes --json > "$TEST_ROOT/removed.json"
[[ "$(cat /tmp/adpm-arch-hook)" == 'removed 2.0-1' ]]
python3 - "$TEST_ROOT" <<'PY'
import glob, json, pathlib, sys
root = pathlib.Path(sys.argv[1])
def load(name):
    return json.loads((root / (name + '.json')).read_text())
def config(s):
    return next(c for c in s['configs'] if c['path'] == '/etc/adpm-arch-fixture.conf')
installed, upgraded, accepted, removed = map(load, ['installed', 'upgraded', 'accepted', 'removed'])
assert any(c['package'] == 'adpm-arch-fixture.x86_64' and c['kind'] == 'installed' for c in installed['changes'])
assert config(installed)['status'] == 'unchanged'
assert config(upgraded)['status'] == 'modified' and config(upgraded)['pacnew_sha256']
assert config(accepted)['status'] == 'unchanged'
backups = glob.glob('/etc/adpm-arch-fixture.conf.adpm-backup-*')
assert len(backups) == 1 and pathlib.Path(backups[0]).read_text() == 'local edits\n'
assert config(removed)['orphaned'] and config(removed)['pacsave_sha256']
print('Real Arch conversion, scripts, install/upgrade/config acceptance/removal passed')
PY
