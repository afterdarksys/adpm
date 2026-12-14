#!/usr/bin/env bash
# Run only inside a disposable RPM-based container; this changes its RPM database.
set -euo pipefail
if [[ "${ADPM_RPM_TEST_CONTAINER:-}" != 1 ]]; then
    echo 'Set ADPM_RPM_TEST_CONTAINER=1 inside a disposable RPM container.' >&2
    exit 1
fi
ADPM_BIN="${ADPM_BIN:-/usr/local/bin/adpm}"
TEST_ROOT="$(mktemp -d)"
export ADPM_DB="$TEST_ROOT/db"
mkdir -p "$TEST_ROOT/rpmbuild/SPECS"
cat > "$TEST_ROOT/rpmbuild/SPECS/fixture.spec" <<'SPEC'
Name: adpm-rpm-fixture
Version: %{fixture_version}
Release: 1
Summary: ADPM native synchronization integration fixture
License: MIT
BuildArch: noarch

%description
Disposable fixture for native RPM lifecycle integration tests.

%install
mkdir -p %{buildroot}/etc
echo 'vendor version %{version}' > %{buildroot}/etc/adpm-rpm-fixture.conf

%files
%config(noreplace) /etc/adpm-rpm-fixture.conf
SPEC
for version in 1 2; do
    rpmbuild -bb --define "_topdir $TEST_ROOT/rpmbuild" --define "fixture_version $version" "$TEST_ROOT/rpmbuild/SPECS/fixture.spec" > /dev/null
done
"$ADPM_BIN" rpm sync --json > "$TEST_ROOT/baseline.json"
rpm -i "$TEST_ROOT/rpmbuild/RPMS/noarch/adpm-rpm-fixture-1-1.noarch.rpm"
"$ADPM_BIN" rpm sync --json > "$TEST_ROOT/installed.json"
echo 'local edits' > /etc/adpm-rpm-fixture.conf
rpm -U "$TEST_ROOT/rpmbuild/RPMS/noarch/adpm-rpm-fixture-2-1.noarch.rpm"
"$ADPM_BIN" rpm sync --json > "$TEST_ROOT/upgraded.json"
"$ADPM_BIN" rpm accept-config /etc/adpm-rpm-fixture.conf --json > "$TEST_ROOT/accepted.json"
echo 'edits after upgrade' > /etc/adpm-rpm-fixture.conf
rpm -e adpm-rpm-fixture
"$ADPM_BIN" rpm sync --json > "$TEST_ROOT/removed.json"
python3 - "$TEST_ROOT" <<'PY'
import glob, json, pathlib, sys
root = pathlib.Path(sys.argv[1])
def load(name):
    return json.loads((root / (name + '.json')).read_text())
def config(snapshot):
    return next(c for c in snapshot['configs'] if c['path'] == '/etc/adpm-rpm-fixture.conf')
installed, upgraded, accepted, removed = map(load, ['installed', 'upgraded', 'accepted', 'removed'])
assert any(c['package'] == 'adpm-rpm-fixture.noarch' and c['kind'] == 'installed' for c in installed['changes'])
assert config(installed)['status'] == 'unchanged'
assert config(upgraded)['status'] == 'modified' and config(upgraded)['rpmnew_sha256']
assert any(c['package'] == 'adpm-rpm-fixture.noarch' and c['kind'] == 'changed' for c in upgraded['changes'])
assert config(accepted)['status'] == 'unchanged'
backups = glob.glob('/etc/adpm-rpm-fixture.conf.adpm-backup-*')
assert len(backups) == 1 and pathlib.Path(backups[0]).read_text() == 'local edits\n'
assert any(c['package'] == 'adpm-rpm-fixture.noarch' and c['kind'] == 'removed' for c in removed['changes'])
assert config(removed)['orphaned'] and config(removed)['rpmsave_sha256']
print('Real RPM install/upgrade/config acceptance/removal integration passed')
PY
