#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Seeded RED/GREEN proof for internal/testutil reachability in
# scripts/verify-go-deadcode.sh (#12627). Builds scratch Go modules with the
# default package set (./cmd/...) and runs the real deadcode binary so the
# scoped internal/testutil pass is proven end to end:
#   - internal/testutil helpers called only by internal/** tests (direct,
#     external _test, or transitive through a non-testutil helper) stay live,
#   - internal/testutil helpers called only by cmd/** tests or mains stay live,
#   - truly uncalled internal/testutil helpers (both inside imported packages
#     and inside completely unimported test-less packages) are still reported,
#   - non-testutil dead code in internal/ (including internal/testutil2/) is
#     still reported by Pass 1,
#   - --print-current stdout stays findings-only while stderr logs pass=cmd,
#     pass=testutil, and one overall peak line carrying max(Pass 1, Pass 2) RSS,
#   - Pass 2 defaults to GOMEMLIMIT=6GiB when ESHU_DEADCODE_GOMEMLIMIT is unset,
#     explicit ESHU_DEADCODE_GOMEMLIMIT overrides both passes, explicit
#     ESHU_DEADCODE_TESTUTIL_GOMEMLIMIT overrides Pass 2, and invalid
#     ESHU_DEADCODE_TESTUTIL_GOMEMLIMIT fails closed (exit 2),
#   - a Pass 2 deadcode failure fails closed (exit 2).
# Every assertion reports through verdict and pins expected_assertions.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
verifier="${repo_root}/scripts/verify-go-deadcode.sh"

pass=0
fail=0
skips=0
expected_assertions=49 # pinned; update when adding or removing a case
note_ok() {
  printf 'ok - %s\n' "$1"
  pass=$((pass + 1))
}
note_fail() {
  printf 'not ok - %s\n' "$1" >&2
  fail=$((fail + 1))
}
verdict() {
  if [ "$2" -eq 0 ]; then note_ok "$1"; else note_fail "$1"; fi
}
dump_out() { sed 's/^/    | /' "$1" >&2; }

if ! command -v deadcode >/dev/null 2>&1 && [ -z "${ESHU_DEADCODE_BIN:-}" ]; then
  printf 'test-verify-go-deadcode-testutil: deadcode not found and ESHU_DEADCODE_BIN unset\n' >&2
  exit 2
fi

export TMPDIR="${TMPDIR:-$HOME/.cache/eshu-goal-tmp}"
mkdir -p "${TMPDIR}"
tmp_root="$(mktemp -d)"
trap 'rm -rf "${tmp_root}" 2>/dev/null || true' EXIT
unset ESHU_DEADCODE_REPO_ROOT ESHU_DEADCODE_MODULE_DIR ESHU_DEADCODE_BASELINE ESHU_DEADCODE_PKGS
unset ESHU_DEADCODE_GOMEMLIMIT ESHU_DEADCODE_TESTUTIL_GOMEMLIMIT ESHU_DEADCODE_MEMORY_INTERVAL ESHU_DEADCODE_RSS_WARN_KIB
unset ESHU_DEADCODE_MEMINFO ESHU_DEADCODE_TIME_BIN ESHU_DEADCODE_PROC_ROOT

assert_contains() {
  local ok=1
  if rg -q -e "$3" "$2"; then ok=0; fi
  verdict "$1" "${ok}"
  if [ "${ok}" -ne 0 ]; then dump_out "$2"; fi
}
assert_not_contains() {
  local ok=0
  if rg -q -e "$3" "$2"; then ok=1; fi
  verdict "$1" "${ok}"
  if [ "${ok}" -ne 0 ]; then dump_out "$2"; fi
}
assert_eq() {
  local ok=1
  if [ "$2" = "$3" ]; then ok=0; fi
  verdict "$1" "${ok}"
  if [ "${ok}" -ne 0 ]; then printf '    (got %q, want %q)\n' "$2" "$3" >&2; fi
}

# --- Seed module covering all internal/testutil reachability shapes ----------
mod="${tmp_root}/mod"
mkdir -p \
  "${mod}/cmd/app" \
  "${mod}/internal/prod" \
  "${mod}/internal/testutil" \
  "${mod}/internal/testutil/shared" \
  "${mod}/internal/testutil/orphan" \
  "${mod}/internal/testutil2" \
  "${mod}/internal/bridge" \
  "${mod}/internal/consumer"

printf 'module example.test/tu.mod\n\ngo 1.22\n' >"${mod}/go.mod"

# cmd/app imports internal/prod and internal/testutil2 (non-testutil), plus
# internal/testutil/shared in its _test.go (so Pass 1 loads shared, just like
# cmd/eshu-local-api loads internal/testutil/postgresproof in the real repo).
printf 'package main\n\nimport (\n\t"example.test/tu.mod/internal/prod"\n\t"example.test/tu.mod/internal/testutil2"\n)\n\nfunc main() {\n\tprod.LiveProd()\n\ttestutil2.LiveSibling()\n}\n' \
  >"${mod}/cmd/app/main.go"
printf 'package main\n\nimport (\n\t"testing"\n\t"example.test/tu.mod/internal/testutil/shared"\n)\n\nfunc TestCmd(t *testing.T) { shared.CmdTestOnly() }\n' \
  >"${mod}/cmd/app/main_test.go"

# internal/prod has a live func and a dead func; internal/testutil2 mimics a
# package with a similar prefix that Pass 1 must still own and report.
printf 'package prod\n\nfunc LiveProd() {}\nfunc DeadProd() {}\n' >"${mod}/internal/prod/prod.go"
printf 'package testutil2\n\nfunc LiveSibling() {}\nfunc DeadSibling() {}\n' >"${mod}/internal/testutil2/sib.go"

# Root internal/testutil package (direct path without subpackage).
printf 'package testutil\n\nfunc RootInternalTestOnly() {}\nfunc RootDead() {}\n' >"${mod}/internal/testutil/root.go"

# internal/testutil/shared has helpers for every caller shape + one dead helper.
printf 'package shared\n\nfunc CmdTestOnly() {}\nfunc InternalTestOnly() {}\nfunc ExternalTestOnly() {}\nfunc TransitiveTestOnly() {}\nfunc DeadSharedHelper() {}\n' \
  >"${mod}/internal/testutil/shared/shared.go"

# internal/testutil/orphan has no callers and no _test.go files anywhere.
printf 'package orphan\n\nfunc OrphanDeadHelper() {}\n' >"${mod}/internal/testutil/orphan/orphan.go"

# internal/bridge wraps shared.TransitiveTestOnly in non-test code.
printf 'package bridge\n\nimport "example.test/tu.mod/internal/testutil/shared"\n\nfunc Wrap() { shared.TransitiveTestOnly() }\n' \
  >"${mod}/internal/bridge/bridge.go"

# internal/consumer tests call internal/testutil directly (internal test) and
# both directly and transitively via internal/bridge (external _test package).
printf 'package consumer\n\nfunc Impl() {}\n' >"${mod}/internal/consumer/consumer.go"
printf 'package consumer\n\nimport (\n\t"testing"\n\t"example.test/tu.mod/internal/testutil"\n\t"example.test/tu.mod/internal/testutil/shared"\n)\n\nfunc TestInternal(t *testing.T) {\n\ttestutil.RootInternalTestOnly()\n\tshared.InternalTestOnly()\n}\n' \
  >"${mod}/internal/consumer/consumer_test.go"
printf 'package consumer_test\n\nimport (\n\t"testing"\n\t"example.test/tu.mod/internal/bridge"\n\t"example.test/tu.mod/internal/testutil/shared"\n)\n\nfunc TestExternal(t *testing.T) {\n\tshared.ExternalTestOnly()\n\tbridge.Wrap()\n}\n' \
  >"${mod}/internal/consumer/consumer_ext_test.go"

: >"${mod}/baseline.txt"
pc_stdout="${tmp_root}/pc-stdout.txt"
pc_stderr="${tmp_root}/pc-stderr.txt"
rc=0
ESHU_DEADCODE_REPO_ROOT="${mod}" \
  ESHU_DEADCODE_MODULE_DIR="${mod}" \
  ESHU_DEADCODE_BASELINE="${mod}/baseline.txt" \
  bash "${verifier}" --print-current >"${pc_stdout}" 2>"${pc_stderr}" || rc=$?

assert_eq "default ./cmd/... --print-current succeeds on testutil module" "${rc}" "0"

# Live helpers across every caller shape must NOT appear in findings.
assert_not_contains "internal/testutil helper called only by internal test is live" \
  "${pc_stdout}" "InternalTestOnly"
assert_not_contains "root internal/testutil helper called only by internal test is live" \
  "${pc_stdout}" "RootInternalTestOnly"
assert_not_contains "internal/testutil helper called only by external _test is live" \
  "${pc_stdout}" "ExternalTestOnly"
assert_not_contains "internal/testutil helper called only transitively via non-test helper is live" \
  "${pc_stdout}" "TransitiveTestOnly"
assert_not_contains "internal/testutil helper called only by cmd test is live" \
  "${pc_stdout}" "CmdTestOnly"

# Truly unreachable helpers and Pass 1 dead code MUST appear in findings.
assert_contains "uncalled helper in imported internal/testutil pkg is reported" \
  "${pc_stdout}" "^internal/testutil/shared/shared\.go:.*unreachable func: DeadSharedHelper$"
assert_contains "uncalled helper in root internal/testutil pkg is reported" \
  "${pc_stdout}" "^internal/testutil/root\.go:.*unreachable func: RootDead$"
assert_contains "uncalled helper in unimported test-less internal/testutil/orphan is reported" \
  "${pc_stdout}" "^internal/testutil/orphan/orphan\.go:.*unreachable func: OrphanDeadHelper$"
assert_contains "non-testutil dead code in internal/prod is still caught by Pass 1" \
  "${pc_stdout}" "^internal/prod/prod\.go:.*unreachable func: DeadProd$"
assert_contains "non-testutil sibling internal/testutil2 is still caught by Pass 1" \
  "${pc_stdout}" "^internal/testutil2/sib\.go:.*unreachable func: DeadSibling$"

# Stream split and per-pass memory logging on stderr.
assert_not_contains "--print-current stdout carries no memory log lines" \
  "${pc_stdout}" "deadcode memory:"
assert_contains "stderr logs Pass 1 (pass=cmd) memory line" \
  "${pc_stderr}" "deadcode memory: pass=cmd "
assert_contains "stderr logs Pass 2 (pass=testutil) memory line with package count" \
  "${pc_stderr}" "deadcode memory: pass=testutil packages=[0-9]+ "
peak_count="$(rg -c -e 'deadcode memory: peak ' "${pc_stderr}" || true)"
assert_eq "two-pass run still logs exactly one overall peak report" "${peak_count:-0}" "1"

# Ratchet RED on empty baseline, GREEN once all expected findings are baselined.
out="${tmp_root}/ratchet.txt"
rc=0
ESHU_DEADCODE_REPO_ROOT="${mod}" \
  ESHU_DEADCODE_MODULE_DIR="${mod}" \
  ESHU_DEADCODE_BASELINE="${mod}/baseline.txt" \
  bash "${verifier}" >"${out}" 2>&1 || rc=$?
assert_eq "ratchet fails (exit 1) when uncalled testutil and prod funcs are unbaselined" "${rc}" "1"
assert_contains "ratchet failure names DeadSharedHelper" "${out}" "DeadSharedHelper"
assert_contains "ratchet failure names OrphanDeadHelper" "${out}" "OrphanDeadHelper"
assert_not_contains "ratchet failure does not report live InternalTestOnly" "${out}" "InternalTestOnly"

cp "${pc_stdout}" "${mod}/baseline.txt"
rc=0
ESHU_DEADCODE_REPO_ROOT="${mod}" \
  ESHU_DEADCODE_MODULE_DIR="${mod}" \
  ESHU_DEADCODE_BASELINE="${mod}/baseline.txt" \
  bash "${verifier}" >"${out}" 2>&1 || rc=$?
assert_eq "ratchet passes (exit 0) once true dead funcs are baselined" "${rc}" "0"

# --- Edge case: orphan-only module (zero importers, zero testutil tests) -----
orphan_mod="${tmp_root}/orphan-mod"
mkdir -p "${orphan_mod}/cmd/app" "${orphan_mod}/internal/testutil/orphan"
printf 'module example.test/orphan\n\ngo 1.22\n' >"${orphan_mod}/go.mod"
printf 'package main\n\nfunc main() {}\n' >"${orphan_mod}/cmd/app/main.go"
printf 'package orphan\n\nfunc AloneDead() {}\n' >"${orphan_mod}/internal/testutil/orphan/a.go"
: >"${orphan_mod}/baseline.txt"
rc=0
ESHU_DEADCODE_REPO_ROOT="${orphan_mod}" \
  ESHU_DEADCODE_MODULE_DIR="${orphan_mod}" \
  ESHU_DEADCODE_BASELINE="${orphan_mod}/baseline.txt" \
  bash "${verifier}" --print-current >"${pc_stdout}" 2>"${pc_stderr}" || rc=$?
assert_eq "orphan-only internal/testutil module succeeds instead of no-main-packages" "${rc}" "0"
assert_contains "orphan-only internal/testutil func is reported as unreachable" \
  "${pc_stdout}" "^internal/testutil/orphan/a\.go:.*unreachable func: AloneDead$"

# --- Fake seam: peak RSS takes max(Pass 1, Pass 2) and Pass 2 failure fails --
fake_bin="${tmp_root}/fake-deadcode"
fake_time="${tmp_root}/fake-time"
meminfo_file="${tmp_root}/meminfo"
call_file="${tmp_root}/calls.txt"
printf 'MemTotal: 16384000 kB\nMemAvailable: 8192000 kB\nSwapTotal: 4194304 kB\nSwapFree: 2097152 kB\n' >"${meminfo_file}"

cat >"${fake_bin}" <<'FAKE'
#!/usr/bin/env bash
printf '%s %s\n' "${GOMEMLIMIT:-unset}" "$*" >>"${FAKE_CALLS}"
if [ "${2:-}" = "-filter" ]; then
  [ -z "${FAKE_P2_FINDING:-}" ] || printf '%s\n' "${FAKE_P2_FINDING}"
  exit "${FAKE_P2_EXIT:-0}"
fi
[ -z "${FAKE_P1_FINDING:-}" ] || printf '%s\n' "${FAKE_P1_FINDING}"
exit 0
FAKE
cat >"${fake_time}" <<'FAKETIME'
#!/usr/bin/env bash
[ "$1" = -f ] && [ "$2" = %M ] && [ "$3" = -o ] || exit 97
time_out="$4"
shift 4
time_rc=0
"$@" || time_rc=$?
if printf '%s\n' "$*" | rg -q -e ' -filter '; then
  printf '%s\n' "${FAKE_P2_KIB:-3145728}" >"${time_out}"
else
  printf '%s\n' "${FAKE_P1_KIB:-1048576}" >"${time_out}"
fi
exit "${time_rc}"
FAKETIME
chmod +x "${fake_bin}" "${fake_time}"

: >"${call_file}"
: >"${mod}/empty.txt"
rc=0
FAKE_CALLS="${call_file}" \
  FAKE_P1_FINDING="internal/testutil/shared/shared.go:4:6: unreachable func: StaleFromPass1" \
  FAKE_P2_FINDING="internal/testutil/shared/shared.go:7:6: unreachable func: RealFromPass2" \
  FAKE_P1_KIB=1048576 FAKE_P2_KIB=3145728 \
  ESHU_DEADCODE_BIN="${fake_bin}" ESHU_DEADCODE_TIME_BIN="${fake_time}" \
  ESHU_DEADCODE_MEMINFO="${meminfo_file}" \
  ESHU_DEADCODE_REPO_ROOT="${mod}" ESHU_DEADCODE_MODULE_DIR="${mod}" \
  ESHU_DEADCODE_BASELINE="${mod}/empty.txt" \
  bash "${verifier}" --print-current >"${pc_stdout}" 2>"${pc_stderr}" || rc=$?
assert_eq "fake two-pass run succeeds" "${rc}" "0"
assert_not_contains "Pass 1 internal/testutil finding is stripped when Pass 2 owns it" \
  "${pc_stdout}" "StaleFromPass1"
assert_contains "Pass 2 internal/testutil finding is preserved" \
  "${pc_stdout}" "RealFromPass2"
assert_contains "overall peak reports max(Pass 1 1024MiB, Pass 2 3072MiB) = 3072MiB" \
  "${pc_stderr}" "deadcode memory: peak max_rss=3072MiB "
assert_contains "pass=cmd line reports Pass 1 1024MiB" \
  "${pc_stderr}" "deadcode memory: pass=cmd max_rss=1024MiB "
assert_contains "pass=testutil line reports Pass 2 3072MiB" \
  "${pc_stderr}" "deadcode memory: pass=testutil packages=[0-9]+ max_rss=3072MiB "
assert_contains "Pass 1 deadcode receives default GOMEMLIMIT=8GiB" \
  "${call_file}" "^8GiB -test \./cmd/\.\.\.$"
assert_contains "Pass 2 deadcode receives default GOMEMLIMIT=6GiB when unset" \
  "${call_file}" "^6GiB -test -filter "
assert_contains "pass=cmd line logs default gomemlimit=8GiB" \
  "${pc_stderr}" "deadcode memory: pass=cmd .*gomemlimit=8GiB$"
assert_contains "pass=testutil line logs default gomemlimit=6GiB" \
  "${pc_stderr}" "deadcode memory: pass=testutil .*gomemlimit=6GiB$"

# Explicit ESHU_DEADCODE_GOMEMLIMIT overrides both passes.
: >"${call_file}"
rc=0
FAKE_CALLS="${call_file}" \
  ESHU_DEADCODE_GOMEMLIMIT=3GiB \
  ESHU_DEADCODE_BIN="${fake_bin}" ESHU_DEADCODE_TIME_BIN="${fake_time}" \
  ESHU_DEADCODE_MEMINFO="${meminfo_file}" \
  ESHU_DEADCODE_REPO_ROOT="${mod}" ESHU_DEADCODE_MODULE_DIR="${mod}" \
  ESHU_DEADCODE_BASELINE="${mod}/empty.txt" \
  bash "${verifier}" --print-current >"${pc_stdout}" 2>"${pc_stderr}" || rc=$?
assert_eq "explicit ESHU_DEADCODE_GOMEMLIMIT two-pass run succeeds" "${rc}" "0"
assert_contains "explicit ESHU_DEADCODE_GOMEMLIMIT=3GiB reaches Pass 1" \
  "${call_file}" "^3GiB -test \./cmd/\.\.\.$"
assert_contains "explicit ESHU_DEADCODE_GOMEMLIMIT=3GiB overrides Pass 2" \
  "${call_file}" "^3GiB -test -filter "
assert_contains "pass=cmd line logs overridden gomemlimit=3GiB" \
  "${pc_stderr}" "deadcode memory: pass=cmd .*gomemlimit=3GiB$"
assert_contains "pass=testutil line logs overridden gomemlimit=3GiB" \
  "${pc_stderr}" "deadcode memory: pass=testutil .*gomemlimit=3GiB$"

# Explicit ESHU_DEADCODE_TESTUTIL_GOMEMLIMIT overrides Pass 2 independently.
: >"${call_file}"
rc=0
FAKE_CALLS="${call_file}" \
  ESHU_DEADCODE_GOMEMLIMIT=3GiB ESHU_DEADCODE_TESTUTIL_GOMEMLIMIT=4GiB \
  ESHU_DEADCODE_BIN="${fake_bin}" ESHU_DEADCODE_TIME_BIN="${fake_time}" \
  ESHU_DEADCODE_MEMINFO="${meminfo_file}" \
  ESHU_DEADCODE_REPO_ROOT="${mod}" ESHU_DEADCODE_MODULE_DIR="${mod}" \
  ESHU_DEADCODE_BASELINE="${mod}/empty.txt" \
  bash "${verifier}" --print-current >"${pc_stdout}" 2>"${pc_stderr}" || rc=$?
assert_eq "explicit ESHU_DEADCODE_TESTUTIL_GOMEMLIMIT run succeeds" "${rc}" "0"
assert_contains "Pass 1 keeps ESHU_DEADCODE_GOMEMLIMIT=3GiB when testutil limit is set" \
  "${call_file}" "^3GiB -test \./cmd/\.\.\.$"
assert_contains "Pass 2 uses explicit ESHU_DEADCODE_TESTUTIL_GOMEMLIMIT=4GiB" \
  "${call_file}" "^4GiB -test -filter "
assert_contains "pass=testutil line logs explicit testutil gomemlimit=4GiB" \
  "${pc_stderr}" "deadcode memory: pass=testutil .*gomemlimit=4GiB$"

# Invalid ESHU_DEADCODE_TESTUTIL_GOMEMLIMIT values fail closed (exit 2).
rc=0
ESHU_DEADCODE_TESTUTIL_GOMEMLIMIT=6GB \
  ESHU_DEADCODE_BIN="${fake_bin}" ESHU_DEADCODE_TIME_BIN="${fake_time}" \
  ESHU_DEADCODE_MEMINFO="${meminfo_file}" \
  ESHU_DEADCODE_REPO_ROOT="${mod}" ESHU_DEADCODE_MODULE_DIR="${mod}" \
  ESHU_DEADCODE_BASELINE="${mod}/empty.txt" \
  bash "${verifier}" >"${out}" 2>&1 || rc=$?
assert_eq "invalid ESHU_DEADCODE_TESTUTIL_GOMEMLIMIT=6GB fails closed (exit 2)" "${rc}" "2"
assert_contains "invalid 6GB error names ESHU_DEADCODE_TESTUTIL_GOMEMLIMIT" \
  "${out}" "ESHU_DEADCODE_TESTUTIL_GOMEMLIMIT must be .*: 6GB$"

rc=0
ESHU_DEADCODE_TESTUTIL_GOMEMLIMIT=off \
  ESHU_DEADCODE_BIN="${fake_bin}" ESHU_DEADCODE_TIME_BIN="${fake_time}" \
  ESHU_DEADCODE_MEMINFO="${meminfo_file}" \
  ESHU_DEADCODE_REPO_ROOT="${mod}" ESHU_DEADCODE_MODULE_DIR="${mod}" \
  ESHU_DEADCODE_BASELINE="${mod}/empty.txt" \
  bash "${verifier}" >"${out}" 2>&1 || rc=$?
assert_eq "ESHU_DEADCODE_TESTUTIL_GOMEMLIMIT=off fails closed (exit 2)" "${rc}" "2"
assert_contains "off error names ESHU_DEADCODE_TESTUTIL_GOMEMLIMIT" \
  "${out}" "ESHU_DEADCODE_TESTUTIL_GOMEMLIMIT must be .*: off$"

rc=0
ESHU_DEADCODE_TESTUTIL_GOMEMLIMIT="" \
  ESHU_DEADCODE_BIN="${fake_bin}" ESHU_DEADCODE_TIME_BIN="${fake_time}" \
  ESHU_DEADCODE_MEMINFO="${meminfo_file}" \
  ESHU_DEADCODE_REPO_ROOT="${mod}" ESHU_DEADCODE_MODULE_DIR="${mod}" \
  ESHU_DEADCODE_BASELINE="${mod}/empty.txt" \
  bash "${verifier}" >"${out}" 2>&1 || rc=$?
assert_eq "empty ESHU_DEADCODE_TESTUTIL_GOMEMLIMIT fails closed (exit 2)" "${rc}" "2"
assert_contains "empty error names ESHU_DEADCODE_TESTUTIL_GOMEMLIMIT" \
  "${out}" "ESHU_DEADCODE_TESTUTIL_GOMEMLIMIT must be "

rc=0
FAKE_CALLS="${call_file}" FAKE_P2_EXIT=1 \
  ESHU_DEADCODE_BIN="${fake_bin}" ESHU_DEADCODE_TIME_BIN="${fake_time}" \
  ESHU_DEADCODE_MEMINFO="${meminfo_file}" \
  ESHU_DEADCODE_REPO_ROOT="${mod}" ESHU_DEADCODE_MODULE_DIR="${mod}" \
  ESHU_DEADCODE_BASELINE="${mod}/empty.txt" \
  bash "${verifier}" >"${out}" 2>&1 || rc=$?
assert_eq "Pass 2 deadcode failure fails closed with exit 2" "${rc}" "2"
assert_contains "Pass 2 failure names the internal/testutil pass" \
  "${out}" "deadcode failed on internal/testutil pass"

printf 'pass=%d fail=%d skip=%d\n' "${pass}" "${fail}" "${skips}"
if [ "${fail}" -ne 0 ]; then exit 1; fi
if [ $((pass + skips)) -ne "${expected_assertions}" ]; then
  printf 'not ok - assertion count %d (pass %d + skip %d), want the pinned %d\n' \
    $((pass + skips)) "${pass}" "${skips}" "${expected_assertions}" >&2
  exit 1
fi
