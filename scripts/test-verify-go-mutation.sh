#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Seeded RED/GREEN proof for scripts/verify-go-mutation.sh (#12386).
# Builds a scratch Go module (module example.test/mutseed) with one
# well-tested function (Add: the arith mutant is killed, GREEN) and one
# tautologically tested predicate (Allowed: the cond mutant survives,
# RED with an exact file:line:col:OP pointer). The verifier runs against
# the scratch module through its documented seams
# (ESHU_MUTATION_MODULE_DIR, ESHU_MUTATION_FILES, ESHU_MUTATION_BASELINE),
# so the real mutator binary, apply path, and go test loop prove the
# production path, not a stand-in. A fourth case points the baseline seam
# at a nonexistent file and proves the verifier fails closed (exit 2).
# Needs go; the mutator is stdlib-only, so no network is used.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
verifier="${repo_root}/scripts/verify-go-mutation.sh"

export TMPDIR="${TMPDIR:-$HOME/.cache/eshu-goal-tmp}"
mkdir -p "${TMPDIR}"

tmp_root="$(mktemp -d)"
trap 'rm -rf "${tmp_root}" 2>/dev/null || true' EXIT

scratch="${tmp_root}/seed"
mkdir -p "${scratch}/internal/reducer"
printf 'module example.test/mutseed\n\ngo 1.22\n' >"${scratch}/go.mod"
printf 'package reducer\n\nfunc Add(a, b int) int {\n\treturn a + b\n}\n' >"${scratch}/internal/reducer/calc.go"
printf 'package reducer\n\nimport "testing"\n\nfunc TestAddKillsArithMutant(t *testing.T) {\n\tif got := Add(2, 3); got != 5 {\n\t\tt.Fatalf("Add(2, 3) = %%d, want 5", got)\n\t}\n}\n' >"${scratch}/internal/reducer/calc_test.go"
printf 'package reducer\n\nfunc Allowed(role string) bool {\n\treturn role == "admin"\n}\n' >"${scratch}/internal/reducer/auth.go"
printf 'package reducer\n\nimport "testing"\n\nfunc TestAllowedTautology(t *testing.T) {\n\tif got := Allowed("admin"); got != true && got != false {\n\t\tt.Fatalf("impossible value %%v", got)\n\t}\n}\n' >"${scratch}/internal/reducer/auth_test.go"

pass=0
fail=0
out="${tmp_root}/out.txt"

# run_case <want-exit> <name> [pattern]: run the verifier against the
# scratch module with the scratch baseline and check exit + output.
# FILES_SEED, when set, replaces the mutated-file list.
run_case() {
  want="$1" name="$2" pattern="${3:-}" rc=0 ok=1
  ESHU_MUTATION_MODULE_DIR="${scratch}" \
    ESHU_MUTATION_TOOL_DIR="${repo_root}/tools/go-mutate" \
    ESHU_MUTATION_FILES="${FILES_SEED}" \
    ESHU_MUTATION_BASELINE="${BASELINE_OVERRIDE:-${scratch}/baseline.txt}" \
    ESHU_MUTATION_MAX=50 \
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

: >"${scratch}/baseline.txt"

# --- GREEN: well-tested Add kills its arith mutant ---------------------------
FILES_SEED="internal/reducer/calc.go" \
  run_case 0 "GREEN: well-tested func kills its mutant" "killed=1"

# --- RED: tautological test lets the cond mutant survive ----------------------
FILES_SEED="internal/reducer/auth.go" \
  run_case 1 "RED: tautological test reports a survivor" "NEW SURVIVOR: internal/reducer/auth.go"
if ! rg -q -e "NEW SURVIVOR: internal/reducer/auth.go:[0-9]+:[0-9]+:cond" "${out}"; then
  printf 'not ok - survivor pointer lacks the file:line:col:OP shape\n' >&2
  sed 's/^/    | /' "${out}" >&2
  fail=$((fail + 1))
fi

# --- GREEN: the same survivor passes once baselined ----------------------------
rg -o -e "NEW SURVIVOR: [^ ]+" "${out}" | sed 's/^NEW SURVIVOR: //' | head -n 1 >"${scratch}/baseline.txt"
FILES_SEED="internal/reducer/auth.go" \
  run_case 0 "GREEN: baselined survivor passes" "baselined=1"

# --- RED: a missing baseline fails closed (exit 2 + named FIX) -----------------
BASELINE_OVERRIDE="${scratch}/no-such-baseline.txt" \
FILES_SEED="internal/reducer/calc.go" \
run_case 2 "RED: missing baseline fails closed" "baseline not found"
if ! rg -q -e "FIX:" "${out}"; then
  printf 'not ok - missing-baseline output lacks the FIX: line\n' >&2
  sed 's/^/    | /' "${out}" >&2
  fail=$((fail + 1))
fi

printf 'pass=%d fail=%d\n' "${pass}" "${fail}"
[ "${fail}" -eq 0 ]
