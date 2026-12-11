#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Seeded RED/GREEN proof for scripts/verify-go-deadcode.sh (#12383).
# Each case builds a scratch Go module (module example.test/seed) with one
# main package and one helper package, so the real tree is never written
# and the 18s whole-tree deadcode run never blocks the self-test. The
# verifier runs against the scratch module through its documented seams
# (ESHU_DEADCODE_REPO_ROOT, ESHU_DEADCODE_MODULE_DIR,
# ESHU_DEADCODE_BASELINE, ESHU_DEADCODE_PKGS); the real deadcode binary
# loads the scratch packages, so the RED cases prove the production path,
# not a stand-in. A fourth case points the baseline seam at a nonexistent
# file and proves the verifier fails closed (exit 2). Needs go and
# deadcode.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
verifier="${repo_root}/scripts/verify-go-deadcode.sh"

# --- Pin parity: verifier default == go.mod x/tools == workflow install -----
verifier_pin="$(rg -o 'ESHU_DEADCODE_VERSION:-v[0-9]+\.[0-9]+\.[0-9]+' "${verifier}" | head -n 1 | rg -o 'v[0-9]+\.[0-9]+\.[0-9]+' | head -n 1)"
gomod_pin="$(rg -o 'golang\.org/x/tools v[0-9]+\.[0-9]+\.[0-9]+' "${repo_root}/go/go.mod" | head -n 1 | rg -o 'v[0-9]+\.[0-9]+\.[0-9]+' | head -n 1)"
workflow_pins="$(rg -o 'cmd/deadcode@v[0-9]+\.[0-9]+\.[0-9]+' "${repo_root}/.github/workflows/go-deadcode.yml" | rg -o 'v[0-9]+\.[0-9]+\.[0-9]+' | sort -u)"
workflow_pin="$(printf '%s\n' "${workflow_pins}" | head -n 1)"
if [ "$(printf '%s\n' "${workflow_pins}" | wc -l | tr -d ' ')" -ne 1 ]; then
  printf 'test-verify-go-deadcode: pin parity FAIL: mixed workflow deadcode pins (%s)\n' "${workflow_pins}" >&2
  exit 1
fi
if [ -z "${verifier_pin}" ] || [ -z "${gomod_pin}" ] || [ -z "${workflow_pin}" ]; then
  printf 'test-verify-go-deadcode: pin parity: could not resolve pins (verifier=%q gomod=%q workflow=%q)\n' "${verifier_pin}" "${gomod_pin}" "${workflow_pin}" >&2
  exit 2
fi
if [ "${verifier_pin}" != "${gomod_pin}" ] || [ "${verifier_pin}" != "${workflow_pin}" ]; then
  printf 'test-verify-go-deadcode: pin parity FAIL: verifier=%s go.mod=%s workflow=%s (all three must match)\n' "${verifier_pin}" "${gomod_pin}" "${workflow_pin}" >&2
  exit 1
fi
printf 'pin parity: deadcode %s (verifier, go.mod, workflow agree)\n' "${verifier_pin}"
export TMPDIR="${TMPDIR:-$HOME/.cache/eshu-goal-tmp}"
mkdir -p "${TMPDIR}"

tmp_root="$(mktemp -d)"
trap 'rm -rf "${tmp_root}" 2>/dev/null || true' EXIT
export GIT_TRACE2_EVENT=0 GIT_TRACE2_PERF=0 GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
export GIT_AUTHOR_NAME=t GIT_AUTHOR_EMAIL=t@example.invalid
export GIT_COMMITTER_NAME=t GIT_COMMITTER_EMAIL=t@example.invalid
unset ESHU_DEADCODE_REPO_ROOT ESHU_DEADCODE_MODULE_DIR ESHU_DEADCODE_BASELINE ESHU_DEADCODE_PKGS

if ! command -v deadcode >/dev/null 2>&1 && [ -z "${ESHU_DEADCODE_BIN:-}" ]; then
  printf 'test-verify-go-deadcode: deadcode not found and ESHU_DEADCODE_BIN unset\n' >&2
  exit 2
fi

scratch="${tmp_root}/seed"
mkdir -p "${scratch}/cmd/app" "${scratch}/lib"
printf 'module example.test/seed\n\ngo 1.22\n' >"${scratch}/go.mod"
printf 'package main\n\nimport "example.test/seed/lib"\n\nfunc main() { lib.Live() }\n' >"${scratch}/cmd/app/main.go"
printf 'package lib\n\n// Live is reachable from main.\nfunc Live() {}\n' >"${scratch}/lib/lib.go"

pass=0
fail=0
out="${tmp_root}/out.txt"

# run_case <want-exit> <name> [pattern]: run the verifier against the
# scratch module with the scratch baseline and check exit + output.
# BASELINE_OVERRIDE, when set, replaces the scratch baseline path.
run_case() {
  local want="$1" name="$2" pattern="${3:-}" rc=0 ok=1
  ESHU_DEADCODE_REPO_ROOT="${scratch}" \
    ESHU_DEADCODE_MODULE_DIR="${scratch}" \
    ESHU_DEADCODE_BASELINE="${BASELINE_OVERRIDE:-${scratch}/baseline.txt}" \
    ESHU_DEADCODE_PKGS="./..." \
    bash "${verifier}" >"${out}" 2>&1 || rc=$?
  [ "${rc}" -eq "${want}" ] || ok=0
  if [ -n "${pattern}" ] && ! rg -q -e "${pattern}" "${out}"; then ok=0; fi
  if [ "${ok}" -eq 1 ]; then
    printf 'ok - %s\n' "${name}"
    pass=$((pass + 1))
  else
    printf 'not ok - %s (exit %s, want %s, pattern %q)\n' "${name}" "${rc}" "${want}" "${pattern}" >&2
    sed 's/^/    | /' "${out}" >&2
    fail=$((fail + 1))
  fi
}

# --- GREEN: nothing unreachable beyond the empty baseline --------------------
: >"${scratch}/baseline.txt"
run_case 0 "GREEN: clean module passes against an empty baseline" "PASS"

# --- RED: a newly added unreachable exported function fails ------------------
printf 'package lib\n\n// Live is reachable from main.\nfunc Live() {}\n\n// NewDead is reachable from nothing.\nfunc NewDead() {}\n' >"${scratch}/lib/lib.go"
run_case 1 "RED: new unreachable exported func fails" "NewDead"

# --- GREEN: the same function passes once baselined ---------------------------
dead_line="$(ESHU_DEADCODE_REPO_ROOT="${scratch}" \
  ESHU_DEADCODE_MODULE_DIR="${scratch}" \
  ESHU_DEADCODE_BASELINE="${scratch}/baseline.txt" \
  ESHU_DEADCODE_PKGS="./..." \
  bash "${verifier}" --print-current 2>/dev/null | rg -e "NewDead" || true)"
if [ -z "${dead_line}" ]; then
  printf 'not ok - harness could not capture the NewDead finding\n' >&2
  fail=$((fail + 1))
else
  printf '%s\n' "${dead_line}" >"${scratch}/baseline.txt"
  run_case 0 "GREEN: baselined unreachable func passes" "PASS"
fi

# --- RED: a missing baseline fails closed (exit 2 + named FIX) ----------------
BASELINE_OVERRIDE="${scratch}/no-such-baseline.txt" \
  run_case 2 "RED: missing baseline fails closed" "baseline not found"
if ! rg -q -e "FIX: restore" "${out}"; then
  printf 'not ok - missing-baseline output lacks the FIX: restore line\n' >&2
  sed 's/^/    | /' "${out}" >&2
  fail=$((fail + 1))
fi

printf 'pass=%d fail=%d\n' "${pass}" "${fail}"
[ "${fail}" -eq 0 ]
