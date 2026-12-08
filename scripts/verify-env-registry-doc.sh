#!/usr/bin/env bash
#
# verify-env-registry-doc.sh - fail when the committed environment variable
# reference doc drifts from go/internal/envregistry.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

# shellcheck source=scripts/lib/gate-fix-hint.sh
. "${repo_root}/scripts/lib/gate-fix-hint.sh"

(
  cd "${repo_root}/go"
  go test ./internal/envregistry -run '^TestEnvRegistryReferenceDocUpToDate$' -count=1
) || gate_fail_with_fix \
  "committed env-var reference doc drifted from go/internal/envregistry" \
  "bash scripts/generate-env-registry-doc.sh, then re-run bash scripts/verify-env-registry-doc.sh"
