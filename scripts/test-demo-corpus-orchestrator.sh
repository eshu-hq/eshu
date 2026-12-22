#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Hermetic contract test for scripts/demo-corpus-orchestrator.sh drain quiescence:
# verifies wait_for_drain checks supply_chain_impact_asset_dirty_triggers and
# blocks convergence while pending dirty triggers remain nonzero.

set -euo pipefail

script_dir=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
target="$script_dir/demo-corpus-orchestrator.sh"

grep -Fq 'SELECT count(*) FROM supply_chain_impact_asset_dirty_triggers;' "$target" || {
  echo "FAIL: demo-corpus-orchestrator.sh missing supply_chain_impact_asset_dirty_triggers drain query" >&2
  exit 1
}

grep -Fq '[ "$dirty_triggers" = "0" ]' "$target" || {
  echo "FAIL: demo-corpus-orchestrator.sh missing dirty_triggers == 0 quiescence guard" >&2
  exit 1
}

bash -n "$target"
echo "PASS: demo-corpus-orchestrator drain quiescence contract"
