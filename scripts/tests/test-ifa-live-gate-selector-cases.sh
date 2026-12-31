#!/usr/bin/env bash
# Focused shell checks for scripts/lib/ifa/live-gate-selector-cases.sh.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
lib="${repo_root}/scripts/lib/ifa/live-gate-selector-cases.sh"

bash -n "${lib}"
for entry in \
  'go/internal/storage/postgres/ingestion/store.go' \
  'go/internal/storage/postgres/ingestion/queries.go' \
  'go/internal/storage/postgres/ingestion/flux_cross_repo_telemetry.go' \
  'go/internal/storage/postgres/relationship/reopen_correlation.go'; do
  rg -Fq "${entry}" "${lib}"
done
