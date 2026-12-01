#!/bin/bash
set -eu
mkdir -p "$ADPM_ROOT/etc/base-system"
if [ ! -e "$ADPM_ROOT/etc/base-system/settings.conf" ]; then
    printf 'enabled=true\n' > "$ADPM_ROOT/etc/base-system/settings.conf"
fi
