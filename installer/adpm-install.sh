#!/bin/bash
# Self-extracting prologue. A concatenated archive follows the marker below.
# Lifecycle operations run in the adpm binary, which must be on PATH.
set -euo pipefail

if ! command -v adpm >/dev/null 2>&1; then
    echo "adpm install: adpm is not on PATH" >&2
    exit 127
fi

is_embedded() {
    local marker
    marker=$(grep -a -n "^__ADPM_ARCHIVE_BELOW__$" "$0" 2>/dev/null | cut -d: -f1 | tail -n1 || true)
    if [ -z "$marker" ]; then
        return 1
    fi
    local total
    total=$(wc -l < "$0" | tr -d ' ')
    [ "$total" -gt "$marker" ]
}

forwarded=false
for arg in "$@"; do
    case "$arg" in
        --list|--help|-h|--uninstall|--upgrade|--rollback) forwarded=true ;;
    esac
done

if [ "$forwarded" = false ] && [ "$#" -eq 0 ] && is_embedded; then
    tmp=$(mktemp)
    trap 'rm -f "$tmp"' EXIT
    marker=$(grep -a -n "^__ADPM_ARCHIVE_BELOW__$" "$0" | cut -d: -f1 | tail -n1)
    tail -n +$((marker + 1)) "$0" > "$tmp"
    adpm install "$tmp"
    exit $?
fi

exec adpm install "$@"
exit 0
__ADPM_ARCHIVE_BELOW__
