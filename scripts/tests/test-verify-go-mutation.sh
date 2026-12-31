#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Seeded RED/GREEN proof for scripts/verify/go-mutation.sh (#12386).
# Builds a scratch Go module (module example.test/mutseed) with one
# well-tested function (Add: the arith mutant is killed, GREEN) and one
# tautologically tested predicate (Allowed: the cond mutant survives,
# RED with an exact file:line:col:OP pointer). The verifier runs against
# the scratch module through its documented seams
# (ESHU_MUTATION_MODULE_DIR, ESHU_MUTATION_FILES, ESHU_MUTATION_BASELINE),
# so the real mutator binary, apply path, and go test loop prove the
# production path, not a stand-in. Further cases prove the verifier
# fails closed (exit 2) without a baseline and on an unparsable
# in-scope file, classifies a build-breaking string-arith mutant
# INVALID instead of KILLED, keeps a build-tagged file excluded so its
# mutant honestly SURVIVES, starts no new test after a killed mutant's
# first failure (-failfast, #12625), and leaves the tree byte-identical when
# SIGTERM lands mid-run (the -overlay mechanism never writes it).
# Needs go; the mutator is stdlib-only, so no network is used.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
verifier="${repo_root}/scripts/verify/go-mutation.sh"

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
# String arith: the + -> - mutant does not compile, so it must classify
# INVALID (exit 2), never KILLED.
printf 'package reducer\n\nfunc Join(a, b string) string {\n\treturn a + b\n}\n' >"${scratch}/internal/reducer/str.go"
printf 'package reducer\n\nimport "testing"\n\nfunc TestJoin(t *testing.T) {\n\tif got := Join("a", "b"); got != "ab" {\n\t\tt.Fatalf("Join = %%q, want ab", got)\n\t}\n}\n' >"${scratch}/internal/reducer/str_test.go"
# Build-tagged duplicate of Add: the file is excluded by its constraint.
# Preserving comments keeps it excluded (mutant SURVIVES); stripping the
# constraint would break the build (a false KILLED or INVALID).
printf '//go:build nevermatch12345\n\npackage reducer\n\nfunc Add(a, b int) int {\n\treturn a + b\n}\n' >"${scratch}/internal/reducer/tagged.go"
# Unparsable in-scope file: enumeration must fail closed (exit 2), not PASS.
mkdir -p "${scratch}/internal/reducer/broken"
printf 'package broken\n\nfunc Oops( {\n' >"${scratch}/internal/reducer/broken/broken.go"
# Fail-fast package (#12625): the first test kills the Sub mutant and
# sets a flag; the second test would then sleep past the per-run
# timeout. Without -failfast the mutant run times out and classifies
# INVALID; with it, the second test never starts and the mutant is KILLED.
mkdir -p "${scratch}/internal/reducer/fastpkg"
printf 'package fastpkg\n\nfunc Sub(a, b int) int {\n\treturn a - b\n}\n' >"${scratch}/internal/reducer/fastpkg/sub.go"
printf 'package fastpkg\n\nimport (\n\t"testing"\n\t"time"\n)\n\nvar killed bool\n\nfunc TestASubKills(t *testing.T) {\n\tif got := Sub(5, 3); got != 2 {\n\t\tkilled = true\n\t\tt.Fatalf("Sub(5, 3) = %%d, want 2", got)\n\t}\n}\n\nfunc TestBSlowAfterKill(t *testing.T) {\n\tif killed {\n\t\ttime.Sleep(60 * time.Second)\n\t}\n}\n' >"${scratch}/internal/reducer/fastpkg/sub_test.go"
# Slow package for the SIGTERM probe: one mutant, a 12s test, so the
# clean phase ends well before the kill lands in the mutant phase.
mkdir -p "${scratch}/internal/reducer/slowpkg"
printf 'package slowpkg\n\nfunc Add(a, b int) int {\n\treturn a + b\n}\n' >"${scratch}/internal/reducer/slowpkg/slow.go"
printf 'package slowpkg\n\nimport (\n\t"testing"\n\t"time"\n)\n\nfunc TestSlowAdd(t *testing.T) {\n\ttime.Sleep(12 * time.Second)\n\tif got := Add(2, 3); got != 5 {\n\t\tt.Fatalf("Add(2, 3) = %%d, want 5", got)\n\t}\n}\n' >"${scratch}/internal/reducer/slowpkg/slow_test.go"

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
    ESHU_MUTATION_TEST_TIMEOUT="${TEST_TIMEOUT_SEED:-300s}" \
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

# expect_line <name> <regex>: the last verifier output holds a matching line.
expect_line() {
  if rg -q -e "$2" "${out}"; then
    printf 'ok - %s\n' "$1"
    pass=$((pass + 1))
  else
    printf 'not ok - %s (no line matches %q)\n' "$1" "$2" >&2
    sed 's/^/    | /' "${out}" >&2
    fail=$((fail + 1))
  fi
}

: >"${scratch}/baseline.txt"

# --- GREEN: well-tested Add kills its arith mutant ---------------------------
FILES_SEED="internal/reducer/calc.go" \
  run_case 0 "GREEN: well-tested func kills its mutant" "killed=1"
expect_line "GREEN: killed verdict streams with file:line:col:OP" \
  '^MUTANT 1/1 internal/reducer/calc\.go:[0-9]+:[0-9]+:[a-z-]+ killed$'

# --- RED: tautological test lets the cond mutant survive ----------------------
FILES_SEED="internal/reducer/auth.go" \
  run_case 1 "RED: tautological test reports a survivor" "NEW SURVIVOR: internal/reducer/auth.go"
expect_line "RED: survived verdict streams" \
  '^MUTANT 1/1 internal/reducer/auth\.go:[0-9]+:[0-9]+:cond survived$'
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

# --- RED: an unparsable in-scope file fails enumeration closed (exit 2) -------
FILES_SEED="internal/reducer/broken/broken.go" \
  run_case 2 "RED: unparsable in-scope file fails closed" "enumeration failed"

# --- RED: a build-breaking mutant is INVALID (exit 2), never KILLED -----------
FILES_SEED="internal/reducer/str.go" \
  run_case 2 "RED: string-arith compile-break mutant is INVALID" "INVALID internal/reducer/str.go"
expect_line "RED: invalid verdict streams" \
  '^MUTANT 1/1 internal/reducer/str\.go:[0-9]+:[0-9]+:[a-z-]+ invalid$'

# --- RED: a build-tagged file stays excluded, so its mutant SURVIVES ----------
: >"${scratch}/baseline.txt"
FILES_SEED="internal/reducer/tagged.go" \
  run_case 1 "RED: build-tagged mutant survives (constraint preserved)" "NEW SURVIVOR: internal/reducer/tagged.go"

# --- P3: nested child mutants must not leak into the parent package row -----
mkdir -p "${scratch}/internal/reducer/nestchild"
printf 'package reducer\n\nfunc PcountAdd(a, b int) int {\n\treturn a + b\n}\n' >"${scratch}/internal/reducer/pcount.go"
printf 'package reducer\n\nimport "testing"\n\nfunc TestPcountAdd(t *testing.T) {\n\tif got := PcountAdd(2, 3); got != 5 {\n\t\tt.Fatalf("PcountAdd(2, 3) = %%d, want 5", got)\n\t}\n}\n' >"${scratch}/internal/reducer/pcount_test.go"
printf 'package nestchild\n\nfunc NestAllowed(role string) bool {\n\treturn role == "admin"\n}\n' >"${scratch}/internal/reducer/nestchild/nest.go"
printf 'package nestchild\n\nimport "testing"\n\nfunc TestNestTautology(t *testing.T) {\n\tif got := NestAllowed("admin"); got != true && got != false {\n\t\tt.Fatalf("impossible value %%v", got)\n\t}\n}\n' >"${scratch}/internal/reducer/nestchild/nest_test.go"
: >"${scratch}/baseline.txt"
FILES_SEED="internal/reducer/pcount.go,internal/reducer/nestchild/nest.go" \
  run_case 1 "RED: nested child survivor reported" "NEW SURVIVOR: internal/reducer/nestchild/nest.go"
if ! rg -qF -- "package internal/reducer: killed=1 survived=0 baselined=0 invalid=0" "${out}"; then
  printf 'not ok - parent package row includes nested child mutants\n' >&2
  sed 's/^/    | /' "${out}" >&2
  fail=$((fail + 1))
else
  printf 'ok - parent package row excludes nested child mutants\n'
  pass=$((pass + 1))
fi
if ! rg -qF -- "package internal/reducer/nestchild: killed=0 survived=1 baselined=0 invalid=0" "${out}"; then
  printf 'not ok - nested child package row miscounted\n' >&2
  sed 's/^/    | /' "${out}" >&2
  fail=$((fail + 1))
else
  printf 'ok - nested child package row counts only its own mutants\n'
  pass=$((pass + 1))
fi
rg -o -e "NEW SURVIVOR: [^ ]+" "${out}" | sed 's/^NEW SURVIVOR: //' | head -n 1 >"${scratch}/baseline.txt"
FILES_SEED="internal/reducer/pcount.go,internal/reducer/nestchild/nest.go" \
  run_case 0 "GREEN: baselined child survivor passes" "baselined=1"
if ! rg -qF -- "package internal/reducer: killed=1 survived=0 baselined=0 invalid=0" "${out}"; then
  printf 'not ok - parent baselined count includes nested child baseline\n' >&2
  sed 's/^/    | /' "${out}" >&2
  fail=$((fail + 1))
else
  printf 'ok - parent baselined count excludes nested child baseline\n'
  pass=$((pass + 1))
fi
if ! rg -qF -- "package internal/reducer/nestchild: killed=0 survived=1 baselined=1 invalid=0" "${out}"; then
  printf 'not ok - nested child baselined count wrong\n' >&2
  sed 's/^/    | /' "${out}" >&2
  fail=$((fail + 1))
else
  printf 'ok - nested child baselined count exact\n'
  pass=$((pass + 1))
fi
: >"${scratch}/baseline.txt"

# --- GREEN: no new test starts after a killed mutant's first failure (#12625)
TEST_TIMEOUT_SEED=10s \
FILES_SEED="internal/reducer/fastpkg/sub.go" \
run_case 0 "GREEN: no new test starts after a killed mutant fails, not INVALID" "killed=1"

# --- Streaming + SIGTERM: a cancelled run keeps every finished verdict --------
slow_src="${scratch}/internal/reducer/slowpkg/slow.go"
before_hash="$(sha256sum "${slow_src}" | cut -d' ' -f1)"
partial="${tmp_root}/partial.txt"
: >"${out}"
ESHU_MUTATION_MODULE_DIR="${scratch}" \
  ESHU_MUTATION_TOOL_DIR="${repo_root}/tools/go-mutate" \
  ESHU_MUTATION_FILES="internal/reducer/calc.go,internal/reducer/slowpkg/slow.go" \
  ESHU_MUTATION_BASELINE="${scratch}/baseline.txt" \
  ESHU_MUTATION_RESULTS="${partial}" \
  ESHU_MUTATION_MAX=50 \
  bash "${verifier}" >"${out}" 2>&1 &
probe_pid=$!
streamed=0
for _ in $(seq 1 180); do
  kill -0 "${probe_pid}" 2>/dev/null || break
  if rg -q -e '^MUTANT 1/2 internal/reducer/calc\.go:.* killed$' "${out}"; then
    streamed=1
    break
  fi
  sleep 1
done
# Let the slow mutant start, then cancel while it is still running.
sleep 3
kill -TERM "${probe_pid}" 2>/dev/null || true
wait "${probe_pid}" 2>/dev/null || true
if [ "${streamed}" -eq 1 ] && ! rg -q -e '^MUTATION ' "${out}" &&
  rg -q -e '^KILLED internal/reducer/calc\.go:' "${partial}" 2>/dev/null; then
  printf 'ok - cancelled run keeps the finished verdict in log and results file\n'
  pass=$((pass + 1))
else
  printf 'not ok - cancelled run lost the finished verdict (streamed=%s)\n' "${streamed}" >&2
  sed 's/^/    | /' "${out}" >&2
  fail=$((fail + 1))
fi
after_hash="$(sha256sum "${slow_src}" | cut -d' ' -f1)"
if [ "${before_hash}" = "${after_hash}" ]; then
  printf 'ok - GREEN: tree byte-identical after SIGTERM mid-run\n'
  pass=$((pass + 1))
else
  printf 'not ok - tree mutated after SIGTERM mid-run\n' >&2
  sed 's/^/    | /' "${out}" >&2
  fail=$((fail + 1))
fi

# shellcheck source=scripts/tests/test-verify-go-mutation-shard-cases.sh
. "${repo_root}/scripts/tests/test-verify-go-mutation-shard-cases.sh"

printf 'pass=%d fail=%d\n' "${pass}" "${fail}"
[ "${fail}" -eq 0 ]
