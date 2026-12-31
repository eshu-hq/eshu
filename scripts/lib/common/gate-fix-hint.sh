#!/usr/bin/env bash
# gate-fix-hint.sh — shared FAIL:/FIX: emitter for scripts/verify/*.sh gates.
#
# Sourced, never executed. Gates that fail without naming the exact
# generator, helper, or command that fixes the violation cost agents extra
# turns; every gate failure must name its remediation in a greppable form:
#
#   FAIL: <what is wrong>
#   FIX: <exact command, helper, or file to run or edit>
#
# Usage inside a gate (after `set -euo pipefail`):
#
#   # shellcheck source=scripts/lib/common/gate-fix-hint.sh
#   . "$(cd "$(dirname "$0")" && pwd)/lib/common/gate-fix-hint.sh"
#
#   go run ./cmd/my-gen -check || \
#     gate_fail_with_fix "generated file drifted" \
#       "go run ./cmd/my-gen -repo-root <repo> && git diff --exit-code"
#
# A gate that manages its own exit code can print only the hint and keep its
# own failure path:
#
#   gate_print_fix "scripts/dev/add-license-header.sh --fix"
#
# Both functions write to stderr and are safe under `set -u`.
if [ -n "${ESHU_GATE_FIX_HINT_SOURCED:-}" ]; then
  return 0 2>/dev/null || exit 0
fi
ESHU_GATE_FIX_HINT_SOURCED=1

# gate_fail_with_fix prints a FAIL:/FIX: block to stderr and returns 1 so a
# `|| gate_fail_with_fix ...` chain preserves the gate's failure. Never exits:
# the caller keeps its own `exit 1` so `set -e` semantics do not change.
gate_fail_with_fix() {
  if [ "$#" -ne 2 ]; then
    printf 'gate-fix-hint: usage: gate_fail_with_fix "<reason>" "<exact command>"\n' >&2
    return 2
  fi
  printf 'FAIL: %s\n' "$1" >&2
  printf 'FIX: %s\n' "$2" >&2
  return 1
}

# gate_print_fix prints only the FIX: line to stderr (for gates that already
# print their own failure detail) and returns 0.
gate_print_fix() {
  if [ "$#" -ne 1 ]; then
    printf 'gate-fix-hint: usage: gate_print_fix "<exact command>"\n' >&2
    return 2
  fi
  printf 'FIX: %s\n' "$1" >&2
  return 0
}

return 0 2>/dev/null || true
