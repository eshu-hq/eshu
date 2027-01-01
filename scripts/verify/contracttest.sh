#!/usr/bin/env bash
set -euo pipefail

# shellcheck source=scripts/lib/common/gate-fix-hint.sh
. "$(cd "$(dirname "$0")" && pwd)/../lib/common/gate-fix-hint.sh"

repo_root="${ESHU_CONTRACTTEST_REPO_ROOT:-}"
if [ -z "$repo_root" ]; then
  repo_root="$(git -C "$(dirname "$0")" rev-parse --show-toplevel 2>/dev/null \
    || (cd "$(dirname "$0")/../.." && pwd))"
fi

go_dir="${ESHU_CONTRACTTEST_GO_DIR:-${repo_root}/go}"
spec="${ESHU_CONTRACTTEST_SPEC:-${repo_root}/specs/collector_fact_contract.v1.yaml}"

if [ -z "${ESHU_CONTRACTTEST_SPEC:-}" ]; then
  bash "${repo_root}/scripts/verify/collector-fact-contract.sh"
fi

cd "$go_dir"
go run ./internal/collector/conformance/contract/gen \
  -repo-root "$repo_root" \
  -spec "$spec" \
  -check || gate_fail_with_fix \
  "collector contract data.go drifted from ${spec}" \
  "go run ./internal/collector/conformance/contract/gen -repo-root ${repo_root} -spec ${spec}"
