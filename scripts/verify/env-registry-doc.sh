#!/usr/bin/env bash
#
# verify-env-registry-doc.sh - fail when the committed environment variable
# reference doc drifts from go/internal/env/registry.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"

# shellcheck source=scripts/lib/common/gate-fix-hint.sh
. "${repo_root}/scripts/lib/common/gate-fix-hint.sh"

(
  cd "${repo_root}/go"
  go test ./internal/env/registry -run '^TestEnvRegistryReferenceDocUpToDate$' -count=1
) || gate_fail_with_fix \
  "committed env-var reference doc drifted from go/internal/env/registry" \
  "bash scripts/generate/env-registry-doc.sh, then re-run bash scripts/verify/env-registry-doc.sh"
