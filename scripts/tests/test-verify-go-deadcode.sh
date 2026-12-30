#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Seeded RED/GREEN proof for scripts/verify-go-deadcode.sh (#12383, #12594).
# Ratchet cases build scratch Go modules and run the real deadcode binary via
# documented seams without writing the real tree. Memory cases run a fake
# deadcode binary against ESHU_DEADCODE_MEMINFO and ESHU_DEADCODE_TIME_BIN so
# printed memory figures have exact expected values; one case uses real GNU
# time with a self-killing fake (kernel OOM-kill shape). Assertions report via
# verdict and pin expected_assertions (minus skips). Needs go, deadcode, rg.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
verifier="${repo_root}/scripts/verify-go-deadcode.sh"

pass=0
fail=0
skips=0
expected_assertions=76 # pinned; update when adding or removing a case
note_ok() { printf 'ok - %s\n' "$1"; pass=$((pass + 1)); }
note_fail() { printf 'not ok - %s\n' "$1" >&2; fail=$((fail + 1)); }
note_skip() { printf 'skip - %s (%s)\n' "$1" "$2"; skips=$((skips + 1)); }
# verdict <name> <0=pass>: the one helper every assertion reports through.
verdict() {
  if [ "$2" -eq 0 ]; then note_ok "$1"; else note_fail "$1"; fi
}

# --- Pin parity: verifier default == go.mod x/tools == workflow install -----
verifier_pin="$(rg -o 'ESHU_DEADCODE_VERSION:-v[0-9]+\.[0-9]+\.[0-9]+' "${verifier}" | head -n 1 | rg -o 'v[0-9]+\.[0-9]+\.[0-9]+' | head -n 1 || true)"
gomod_pin="$(rg -o 'golang\.org/x/tools v[0-9]+\.[0-9]+\.[0-9]+' "${repo_root}/go/go.mod" | head -n 1 | rg -o 'v[0-9]+\.[0-9]+\.[0-9]+' | head -n 1 || true)"
workflow_pins="$(rg -o 'cmd/deadcode@v[0-9]+\.[0-9]+\.[0-9]+' "${repo_root}/.github/workflows/go-quality.yml" | rg -o 'v[0-9]+\.[0-9]+\.[0-9]+' | sort -u || true)"
header_pin="$(rg -o 'cmd/deadcode@v[0-9]+\.[0-9]+\.[0-9]+' "${verifier}" | head -n 1 | rg -o 'v[0-9]+\.[0-9]+\.[0-9]+' | head -n 1 || true)"
if [ -z "${verifier_pin}" ] || [ -z "${gomod_pin}" ] || [ -z "${workflow_pins}" ] || [ -z "${header_pin}" ]; then
  printf 'test-verify-go-deadcode: pin parity: could not resolve pins (verifier=%q header=%q gomod=%q workflow=%q)\n' "${verifier_pin}" "${header_pin}" "${gomod_pin}" "${workflow_pins}" >&2
  exit 2
fi
pin_ok=1
if [ "${verifier_pin}" = "${gomod_pin}" ] && [ "${verifier_pin}" = "${workflow_pins}" ] && [ "${verifier_pin}" = "${header_pin}" ]; then pin_ok=0; fi
verdict "pin parity: deadcode ${verifier_pin} in verifier, header, go.mod, and workflow" "${pin_ok}"
workflow_pin_count="$(rg -c 'cmd/deadcode@v[0-9]+\.[0-9]+\.[0-9]+' "${repo_root}/.github/workflows/go-quality.yml" || true)"
pin_count_ok=1
if [ "${workflow_pin_count}" = "2" ]; then pin_count_ok=0; fi
verdict "pin parity: workflow installs pinned deadcode in both jobs" "${pin_count_ok}"

# --- Default pins: heartbeat interval and RSS warning threshold ---------------
# No behavioral case waits out a default-length interval or builds a
# default-sized warning, so the values are pinned statically: the code
# default and the default the header documents must both match.
interval_pin="$(rg -o 'ESHU_DEADCODE_MEMORY_INTERVAL:?-([0-9]+)' -r '$1' "${verifier}" | head -n 1 || true)"
rss_pin="$(rg -o 'ESHU_DEADCODE_RSS_WARN_KIB:?-([0-9]+)' -r '$1' "${verifier}" | head -n 1 || true)"
pin_ok=1
if [ "${interval_pin}" = "5" ] && rg -q -e '\(default 5;' "${verifier}"; then pin_ok=0; fi
verdict "default pin: memory interval 5 s in code and header" "${pin_ok}"
pin_ok=1
if [ "${rss_pin}" = "8388608" ] && rg -q -e 'default 8388608 = 8 GiB' "${verifier}"; then pin_ok=0; fi
verdict "default pin: RSS warning 8388608 KiB in code and header" "${pin_ok}"

# GNU time presence: on Linux a missing /usr/bin/time is a failure with a
# FIX line, because the peak report would silently lose max RSS.
real_time_ok=1
if [ -x /usr/bin/time ] && /usr/bin/time -f '%M' -o /dev/null true 2>/dev/null; then real_time_ok=0; fi
if [ "${real_time_ok}" -eq 0 ]; then
  note_ok "GNU time is available for the peak report"
elif [ "$(uname -s)" = "Linux" ]; then
  note_fail "GNU time missing on Linux: FIX: install the time package so /usr/bin/time exists"
else
  note_skip "GNU time is available for the peak report" "no GNU time on this platform"
fi

export TMPDIR="${TMPDIR:-$HOME/.cache/eshu-goal-tmp}"
mkdir -p "${TMPDIR}"
tmp_root="$(mktemp -d)"
trap 'rm -rf "${tmp_root}" 2>/dev/null || true' EXIT
export GIT_TRACE2_EVENT=0 GIT_TRACE2_PERF=0 GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
export GIT_AUTHOR_NAME=t GIT_AUTHOR_EMAIL=t@example.invalid
export GIT_COMMITTER_NAME=t GIT_COMMITTER_EMAIL=t@example.invalid
unset ESHU_DEADCODE_REPO_ROOT ESHU_DEADCODE_MODULE_DIR ESHU_DEADCODE_BASELINE ESHU_DEADCODE_PKGS
unset ESHU_DEADCODE_GOMEMLIMIT ESHU_DEADCODE_TESTUTIL_GOMEMLIMIT ESHU_DEADCODE_MEMORY_INTERVAL ESHU_DEADCODE_RSS_WARN_KIB
unset ESHU_DEADCODE_MEMINFO ESHU_DEADCODE_TIME_BIN

if ! command -v deadcode >/dev/null 2>&1 && [ -z "${ESHU_DEADCODE_BIN:-}" ]; then
  printf 'test-verify-go-deadcode: deadcode not found and ESHU_DEADCODE_BIN unset\n' >&2
  exit 2
fi

scratch="${tmp_root}/seed"
mkdir -p "${scratch}/cmd/app" "${scratch}/lib"
printf 'module example.test/seed\n\ngo 1.22\n' >"${scratch}/go.mod"
printf 'package main\n\nimport "example.test/seed/lib"\n\nfunc main() { lib.Live() }\n' >"${scratch}/cmd/app/main.go"
printf 'package lib\n\n// Live is reachable from main.\nfunc Live() {}\n' >"${scratch}/lib/lib.go"

out="${tmp_root}/out.txt"
rc=0
dump_out() { sed 's/^/    | /' "$1" >&2; }
# assert_run <name> <want-exit> <pattern>: check rc and merged output.
assert_run() {
  local ok=0
  [ "${rc}" -eq "$2" ] || ok=1
  if [ -n "$3" ] && ! rg -q -e "$3" "${out}"; then ok=1; fi
  verdict "$1" "${ok}"
  if [ "${ok}" -ne 0 ]; then
    printf '    (exit %s, want %s, pattern %q)\n' "${rc}" "$2" "$3" >&2
    dump_out "${out}"
  fi
}
# assert_contains <name> <file> <pattern>
assert_contains() {
  local ok=1
  if rg -q -e "$3" "$2"; then ok=0; fi
  verdict "$1" "${ok}"
  if [ "${ok}" -ne 0 ]; then dump_out "$2"; fi
}
# assert_not_contains <name> <file> <pattern>
assert_not_contains() {
  local ok=0
  if rg -q -e "$3" "$2"; then ok=1; fi
  verdict "$1" "${ok}"
  if [ "${ok}" -ne 0 ]; then dump_out "$2"; fi
}
# assert_eq <name> <got> <want>
assert_eq() {
  local ok=1
  if [ "$2" = "$3" ]; then ok=0; fi
  verdict "$1" "${ok}"
  if [ "${ok}" -ne 0 ]; then printf '    (got %q, want %q)\n' "$2" "$3" >&2; fi
}

# run_case <want-exit> <name> [pattern]: run the verifier with the real
# deadcode binary against the scratch module. BASELINE_OVERRIDE, when set,
# replaces the scratch baseline path.
run_case() {
  local want="$1" name="$2" pattern="${3:-}"
  rc=0
  ESHU_DEADCODE_REPO_ROOT="${scratch}" \
    ESHU_DEADCODE_MODULE_DIR="${scratch}" \
    ESHU_DEADCODE_BASELINE="${BASELINE_OVERRIDE:-${scratch}/baseline.txt}" \
    ESHU_DEADCODE_PKGS="./..." \
    bash "${verifier}" >"${out}" 2>&1 || rc=$?
  assert_run "${name}" "${want}" "${pattern}"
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
capture_ok=1
if [ -n "${dead_line}" ]; then capture_ok=0; fi
verdict "harness captures the NewDead finding for the baseline" "${capture_ok}"
if [ "${capture_ok}" -eq 0 ]; then
  printf '%s\n' "${dead_line}" >"${scratch}/baseline.txt"
  run_case 0 "GREEN: baselined unreachable func passes" "PASS"
else
  note_fail "GREEN: baselined unreachable func passes (no finding captured)"
fi

# --- RED: a missing baseline fails closed (exit 2 + named FIX) ----------------
BASELINE_OVERRIDE="${scratch}/no-such-baseline.txt" \
  run_case 2 "RED: missing baseline fails closed" "baseline not found"
assert_contains "missing-baseline output carries the FIX: restore line" "${out}" "FIX: restore"

# --- Default pkgs: ./cmd/... + ./internal/devcmd/... + testutil Pass 2 --------
dc_mod="${tmp_root}/devcmd"
mkdir -p "${dc_mod}/cmd/app" "${dc_mod}/internal/devcmd/gate" "${dc_mod}/internal/only" "${dc_mod}/internal/testutil"
printf 'module example.test/dc\n\ngo 1.22\n' >"${dc_mod}/go.mod"
printf 'package main\n\nimport "example.test/dc/internal/only"\n\nfunc main() { only.FromCmd() }\n' >"${dc_mod}/cmd/app/main.go"
printf 'package main\n\nimport "example.test/dc/internal/only"\n\nfunc main() { only.FromDevCmd() }\n' >"${dc_mod}/internal/devcmd/gate/main.go"
printf 'package only\n\nfunc FromCmd() {}\nfunc FromDevCmd() {}\n' >"${dc_mod}/internal/only/only.go"
printf 'package only\n\nimport (\n\t"testing"\n\t"example.test/dc/internal/testutil"\n)\n\nfunc TestOnly(t *testing.T) { testutil.FromTest() }\n' >"${dc_mod}/internal/only/only_test.go"
printf 'package testutil\n\nfunc FromTest() {}\n' >"${dc_mod}/internal/testutil/tu.go"
: >"${dc_mod}/baseline.txt"
rc=0
ESHU_DEADCODE_REPO_ROOT="${dc_mod}" ESHU_DEADCODE_MODULE_DIR="${dc_mod}" ESHU_DEADCODE_BASELINE="${dc_mod}/baseline.txt" \
  bash "${verifier}" >"${out}" 2>&1 || rc=$?
assert_run "GREEN: default pkgs keeps cmd, internal/devcmd, and testutil funcs live" 0 "PASS"
assert_contains "default pkgs enables internal/testutil Pass 2" "${out}" "deadcode memory: pass=testutil "
printf 'package only\n\nfunc FromCmd() {}\nfunc FromDevCmd() {}\nfunc TrulyUnused() {}\n' >"${dc_mod}/internal/only/only.go"
rc=0
ESHU_DEADCODE_REPO_ROOT="${dc_mod}" ESHU_DEADCODE_MODULE_DIR="${dc_mod}" ESHU_DEADCODE_BASELINE="${dc_mod}/baseline.txt" \
  bash "${verifier}" >"${out}" 2>&1 || rc=$?
assert_run "RED: default pkgs still flags genuinely unused func" 1 "TrulyUnused"
assert_not_contains "RED: internal/devcmd-only func is not flagged as deadcode" "${out}" "FromDevCmd"

# --- Memory budget and peak-memory report (#12594) ---------------------------
# A fake deadcode records the GOMEMLIMIT it receives, can drive the seam
# meminfo file through a MemAvailable sequence (MiB, FAKE_AVAIL_SEQ), and
# can kill itself (FAKE_SELF_KILL). A fake GNU time checks it is called as
# -f %M -o <file>, runs the command, and writes a fixed max RSS.
fake_bin="${tmp_root}/fake-deadcode"
fake_time="${tmp_root}/fake-time"
meminfo_file="${tmp_root}/meminfo"
env_out="${tmp_root}/fake-env.txt"
cat >"${fake_bin}" <<'FAKE'
#!/usr/bin/env bash
printf '%s' "${GOMEMLIMIT:-unset}" >"${FAKE_ENV_OUT:-/dev/null}"
[ -z "${FAKE_PID_OUT:-}" ] || printf '%s' "$$" >"${FAKE_PID_OUT}"
for v in ${FAKE_AVAIL_SEQ:-}; do
  printf 'MemTotal: 16384000 kB\nMemAvailable: %s kB\nSwapTotal: 4194304 kB\nSwapFree: 2097152 kB\n' "$((v * 1024))" >"${ESHU_DEADCODE_MEMINFO}.tmp"
  mv "${ESHU_DEADCODE_MEMINFO}.tmp" "${ESHU_DEADCODE_MEMINFO}"
  sleep "${FAKE_AVAIL_HOLD:-2}"
done
FAKE
# Two heredocs keep each body under the 512-byte heredoc-budget limit.
cat >>"${fake_bin}" <<'FAKE'
[ -z "${FAKE_SLEEP:-}" ] || sleep "${FAKE_SLEEP}"
[ -z "${FAKE_FINDING:-}" ] || printf '%s\n' "${FAKE_FINDING}"
[ -z "${FAKE_SELF_KILL:-}" ] || kill -KILL "$$"
exit "${FAKE_EXIT:-0}"
FAKE
cat >"${fake_time}" <<'FAKETIME'
#!/usr/bin/env bash
[ "$1" = -f ] && [ "$2" = %M ] && [ "$3" = -o ] || exit 97
time_out="$4"
shift 4
time_rc=0
"$@" || time_rc=$?
printf '%s\n' "${FAKE_TIME_KIB:-2097152}" >"${time_out}"
exit "${time_rc}"
FAKETIME
chmod +x "${fake_bin}" "${fake_time}"
: >"${tmp_root}/empty-baseline.txt"
# The seam host: 16000 MiB total, 8000 MiB available, 4096 MiB swap,
# 2048 MiB swap free. Re-seeded before every fake run.
seed_meminfo() {
  printf 'MemTotal: 16384000 kB\nMemAvailable: 8192000 kB\nSwapTotal: 4194304 kB\nSwapFree: 2097152 kB\n' >"${meminfo_file}"
}
test_nproc="$(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null || printf 'n/a')"

# run_fake_merged [VAR=value ...]: run the verifier over the fake binary
# with both seams set; later VAR=value pairs override the defaults here.
run_fake_merged() {
  seed_meminfo
  rc=0
  env FAKE_ENV_OUT="${env_out}" ESHU_DEADCODE_BIN="${fake_bin}" \
    ESHU_DEADCODE_MEMINFO="${meminfo_file}" ESHU_DEADCODE_TIME_BIN="${fake_time}" \
    ESHU_DEADCODE_REPO_ROOT="${scratch}" ESHU_DEADCODE_MODULE_DIR="${scratch}" \
    ESHU_DEADCODE_BASELINE="${tmp_root}/empty-baseline.txt" ESHU_DEADCODE_PKGS="./..." \
    "$@" bash "${verifier}" >"${out}" 2>&1 || rc=$?
}
# run_fake <name> <want-exit> <pattern> [VAR=value ...]
run_fake() {
  local name="$1" want="$2" pattern="$3"
  shift 3
  run_fake_merged "$@"
  assert_run "${name}" "${want}" "${pattern}"
}
expect_env() {
  assert_eq "$1" "$(cat "${env_out}" 2>/dev/null || true)" "$2"
}

run_fake "GREEN: fake deadcode passes" 0 "PASS"
expect_env "GOMEMLIMIT defaults to 8GiB for the deadcode process" "8GiB"
run_fake "GREEN: ESHU_DEADCODE_GOMEMLIMIT overrides the heap cap" 0 "PASS" ESHU_DEADCODE_GOMEMLIMIT=3GiB
expect_env "override reaches the deadcode process" "3GiB"
run_fake "a bare-digits GOMEMLIMIT is accepted" 0 "PASS" ESHU_DEADCODE_GOMEMLIMIT=8589934592
expect_env "bare-digits override reaches the deadcode process" "8589934592"

# Exact seam values: fake time writes 2097152 KiB = 2048 MiB; the seeded
# meminfo is constant, so the lowest MemAvailable is 8000 MiB.
run_fake_merged FAKE_SLEEP=1
assert_run "peak report carries the exact seam values on a passing run" 0 \
  "deadcode memory: peak max_rss=2048MiB min_mem_available=8000MiB mem_total=16000MiB wall=[0-9]+s gomemlimit=8GiB\$"
assert_not_contains "max RSS under the default threshold emits no warning" "${out}" "::warning"
run_fake "peak report is logged when deadcode fails" 2 \
  "deadcode memory: peak max_rss=2048MiB .*gomemlimit=8GiB\$" FAKE_EXIT=1
run_fake "start line logs the exact seam host facts" 0 \
  "deadcode memory: start mem_total=16000MiB swap_total=4096MiB nproc=${test_nproc} gomemlimit=8GiB\$"
run_fake "start line shows the overridden heap cap" 0 \
  "deadcode memory: start mem_total=16000MiB swap_total=4096MiB nproc=${test_nproc} gomemlimit=3GiB\$" \
  ESHU_DEADCODE_GOMEMLIMIT=3GiB

# --- Knob validation ---------------------------------------------------------
run_fake "a non-integer RSS warning threshold fails closed" 2 \
  "ESHU_DEADCODE_RSS_WARN_KIB must be a positive integer.*: 13GiB\$" ESHU_DEADCODE_RSS_WARN_KIB=13GiB
run_fake "a non-integer memory interval fails closed" 2 \
  "ESHU_DEADCODE_MEMORY_INTERVAL must be a positive integer.*: abc\$" ESHU_DEADCODE_MEMORY_INTERVAL=abc
run_fake "a zero memory interval fails closed and names the value" 2 \
  "ESHU_DEADCODE_MEMORY_INTERVAL must be a positive integer.*: 0\$" ESHU_DEADCODE_MEMORY_INTERVAL=0
run_fake "an all-zero memory interval fails closed and names the value" 2 \
  "ESHU_DEADCODE_MEMORY_INTERVAL must be a positive integer.*: 000\$" ESHU_DEADCODE_MEMORY_INTERVAL=000
run_fake "a zero RSS warning threshold fails closed" 2 \
  "ESHU_DEADCODE_RSS_WARN_KIB must be a positive integer.*: 0\$" ESHU_DEADCODE_RSS_WARN_KIB=0
run_fake "a 10-digit memory interval fails closed" 2 \
  "ESHU_DEADCODE_MEMORY_INTERVAL must be a positive integer" ESHU_DEADCODE_MEMORY_INTERVAL=1234567890
run_fake "a 10-digit RSS warning threshold fails closed" 2 \
  "ESHU_DEADCODE_RSS_WARN_KIB must be a positive integer" ESHU_DEADCODE_RSS_WARN_KIB=1234567890
run_fake "a 9-digit memory interval is accepted" 0 "PASS" ESHU_DEADCODE_MEMORY_INTERVAL=123456789
run_fake "a 9-digit RSS warning threshold is accepted" 0 "PASS" ESHU_DEADCODE_RSS_WARN_KIB=123456789
run_fake "a leading-zero memory interval fails closed and names the value" 2 \
  "ESHU_DEADCODE_MEMORY_INTERVAL must be a positive integer.*: 015\$" ESHU_DEADCODE_MEMORY_INTERVAL=015
run_fake "a leading-zero interval with a non-octal digit fails closed" 2 \
  "ESHU_DEADCODE_MEMORY_INTERVAL must be a positive integer.*: 019\$" ESHU_DEADCODE_MEMORY_INTERVAL=019
run_fake "a leading-zero RSS threshold fails closed and names the value" 2 \
  "ESHU_DEADCODE_RSS_WARN_KIB must be a positive integer.*: 08\$" ESHU_DEADCODE_RSS_WARN_KIB=08
run_fake "an empty memory interval fails closed" 2 \
  "ESHU_DEADCODE_MEMORY_INTERVAL must be a positive integer" ESHU_DEADCODE_MEMORY_INTERVAL=
run_fake "an empty RSS warning threshold fails closed" 2 \
  "ESHU_DEADCODE_RSS_WARN_KIB must be a positive integer" ESHU_DEADCODE_RSS_WARN_KIB=
run_fake "a GOMEMLIMIT with a GB suffix fails closed and names the value" 2 \
  "ESHU_DEADCODE_GOMEMLIMIT must be .*: 8GB\$" ESHU_DEADCODE_GOMEMLIMIT=8GB
run_fake "a lower-case GOMEMLIMIT fails closed and names the value" 2 \
  "ESHU_DEADCODE_GOMEMLIMIT must be .*: 8gib\$" ESHU_DEADCODE_GOMEMLIMIT=8gib
run_fake "GOMEMLIMIT=off fails closed: the cap is the fix" 2 \
  "ESHU_DEADCODE_GOMEMLIMIT must be .*: off\$" ESHU_DEADCODE_GOMEMLIMIT=off
run_fake "an empty GOMEMLIMIT fails closed instead of dropping the cap" 2 \
  "ESHU_DEADCODE_GOMEMLIMIT must be " ESHU_DEADCODE_GOMEMLIMIT=

# A typo in a knob must fail before the baseline check and before any
# network install of deadcode. The stub installer records a call.
mkdir -p "${scratch}/scripts/ci"
install_marker="${tmp_root}/install-called.txt"
printf '#!/usr/bin/env bash\n: >"%s"\nexit 1\n' "${install_marker}" >"${scratch}/scripts/ci/go-install-retry.sh"
rm -f "${install_marker}"
run_fake "a bad knob is rejected before the baseline check" 2 \
  "ESHU_DEADCODE_MEMORY_INTERVAL must be a positive integer" \
  ESHU_DEADCODE_BASELINE="${scratch}/no-such-baseline.txt" ESHU_DEADCODE_MEMORY_INTERVAL=abc
run_fake "a bad knob is rejected before any deadcode install" 2 \
  "ESHU_DEADCODE_RSS_WARN_KIB must be a positive integer" \
  ESHU_DEADCODE_BIN="${tmp_root}/no-such-deadcode" ESHU_DEADCODE_RSS_WARN_KIB=13GiB
marker_ok=1
if [ ! -e "${install_marker}" ]; then marker_ok=0; fi
verdict "the install step was not reached for a bad knob" "${marker_ok}"

# A finished run reports once, and the 1 KiB threshold makes the fake-time
# RSS warn exactly once.
run_fake_merged ESHU_DEADCODE_RSS_WARN_KIB=1
peak_lines="$(rg -c -e 'deadcode memory: peak' "${out}" || true)"
warn_lines="$(rg -c -e '::warning title=deadcode memory' "${out}" || true)"
peak_once=1
if [ "${rc}" -eq 0 ] && [ "${peak_lines:-0}" -eq 1 ]; then peak_once=0; fi
verdict "a finished run logs exactly one peak report" "${peak_once}"
warn_once=1
if [ "${warn_lines:-0}" -eq 1 ]; then warn_once=0; fi
verdict "a 1 KiB threshold warns exactly once over the fake-time RSS" "${warn_once}"

# --- Heartbeat period, wall time, and --print-current stream split ------------
# --print-current stdout must stay findings only: the start line,
# heartbeats, peak report, and RSS warning all go to stderr, captured to a
# file here so both streams are asserted.
finding='lib/lib.go:4:6: unreachable func: Fake'
pc_stdout="${tmp_root}/pc-stdout.txt"
pc_stderr="${tmp_root}/pc-stderr.txt"
elapsed=0
run_print_current() {
  seed_meminfo
  rc=0
  local t0="${SECONDS}"
  env FAKE_ENV_OUT="${env_out}" FAKE_FINDING="${finding}" ESHU_DEADCODE_BIN="${fake_bin}" \
    ESHU_DEADCODE_MEMINFO="${meminfo_file}" ESHU_DEADCODE_TIME_BIN="${fake_time}" \
    ESHU_DEADCODE_REPO_ROOT="${scratch}" ESHU_DEADCODE_MODULE_DIR="${scratch}" \
    ESHU_DEADCODE_BASELINE="${tmp_root}/empty-baseline.txt" ESHU_DEADCODE_PKGS="./..." \
    "$@" bash "${verifier}" --print-current >"${pc_stdout}" 2>"${pc_stderr}" || rc=$?
  elapsed=$((SECONDS - t0))
}
heartbeat_count() { rg -c -e 'deadcode memory: MemAvailable=' "$1" || true; }

# One 4 s run at a 1 s interval proves the heartbeat repeats, the peak line
# carries the overridden cap and the exact fake-time RSS, and wall time
# covers the fake's sleep but not more than the run itself took.
run_print_current FAKE_SLEEP=4 ESHU_DEADCODE_MEMORY_INTERVAL=1 ESHU_DEADCODE_GOMEMLIMIT=3GiB
pc_ok=1
if [ "${rc}" -eq 0 ] && [ "$(cat "${pc_stdout}")" = "${finding}" ]; then pc_ok=0; fi
verdict "--print-current stdout carries findings only while heartbeats fire" "${pc_ok}"
hb="$(heartbeat_count "${pc_stderr}")"
hb_ok=1
if [ "${hb:-0}" -ge 3 ]; then hb_ok=0; fi
verdict "a 1 s interval logs at least 3 heartbeats over a 4 s run" "${hb_ok}"
assert_contains "peak report on stderr carries the exact fake-time RSS" "${pc_stderr}" \
  "deadcode memory: peak max_rss=2048MiB"
assert_contains "peak report carries the overridden heap cap" "${pc_stderr}" "gomemlimit=3GiB\$"
wall_val="$(rg -o 'wall=[0-9]+s' "${pc_stderr}" | head -n 1 | tr -dc '0-9' || true)"
wall_ok=1
if [ -n "${wall_val}" ] && [ "${wall_val}" -ge 4 ] && [ "${wall_val}" -le $((elapsed + 1)) ]; then wall_ok=0; fi
verdict "peak wall time covers the 4 s fake sleep within the measured run" "${wall_ok}"

# A 3 s interval over the same 4 s run logs exactly one heartbeat: the
# watcher waits out the interval instead of firing every second.
run_fake_merged FAKE_SLEEP=4 ESHU_DEADCODE_MEMORY_INTERVAL=3
hb="$(heartbeat_count "${out}")"
hb_ok=1
if [ "${rc}" -eq 0 ] && [ "${hb:-0}" -eq 1 ]; then hb_ok=0; fi
verdict "a 3 s interval logs exactly 1 heartbeat over a 4 s run" "${hb_ok}"

# The fake drives MemAvailable 8000 -> 2000 -> 9000 MiB with 2 s holds:
# a later heartbeat must still name 2000 as the minimum, and so must the
# peak report.
run_fake_merged FAKE_AVAIL_SEQ="8000 2000 9000" ESHU_DEADCODE_MEMORY_INTERVAL=1
min_ok=1
if [ "${rc}" -eq 0 ]; then min_ok=0; fi
verdict "the MemAvailable sequence run passes" "${min_ok}"
assert_contains "a heartbeat at 9000 MiB still names the 2000 MiB minimum" "${out}" \
  "deadcode memory: MemAvailable=9000MiB SwapFree=2048MiB min=2000MiB"
assert_contains "peak report names the lowest MemAvailable seen" "${out}" \
  "deadcode memory: peak max_rss=2048MiB min_mem_available=2000MiB mem_total=16000MiB"

# Warning boundary against the fake-time RSS of 2097152 KiB: a threshold
# one KiB below warns and names 2047MiB on stderr while --print-current
# stdout stays clean; a threshold equal to the RSS does not warn.
run_print_current FAKE_SLEEP=1 ESHU_DEADCODE_MEMORY_INTERVAL=1 ESHU_DEADCODE_RSS_WARN_KIB=2097151
pc_ok=1
if [ "${rc}" -eq 0 ] && [ "$(cat "${pc_stdout}")" = "${finding}" ]; then pc_ok=0; fi
verdict "--print-current stdout stays clean when the RSS warning fires" "${pc_ok}"
assert_contains "threshold 2097151 warns on stderr and names 2047MiB" "${pc_stderr}" \
  "::warning title=deadcode memory above expected::.*2047MiB.*about 4\.2 GiB \(cmd\) / 7\.0 GiB \(testutil\) is expected at GOMAXPROCS=4\. Check for a new heavy import under go/cmd or internal/testutil\."
assert_contains "--print-current stderr carries the heartbeat" "${pc_stderr}" \
  "deadcode memory: MemAvailable=8000MiB SwapFree=2048MiB min=8000MiB"
run_fake_merged ESHU_DEADCODE_RSS_WARN_KIB=2097152
assert_run "peak report still logs at an equal RSS threshold" 0 "deadcode memory: peak max_rss=2048MiB"
assert_not_contains "threshold 2097152 equal to the RSS does not warn" "${out}" "::warning"

# --- Absent seam inputs --------------------------------------------------------
run_fake_merged ESHU_DEADCODE_MEMINFO="${tmp_root}/no-such-meminfo" FAKE_SLEEP=1 ESHU_DEADCODE_MEMORY_INTERVAL=1
assert_run "a missing meminfo seam file still passes with n/a host facts" 0 \
  "deadcode memory: start mem_total=n/a swap_total=n/a"
assert_contains "a missing meminfo seam file peaks with n/a memory fields" "${out}" \
  "deadcode memory: peak max_rss=2048MiB min_mem_available=n/a mem_total=n/a"
assert_not_contains "a missing meminfo seam file logs no heartbeat" "${out}" \
  "deadcode memory: MemAvailable="
run_fake_merged ESHU_DEADCODE_TIME_BIN="${tmp_root}/no-such-time" ESHU_DEADCODE_RSS_WARN_KIB=1 FAKE_SLEEP=1
assert_run "a missing time seam binary still passes with max_rss=n/a" 0 \
  "deadcode memory: peak max_rss=n/a min_mem_available=8000MiB mem_total=16000MiB"
assert_not_contains "a missing time seam binary emits no RSS warning" "${out}" "::warning"

# --- Real GNU time: deadcode killed by SIGKILL (the OOM-kill shape) ------------
if [ "${real_time_ok}" -eq 0 ]; then
  run_fake_merged ESHU_DEADCODE_TIME_BIN=/usr/bin/time FAKE_SELF_KILL=1
  assert_run "a self-SIGKILLed deadcode fails the verifier with exit 2" 2 "deadcode failed"
  assert_contains "real GNU time still reports a numeric max RSS for the killed run" "${out}" \
    "deadcode memory: peak max_rss=[0-9]+MiB"
else
  note_skip "a self-SIGKILLed deadcode fails the verifier with exit 2" "no GNU time"
  note_skip "real GNU time still reports a numeric max RSS for the killed run" "no GNU time"
fi

# --- SIGKILL: the watcher must stop with its parent ----------------------------
# SIGKILL skips every trap, so the watcher notices the dead parent and
# stops printing. Runs on the seam meminfo file, so it needs no /proc.
# SIGKILL also skips the verifier's own cleanup, so its scratch dir lives
# under kill_tmp, which this suite's EXIT trap removes with tmp_root.
kill_log="${tmp_root}/kill.log"
kill_tmp="${tmp_root}/kill-tmp"
fake_pid_file="${tmp_root}/fake-pid-kill.txt"
seed_meminfo
mkdir -p "${kill_tmp}"
: >"${kill_log}"
env TMPDIR="${kill_tmp}" FAKE_ENV_OUT="${env_out}" FAKE_SLEEP=8 FAKE_PID_OUT="${fake_pid_file}" \
  ESHU_DEADCODE_BIN="${fake_bin}" ESHU_DEADCODE_MEMINFO="${meminfo_file}" \
  ESHU_DEADCODE_TIME_BIN="${fake_time}" ESHU_DEADCODE_REPO_ROOT="${scratch}" \
  ESHU_DEADCODE_MODULE_DIR="${scratch}" ESHU_DEADCODE_BASELINE="${tmp_root}/empty-baseline.txt" \
  ESHU_DEADCODE_PKGS="./..." ESHU_DEADCODE_MEMORY_INTERVAL=1 \
  bash "${verifier}" >"${kill_log}" 2>&1 &
vpid=$!
started=1
for _ in $(seq 1 100); do
  if rg -q -e 'deadcode memory: start' "${kill_log}"; then started=0; break; fi
  sleep 0.1
done
watch_ok=1
if [ "${started}" -eq 0 ]; then
  sleep 1.2
  kill -KILL "${vpid}" 2>/dev/null || true
  wait "${vpid}" 2>/dev/null || true
  sleep 1.6
  size_a="$(wc -c <"${kill_log}" | tr -d ' ')"
  sleep 1.6
  size_b="$(wc -c <"${kill_log}" | tr -d ' ')"
  if [ "${size_a}" -eq "${size_b}" ]; then watch_ok=0; fi
else
  kill -KILL "${vpid}" 2>/dev/null || true
  wait "${vpid}" 2>/dev/null || true
  dump_out "${kill_log}"
fi
fake_pid="$(cat "${fake_pid_file}" 2>/dev/null || true)"
[ -z "${fake_pid}" ] || kill -KILL "${fake_pid}" 2>/dev/null || true
verdict "watcher stops once the verifier is SIGKILLed" "${watch_ok}"

# shellcheck source=scripts/tests/test-verify-go-deadcode-toolsmodule-cases.sh
source "${repo_root}/scripts/tests/test-verify-go-deadcode-toolsmodule-cases.sh"
printf 'pass=%d fail=%d skip=%d\n' "${pass}" "${fail}" "${skips}"
if [ "${fail}" -ne 0 ]; then exit 1; fi
if [ $((pass + skips)) -ne "${expected_assertions}" ]; then
  printf 'not ok - assertion count %d (pass %d + skip %d), want the pinned %d\n' \
    $((pass + skips)) "${pass}" "${skips}" "${expected_assertions}" >&2
  exit 1
fi

# Signal (#12605) and testutil (#12627) suites pin their own assertion totals.
bash "${repo_root}/scripts/tests/test-verify-go-deadcode-signals.sh"
bash "${repo_root}/scripts/tests/test-verify-go-deadcode-testutil.sh"
