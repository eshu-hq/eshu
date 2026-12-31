#!/usr/bin/env bash
# Focused shell checks for scripts/lib/ifa/deployable-unit-live-diagnostics.sh.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
lib="${repo_root}/scripts/lib/ifa/deployable-unit-live-diagnostics.sh"

bash -n "${lib}"
rg -Fq 'go/internal/storage/postgres/relationship/reopen_correlation.go' "${lib}"
rg -Fq 'ifa_deployable_unit_live_report_correlation_reopen()' "${lib}"
