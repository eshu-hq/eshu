#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Hermetic behavioral test for scripts/run/demo-corpus-orchestrator.sh wait_for_drain:
# extracts and executes wait_for_drain with a stubbed psql_scalar to prove that
# pending supply_chain_impact_asset_dirty_triggers block convergence and that
# convergence succeeds once dirty triggers reach 0.

set -euo pipefail

script_dir=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
target="$script_dir/../run/demo-corpus-orchestrator.sh"

bash -n "$target"

wait_fn=$(awk '/^wait_for_drain\(\)/,/^}/' "$target")
if [ -z "$wait_fn" ]; then
  echo "FAIL: could not extract wait_for_drain from $target" >&2
  exit 1
fi

# Case 1: nonzero supply_chain_impact_asset_dirty_triggers must block drain until timeout.
if (
  settle_seconds=0
  poll_interval=1
  drain_timeout=1
  sleep() { :; }
  psql_scalar() {
    case "$1" in
      *"supply_chain_impact_asset_dirty_triggers"*) echo "2" ;;
      *"FROM shared_projection_intents;"*) echo "1" ;;
      *) echo "0" ;;
    esac
  }
  eval "$wait_fn"
  wait_for_drain "dirty-blocked" "final" >/dev/null 2>&1
); then
  echo "FAIL: wait_for_drain reported drained while supply_chain_impact_asset_dirty_triggers=2" >&2
  exit 1
fi

# Case 2: dirty_triggers 1 -> 0 must block poll 1 and converge on poll 2.
polls_file=$(mktemp)
trap 'rm -f "$polls_file"' EXIT
echo "0" >"$polls_file"
(
  settle_seconds=0
  poll_interval=1
  drain_timeout=3
  sleep() { :; }
  psql_scalar() {
    case "$1" in
      *"supply_chain_impact_asset_dirty_triggers"*)
        n=$(cat "$polls_file")
        n=$((n + 1))
        echo "$n" >"$polls_file"
        if [ "$n" -eq 1 ]; then
          echo "1"
        else
          echo "0"
        fi
        ;;
      *"FROM shared_projection_intents;"*) echo "1" ;;
      *) echo "0" ;;
    esac
  }
  eval "$wait_fn"
  wait_for_drain "dirty-drains" "final" >/dev/null
)
polls=$(cat "$polls_file")
if [ "$polls" -ne 2 ]; then
  echo "FAIL: wait_for_drain polled $polls time(s), want 2 (blocked on dirty=1, drained on dirty=0)" >&2
  exit 1
fi

echo "PASS: demo-corpus-orchestrator wait_for_drain dirty-trigger quiescence"
