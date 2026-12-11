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
workflow_pin="$(rg -o 'cmd/deadcode@v[0-9]+\.[0-9]+\.[0-9]+' "${repo_root}/.github/workflows/go-deadcode.yml" | head -n 1 | rg -o 'v[0-9]+\.[0-9]+\.[0-9]+' | head -n 1)"
if [ -z "${verifier_pin}" ] || [ -z "${gomod_pin}" ] || [ -z "${workflow_pin}" ]; then
  printf 'test-verify-go-deadcode: pin parity: could not resolve pins (verifier=%q gomod=%q workflow=%q)\n' "${verifier_pin}" "${gomod_pin}" "${workflow_pin}" >&2
  exit 2
fi
if [ "${verifier_pin}" != "${gomod_pin}" ] || [ "${verifier_pin}" != "${workflow_pin}" ]; then
  printf 'test-verify-go-deadcode: pin parity FAIL: verifier=%s go.mod=%s workflow=%s (all three must match)\n' "${verifier_pin}" "${gomod_pin}" "${workflow_pin}" >&2
  exit 1
fi
printf 'pin parity: deadcode %s (verifier, go.mod, workflow agree)\n' "${verifier_pin}"

# --- Default pins: heartbeat interval and RSS warning threshold ---------------
# No behavioral case below waits out a default-length interval or builds a
# default-sized warning, so the value is pinned statically: the code default
# and the default the header documents must both match.
interval_pin="$(rg -o 'ESHU_DEADCODE_MEMORY_INTERVAL:-[0-9]+' "${verifier}" | head -n 1 | rg -o '[0-9]+$' | head -n 1)"
rss_pin="$(rg -o 'ESHU_DEADCODE_RSS_WARN_KIB:-[0-9]+' "${verifier}" | head -n 1 | rg -o '[0-9]+$' | head -n 1)"
if [ "${interval_pin}" != "15" ] || ! rg -q -e '\(default 15;' "${verifier}"; then
  printf 'test-verify-go-deadcode: default pin FAIL: ESHU_DEADCODE_MEMORY_INTERVAL code default is %q, want 15 in the code and "(default 15;" in the header\n' "${interval_pin}" >&2
  exit 1
fi
if [ "${rss_pin}" != "13631488" ] || ! rg -q -e 'default 13631488 = 13 GiB' "${verifier}"; then
  printf 'test-verify-go-deadcode: default pin FAIL: ESHU_DEADCODE_RSS_WARN_KIB code default is %q, want 13631488 in the code and "default 13631488 = 13 GiB" in the header\n' "${rss_pin}" >&2
  exit 1
fi
printf 'default pins: memory interval 15 s, RSS warning 13631488 KiB (code and header agree)\n'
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

# --- Memory budget and peak-memory report (#12594) ---------------------------
# The whole-tree analysis peaked at 15.6 to 15.9 GiB resident (measured on a
# dev host) against a 16 GB hosted runner, and hosted runs of this step were
# ended by a runner shutdown signal with no deadcode finding. Memory
# exhaustion is the likely cause, not proven. The verifier now caps the Go
# heap with GOMEMLIMIT and logs start, heartbeat, and peak memory so a future
# kill can be attributed. A fake deadcode binary records the environment it
# receives, so these cases need no whole-tree run.
fake_bin="${tmp_root}/fake-deadcode"
env_out="${tmp_root}/fake-env.txt"
cat >"${fake_bin}" <<'FAKE'
#!/usr/bin/env bash
printf '%s' "${GOMEMLIMIT:-unset}" >"${FAKE_ENV_OUT}"
[ -z "${FAKE_PID_OUT:-}" ] || printf '%s' "$$" >"${FAKE_PID_OUT}"
[ -z "${FAKE_SLEEP:-}" ] || sleep "${FAKE_SLEEP}"
[ -z "${FAKE_FINDING:-}" ] || printf '%s\n' "${FAKE_FINDING}"
exit "${FAKE_EXIT:-0}"
FAKE
chmod +x "${fake_bin}"
: >"${tmp_root}/empty-baseline.txt"

# run_fake <name> <want-exit> <pattern> [VAR=value ...]: run the verifier
# with the fake binary (stdout and stderr merged into ${out}).
run_fake() {
  local name="$1" want="$2" pattern="$3" rc=0 ok=1
  shift 3
  env FAKE_ENV_OUT="${env_out}" ESHU_DEADCODE_BIN="${fake_bin}" \
    ESHU_DEADCODE_REPO_ROOT="${scratch}" ESHU_DEADCODE_MODULE_DIR="${scratch}" \
    ESHU_DEADCODE_BASELINE="${tmp_root}/empty-baseline.txt" ESHU_DEADCODE_PKGS="./..." \
    "$@" bash "${verifier}" >"${out}" 2>&1 || rc=$?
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
expect_env() {
  local name="$1" want="$2" got
  got="$(cat "${env_out}" 2>/dev/null || true)"
  if [ "${got}" = "${want}" ]; then
    printf 'ok - %s\n' "${name}"
    pass=$((pass + 1))
  else
    printf 'not ok - %s (GOMEMLIMIT=%q, want %q)\n' "${name}" "${got}" "${want}" >&2
    fail=$((fail + 1))
  fi
}

run_fake "GREEN: fake deadcode passes" 0 "PASS"
expect_env "GOMEMLIMIT defaults to 8GiB for the deadcode process" "8GiB"
run_fake "GREEN: ESHU_DEADCODE_GOMEMLIMIT overrides the heap cap" 0 "PASS" ESHU_DEADCODE_GOMEMLIMIT=3GiB
expect_env "override reaches the deadcode process" "3GiB"
run_fake "peak-memory report is logged on a passing run" 0 "deadcode memory: peak max_rss=.*status=finished"
run_fake "peak-memory report is logged when deadcode fails" 2 "deadcode memory: peak max_rss=.*status=finished" FAKE_EXIT=1
run_fake "start line logs host memory, swap, cpus, and the heap cap" 0 \
  "deadcode memory: start mem_total=[0-9A-Za-z/]+ swap_total=[0-9A-Za-z/]+ nproc=[0-9A-Za-z/]+ gomemlimit=8GiB"
run_fake "start line shows the overridden heap cap" 0 "deadcode memory: start .*gomemlimit=3GiB" ESHU_DEADCODE_GOMEMLIMIT=3GiB
run_fake "a non-integer RSS warning threshold fails closed" 2 "ESHU_DEADCODE_RSS_WARN_KIB must be an integer" \
  ESHU_DEADCODE_RSS_WARN_KIB=13GiB
run_fake "a non-integer memory interval fails closed" 2 "ESHU_DEADCODE_MEMORY_INTERVAL must be a positive integer" \
  ESHU_DEADCODE_MEMORY_INTERVAL=abc
run_fake "a zero memory interval fails closed" 2 "ESHU_DEADCODE_MEMORY_INTERVAL must be a positive integer" \
  ESHU_DEADCODE_MEMORY_INTERVAL=0
run_fake "an all-zero memory interval fails closed and names the value given" 2 \
  "ESHU_DEADCODE_MEMORY_INTERVAL must be a positive integer .*: 000\$" ESHU_DEADCODE_MEMORY_INTERVAL=000
run_fake "an overflowing memory interval fails closed" 2 "ESHU_DEADCODE_MEMORY_INTERVAL must be a positive integer" \
  ESHU_DEADCODE_MEMORY_INTERVAL=99999999999999999999
run_fake "an overflowing RSS warning threshold fails closed" 2 "ESHU_DEADCODE_RSS_WARN_KIB must be an integer" \
  ESHU_DEADCODE_RSS_WARN_KIB=99999999999999999999
run_fake "a zero-padded memory interval is read as decimal" 0 "PASS" ESHU_DEADCODE_MEMORY_INTERVAL=015
run_fake "a zero-padded memory interval with a non-octal digit is read as decimal" 0 "PASS" ESHU_DEADCODE_MEMORY_INTERVAL=019
if rg -q -e 'value too great for base|syntax error' "${out}"; then
  printf 'not ok - zero-padded memory interval hit an arithmetic error\n' >&2
  sed 's/^/    | /' "${out}" >&2
  fail=$((fail + 1))
fi
run_fake "a zero-padded RSS threshold is read as decimal, not octal" 0 "deadcode memory: peak max_rss=.*status=finished" \
  ESHU_DEADCODE_RSS_WARN_KIB=08
if rg -q -e 'value too great for base|syntax error' "${out}"; then
  printf 'not ok - zero-padded RSS threshold hit an arithmetic error\n' >&2
  sed 's/^/    | /' "${out}" >&2
  fail=$((fail + 1))
fi

# A typo in a knob must fail before the baseline check and before any network
# install of deadcode, so it costs no install. The stub installer records a
# call; a missing baseline must not mask the knob error either.
mkdir -p "${scratch}/scripts/ci"
install_marker="${tmp_root}/install-called.txt"
printf '#!/usr/bin/env bash\n: >"%s"\nexit 1\n' "${install_marker}" >"${scratch}/scripts/ci/go-install-retry.sh"
rm -f "${install_marker}"
run_fake "a bad knob is rejected before the baseline check" 2 "ESHU_DEADCODE_MEMORY_INTERVAL must be a positive integer" \
  ESHU_DEADCODE_BASELINE="${scratch}/no-such-baseline.txt" ESHU_DEADCODE_MEMORY_INTERVAL=abc
run_fake "a bad knob is rejected before any deadcode install" 2 "ESHU_DEADCODE_RSS_WARN_KIB must be an integer" \
  ESHU_DEADCODE_BIN="${tmp_root}/no-such-deadcode" ESHU_DEADCODE_RSS_WARN_KIB=13GiB
if [ -e "${install_marker}" ]; then
  printf 'not ok - a bad knob still reached the deadcode install\n' >&2
  fail=$((fail + 1))
else
  printf 'ok - the install step was not reached for a bad knob\n'
  pass=$((pass + 1))
fi

# A finished run reports once: the EXIT trap must not add a second,
# status=interrupted peak line (or a second warning) after deadcode returned.
run_fake "a finished run logs exactly one peak report" 0 "status=finished" ESHU_DEADCODE_RSS_WARN_KIB=1
peak_lines="$(rg -c -e 'deadcode memory: peak' "${out}" || true)"
warn_lines="$(rg -c -e '::warning' "${out}" || true)"
want_warn=0
if [ -x /usr/bin/time ] && /usr/bin/time -f '%M' -o /dev/null true 2>/dev/null; then want_warn=1; fi
if [ "${peak_lines:-0}" -eq 1 ] && [ "${warn_lines:-0}" -eq "${want_warn}" ] && ! rg -q -e 'status=interrupted' "${out}"; then
  printf 'ok - a finished run logs one peak line and %s warning(s), none interrupted\n' "${want_warn}"
  pass=$((pass + 1))
else
  printf 'not ok - finished run logged %s peak line(s) and %s warning(s), want 1 and %s\n' \
    "${peak_lines:-0}" "${warn_lines:-0}" "${want_warn}" >&2
  sed 's/^/    | /' "${out}" >&2
  fail=$((fail + 1))
fi

if [ -r /proc/meminfo ]; then
  run_fake "heartbeat logs MemAvailable and SwapFree while deadcode runs" 0 \
    "deadcode memory: MemAvailable=[0-9]+MiB SwapFree=[0-9]+MiB" \
    FAKE_SLEEP=3 ESHU_DEADCODE_MEMORY_INTERVAL=1
  run_fake "report names the lowest MemAvailable seen" 0 "min_mem_available=[0-9]+MiB" \
    FAKE_SLEEP=2 ESHU_DEADCODE_MEMORY_INTERVAL=1
fi

# RSS warning: the fake runs under GNU time, so its max RSS is a few MiB; a
# 1 KiB threshold trips the warning and the default 13 GiB threshold must not.
if [ -x /usr/bin/time ] && /usr/bin/time -f '%M' -o /dev/null true 2>/dev/null; then
  run_fake "max RSS over the threshold emits a GitHub warning" 0 "::warning title=deadcode memory near the runner limit::" \
    ESHU_DEADCODE_RSS_WARN_KIB=1
  run_fake "max RSS under the default threshold emits no warning" 0 ""
  if rg -q -e '::warning' "${out}"; then
    printf 'not ok - warning emitted below the default threshold\n' >&2
    fail=$((fail + 1))
  fi
fi

# --print-current stdout must stay findings only: memory lines, the start
# line, heartbeats, and the RSS warning all go to stderr. FAKE_SLEEP=2 with a
# one-second interval makes the heartbeat fire during the run, so a heartbeat
# or watcher that wrote to stdout would pollute the capture.
finding='lib/lib.go:4:6: unreachable func: Fake'
print_current() {
  env FAKE_ENV_OUT="${env_out}" FAKE_FINDING="${finding}" FAKE_SLEEP=2 ESHU_DEADCODE_MEMORY_INTERVAL=1 \
    ESHU_DEADCODE_BIN="${fake_bin}" ESHU_DEADCODE_REPO_ROOT="${scratch}" ESHU_DEADCODE_MODULE_DIR="${scratch}" \
    ESHU_DEADCODE_BASELINE="${tmp_root}/empty-baseline.txt" ESHU_DEADCODE_PKGS="./..." \
    "$@" bash "${verifier}" --print-current 2>/dev/null
}
cur_out="$(print_current)"
if [ "${cur_out}" = "${finding}" ]; then
  printf 'ok - --print-current stdout carries findings only (heartbeat fired)\n'
  pass=$((pass + 1))
else
  printf 'not ok - --print-current stdout polluted: %q\n' "${cur_out}" >&2
  fail=$((fail + 1))
fi
cur_out="$(print_current ESHU_DEADCODE_RSS_WARN_KIB=1)"
if [ "${cur_out}" = "${finding}" ]; then
  printf 'ok - --print-current stdout stays clean when the RSS warning fires\n'
  pass=$((pass + 1))
else
  printf 'not ok - --print-current stdout polluted by the warning: %q\n' "${cur_out}" >&2
  fail=$((fail + 1))
fi

# start_background <log> [VAR=value ...]: run the verifier over a slow fake in
# the background, wait for its start line, and set vpid.
vpid=""
launcher=(bash)
start_background() {
  local log="$1"
  shift
  : >"${log}"
  env FAKE_ENV_OUT="${env_out}" FAKE_SLEEP=6 ESHU_DEADCODE_MEMORY_INTERVAL=1 ESHU_DEADCODE_BIN="${fake_bin}" \
    ESHU_DEADCODE_REPO_ROOT="${scratch}" ESHU_DEADCODE_MODULE_DIR="${scratch}" \
    ESHU_DEADCODE_BASELINE="${tmp_root}/empty-baseline.txt" ESHU_DEADCODE_PKGS="./..." \
    "$@" "${launcher[@]}" "${verifier}" >"${log}" 2>&1 &
  vpid=$!
  for _ in $(seq 1 100); do
    rg -q -e 'deadcode memory: start' "${log}" && return 0
    sleep 0.1
  done
  return 1
}

# A runner shutdown sends SIGTERM mid-run (a closed terminal sends SIGHUP and
# Ctrl-C SIGINT): the peak report must still appear, and the deadcode process
# must not outlive the verifier (a local kill would otherwise leave a ~12 GiB
# analysis running after "interrupted").
if ! command -v pgrep >/dev/null 2>&1; then
  printf 'not ok - pgrep not found: the verifier needs it to stop the deadcode process tree on a signal\n' >&2
  fail=$((fail + 1))
fi
# A background job of a non-interactive shell starts with SIGINT ignored, and
# bash cannot reset a signal ignored at entry, so the SIGINT case launches the
# verifier through python with the default disposition restored.
default_int_launcher=(python3 -I -c 'import os, signal, sys; signal.signal(signal.SIGINT, signal.SIG_DFL); os.execvp("bash", ["bash", sys.argv[1]])')

# signal_case <SIG> <want-exit> <launcher-word>...: send <SIG> to the running
# verifier and check the exit code, the interrupted report, and that the fake
# deadcode process is gone.
signal_case() {
  local sig="$1" want_rc="$2" rc=0 fake_pid fake_alive log pid_file
  shift 2
  launcher=("$@")
  log="${tmp_root}/${sig}.log"
  pid_file="${tmp_root}/fake-pid-${sig}.txt"
  rm -f "${pid_file}"
  if ! start_background "${log}" FAKE_PID_OUT="${pid_file}"; then
    printf 'not ok - verifier never logged its start line (SIG%s)\n' "${sig}" >&2
    fail=$((fail + 1))
    return 0
  fi
  for _ in $(seq 1 50); do
    [ -s "${pid_file}" ] && break
    sleep 0.1
  done
  kill -"${sig}" "${vpid}"
  { wait "${vpid}" || rc=$?; } 2>/dev/null
  if [ "${rc}" -eq "${want_rc}" ] && rg -q -e 'deadcode memory: peak max_rss=.*status=interrupted' "${log}"; then
    printf 'ok - SIG%s mid-run still logs the peak report (status=interrupted)\n' "${sig}"
    pass=$((pass + 1))
  else
    printf 'not ok - SIG%s report missing (exit %s, want %s)\n' "${sig}" "${rc}" "${want_rc}" >&2
    sed 's/^/    | /' "${log}" >&2
    fail=$((fail + 1))
  fi
  fake_pid="$(cat "${pid_file}" 2>/dev/null || true)"
  fake_alive=1
  for _ in $(seq 1 20); do
    if [ -n "${fake_pid}" ] && ! kill -0 "${fake_pid}" 2>/dev/null; then
      fake_alive=0
      break
    fi
    sleep 0.1
  done
  if [ -n "${fake_pid}" ] && [ "${fake_alive}" -eq 0 ]; then
    printf 'ok - SIG%s to the verifier also stops the deadcode process\n' "${sig}"
    pass=$((pass + 1))
  else
    printf 'not ok - deadcode process %s outlived the SIG%s verifier\n' "${fake_pid:-unknown}" "${sig}" >&2
    [ -z "${fake_pid}" ] || kill -KILL "${fake_pid}" 2>/dev/null || true
    fail=$((fail + 1))
  fi
}
signal_case TERM 143 bash
signal_case HUP 129 bash
signal_case INT 130 "${default_int_launcher[@]}"
launcher=(bash)

# SIGKILL skips every trap, so the watcher must notice the dead parent and
# stop printing instead of leaking heartbeats into the step log.
if [ -r /proc/meminfo ]; then
  kill_log="${tmp_root}/kill.log"
  if start_background "${kill_log}"; then
    sleep 1.5
    kill -KILL "${vpid}"
    wait "${vpid}" 2>/dev/null || true
    sleep 3
    size_a="$(wc -c <"${kill_log}")"
    sleep 2
    size_b="$(wc -c <"${kill_log}")"
    if [ "${size_a}" -eq "${size_b}" ]; then
      printf 'ok - watcher stops once the verifier is SIGKILLed\n'
      pass=$((pass + 1))
    else
      printf 'not ok - watcher kept logging after SIGKILL (%s -> %s bytes)\n' "${size_a}" "${size_b}" >&2
      fail=$((fail + 1))
    fi
  else
    printf 'not ok - verifier never logged its start line\n' >&2
    fail=$((fail + 1))
  fi
fi

printf 'pass=%d fail=%d\n' "${pass}" "${fail}"
[ "${fail}" -eq 0 ]
