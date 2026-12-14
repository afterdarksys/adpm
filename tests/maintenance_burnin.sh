#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
iterations="${ADPM_BURNIN_ITERATIONS:-20}"
case "$iterations" in ''|*[!0-9]*) echo 'ADPM_BURNIN_ITERATIONS must be a positive integer' >&2; exit 2;; esac
if [ "$iterations" -lt 1 ]; then exit 2; fi
# Uses disposable prepared roots and child processes, never the host package DB.
go test ./internal/install -count="$iterations" -timeout=30m \
  -run 'Test(ConfigMergeConflictAndRemoval|ResolvedConfigsAndConflictRecovery|RuntimeCycleUnpackedBeforeConfigureAndRemovedTogether|ReplacementOwnershipAndRecovery|ProcessInterruptionRecovery|FailedUpgradeRetainsPreviousRollback)$'
