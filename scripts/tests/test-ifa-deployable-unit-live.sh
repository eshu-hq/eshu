#!/usr/bin/env bash
# Focused shell checks for scripts/lib/ifa/deployable-unit-live.sh.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
lib="${repo_root}/scripts/lib/ifa/deployable-unit-live.sh"

bash -n "${lib}"
grep_hit=0
if rg -Fq 'go/internal/storage/postgres/relationship/reopen_correlation.go' "${lib}"; then
  grep_hit=1
fi
test "${grep_hit}" -eq 1
rg -Fq 'ifa_deployable_unit_live_run_standalone_cell()' "${lib}"
