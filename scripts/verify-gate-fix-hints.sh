#!/usr/bin/env bash
# verify-gate-fix-hints.sh — every scripts/verify-*.sh gate must name its fix.
#
# A gate that fails without an actionable `FIX:` line forces agents and
# contributors to read the gate's internals to find the generator, helper, or
# command that repairs the violation. This ratchet fails whenever a
# scripts/verify-*.sh script that is NOT on the committed legacy baseline
# lacks a `FIX:` hint (a literal `FIX:` line, or a `gate_fail_with_fix` /
# `gate_print_fix` call from scripts/lib/gate-fix-hint.sh).
#
# The baseline (specs/gate-fix-hint-baseline.txt) grandfathers the legacy
# gates that predate the helper. It holds plain basenames (no digests), so
# parallel branches merge textually, and it may only shrink: a baseline entry
# for a file that no longer exists, or that already carries a hint, fails
# with the exact line to delete. scripts/verify-formal-specs.sh is E5-owned
# and stays on the baseline until E5 adds its FIX: line.
#
# Test seams:
#   ESHU_GATE_FIX_HINTS_REPO_ROOT  tree to scan (default: this repository)
#   ESHU_GATE_FIX_HINTS_BASELINE   baseline file (default: specs baseline)
#
# Exit 0 when clean; 1 listing each offending script; 2 on tool/config error.
# Self-test: bash scripts/test-verify-gate-fix-hints.sh
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/lib/gate-fix-hint.sh
. "${script_dir}/lib/gate-fix-hint.sh"

repo_root="${ESHU_GATE_FIX_HINTS_REPO_ROOT:-$(cd "${script_dir}/.." && pwd)}"
baseline="${ESHU_GATE_FIX_HINTS_BASELINE:-${repo_root}/specs/gate-fix-hint-baseline.txt}"
self_name="verify-gate-fix-hints.sh"

if [ ! -f "$baseline" ]; then
  gate_fail_with_fix "baseline ${baseline} is missing" \
    "git checkout origin/main -- specs/gate-fix-hint-baseline.txt"
  exit 2
fi
if ! command -v rg >/dev/null 2>&1; then
  gate_fail_with_fix "rg not available in PATH" \
    "install ripgrep, then re-run bash scripts/verify-gate-fix-hints.sh"
  exit 2
fi

# Baseline membership: one basename per line, `#` comments and blanks ignored.
declare -A exempt=()
while IFS= read -r line; do
  line="${line%%#*}"
  line="${line//[[:space:]]/}"
  [ -n "$line" ] || continue
  exempt["$line"]=1
done <"$baseline"

status=0
checked=0
new_without_hint=()
stale_entries=()

for gate in "${repo_root}"/scripts/verify-*.sh; do
  name="$(basename "$gate")"
  [ "$name" = "$self_name" ] && continue
  checked=$((checked + 1))
  # A hint must be code, not prose: full-line `#` comments are stripped, so
  # a comment-only `FIX:` note cannot satisfy the ratchet, and the `FIX:`
  # token must not be the tail of a longer uppercase word (`PREFIX:` and
  # `SUFFIX:` merely contain `FIX:`). Helpers match as call sites.
  if rg -v '^[[:space:]]*#' "$gate" | rg -q '(^|[^A-Z0-9_])FIX:|\bgate_fail_with_fix\b|\bgate_print_fix\b'; then
    if [ -n "${exempt[$name]:-}" ]; then
      stale_entries+=("$name")
    fi
    continue
  fi
  if [ -z "${exempt[$name]:-}" ]; then
    new_without_hint+=("$name")
  fi
done

# A baseline row is stale when its file is gone (renamed or deleted upstream);
# a row whose gate already carries a hint is caught in the scan loop above.
while IFS= read -r line; do
  stripped="${line%%#*}"
  stripped="${stripped//[[:space:]]/}"
  [ -n "$stripped" ] || continue
  if [ ! -f "${repo_root}/scripts/${stripped}" ] && [ "$stripped" != "$self_name" ]; then
    stale_entries+=("$stripped (deleted upstream)")
  fi
done <"$baseline"

if [ "${#new_without_hint[@]}" -gt 0 ]; then
  {
    printf 'verify-gate-fix-hints: %d new verify gate(s) without a FIX: hint\n' \
      "${#new_without_hint[@]}"
    for name in "${new_without_hint[@]}"; do
      printf '  NO_FIX_HINT: scripts/%s\n' "$name"
    done
    printf '\nEvery scripts/verify-*.sh failure must name its remediation.\n'
  } >&2
  gate_print_fix "source scripts/lib/gate-fix-hint.sh and call gate_fail_with_fix \"<reason>\" \"<exact command>\" on the failure path of each listed script"
  status=1
fi

if [ "${#stale_entries[@]}" -gt 0 ]; then
  {
    if [ "${#stale_entries[@]}" -eq 1 ]; then
      printf 'verify-gate-fix-hints: 1 stale baseline entry\n'
    else
      printf 'verify-gate-fix-hints: %d stale baseline entries\n' "${#stale_entries[@]}"
    fi
    for name in "${stale_entries[@]}"; do
      printf '  STALE_BASELINE: %s\n' "$name"
    done
    printf '\nThe baseline may only shrink: delete each listed row.\n'
  } >&2
  gate_print_fix "delete the STALE_BASELINE row(s) from specs/gate-fix-hint-baseline.txt"
  status=1
fi

if [ "$status" -eq 0 ]; then
  printf 'verify-gate-fix-hints: PASS (%d gates checked)\n' "$checked"
fi
exit "$status"
