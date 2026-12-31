#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Runtime half of the non_dsn_proofs ledger list (#12600): run the unit-lane
# entries with `go test -json` and fail on any declared test that skips, fails,
# or reports no pass. Needs Go; no Docker or database. REPO_ROOT overrides the
# repository root for fixture trees.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/lib/common/gate-fix-hint.sh
. "${script_dir}/../lib/common/gate-fix-hint.sh"

status=0
python3 "${script_dir}/../lib/non_dsn_proof_events.py" run \
	--repo-root "${REPO_ROOT:-$(cd "${script_dir}/../.." && pwd)}" || status=$?
if [ "${status}" -ne 0 ]; then
	gate_print_fix "make each test named above run and pass without ESHU_* env, or move its file from non_dsn_proofs to a ledger row in specs/live-tests.v1.yaml; then bash scripts/verify/non-dsn-proofs.sh"
fi
exit "${status}"
