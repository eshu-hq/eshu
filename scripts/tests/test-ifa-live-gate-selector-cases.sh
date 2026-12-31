#!/usr/bin/env bash
# Focused shell checks for scripts/lib/ifa/live-gate-selector-cases.sh.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
lib="${repo_root}/scripts/lib/ifa/live-gate-selector-cases.sh"

bash -n "${lib}"
for entry in \
  'specs/ifa-family-registry.v1.yaml' \
  'go/internal/storage/postgres/ingestion/store.go' \
  'go/internal/storage/postgres/ingestion/queries.go' \
  'go/internal/storage/postgres/ingestion/flux_cross_repo_telemetry.go' \
  'go/internal/storage/postgres/relationship/reopen_correlation.go' \
  'go/internal/storage/postgres/code/valueflow/call_intent_writer.go'; do
  rg -Fq "${entry}" "${lib}"
done
if rg -Fq 'scripts/lib/ifa_family_registry/' "${lib}"; then
  echo "stale scripts/lib/ifa_family_registry/ seam remained in ${lib}" >&2
  exit 1
fi
