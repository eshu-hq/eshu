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
exec python3 "${script_dir}/lib/non_dsn_proof_events.py" run \
	--repo-root "${REPO_ROOT:-$(cd "${script_dir}/.." && pwd)}"
