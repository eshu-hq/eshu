#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Signal proof for scripts/verify/go-deadcode.sh (#12605). Runs a fake
# deadcode (a loop that spawns one grandchild sleeper) through the same
# MEMINFO and TIME_BIN seams as scripts/tests/test-verify-go-deadcode.sh, sends
# SIGTERM, SIGHUP, and SIGINT to the verifier process only, and asserts
# the exit code, exactly one interrupted report line, and no surviving
# fake or grandchild process. One case ignores TERM so only KILL can end
# it. One case empties the GNU time file so the report must fall back to
# the VmHWM peak. One case removes GNU time and the proc root so the
# report must print max_rss=n/a with a reason. Further cases prove the
# runner's exec wiring delivers SIGINT, a TERM-ignoring grandchild dies
# with the group, a repeated SIGTERM stays one report, a TERM sent
# during SIGINT handling stays one SIGINT report, a host without
# setsid still reaps a TERM-ignoring grandchild, a parent-death
# watchdog that crashes on startup cannot hang the verifier on its
# FIFO, inherited monitor mode cannot fake a pass, real GNU time
# supplies the RSS, and a SIGKILL of the verifier's whole group
# strands nothing, process or scratch file. Every
# assertion prints one ok, not ok, or skip line through one helper, and
# the suite pins its expected assertion count (skips are subtracted).
#
# Tools this suite needs: bash, cat, chmod, dirname, env, kill, ln,
# mkdir, mktemp, rg, rm, sed, seq, setsid, sleep, true. It needs no text search
# over the process list and no scripting-language launcher.
# SIGINT delivery: a background job started without job control inherits
# SIGINT ignored, so each launch happens under set -m and the suite
# shell drops back to set +m at once; the verifier keeps the default
# SIGINT disposition, which its trap then handles. An inherited ignored
# SIGHUP (a detached parent shell) cannot be trapped at all, so the
# launch resets HUP, INT, and TERM to their defaults through env where
# supported, and the SIGHUP case skips where even that is unavailable.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
verifier="${repo_root}/scripts/verify/go-deadcode.sh"
pass=0
fail=0
skips=0
expected_assertions=91 # pinned; update when adding or removing a case
note_ok() { printf 'ok - %s\n' "$1"; pass=$((pass + 1)); }
note_fail() { printf 'not ok - %s\n' "$1" >&2; fail=$((fail + 1)); }
note_skip() { printf 'skip - %s (%s)\n' "$1" "$2"; skips=$((skips + 1)); }
verdict() {
  if [ "$2" -eq 0 ]; then note_ok "$1"; else note_fail "$1"; fi
}
dump_out() { sed 's/^/    | /' "$1" >&2; }

# --- Static shape: the banned helpers stay out of every script ---------------
banned_proc='pg''rep'
banned_lang='py''thon3'
proc_lib="${repo_root}/scripts/lib/common/deadcode-proc.sh"
testutil_lib="${repo_root}/scripts/lib/common/deadcode-testutil.sh"
testutil_suite="${repo_root}/scripts/tests/test-verify-go-deadcode-testutil.sh"
ok=0
rg -q -e "${banned_proc}" "${verifier}" "${proc_lib}" "${testutil_lib}" "${testutil_suite}" "${BASH_SOURCE[0]}" && ok=1
verdict "no script depends on a process-list search tool" "${ok}"
ok=0
rg -q -e "${banned_lang}" "${verifier}" "${proc_lib}" "${testutil_lib}" "${testutil_suite}" "${BASH_SOURCE[0]}" && ok=1
verdict "no script depends on a scripting-language launcher" "${ok}"
ok=1
if rg -q -e 'run: exec bash scripts/verify/go-deadcode\.sh' "${repo_root}/.github/workflows/go-quality.yml"; then ok=0; fi
verdict "the workflow step execs the verifier so cancel signals reach it" "${ok}"

tmp_root="$(mktemp -d)"
cleanup_pids=""
cleanup() {
  # shellcheck disable=SC2086
  for p in ${cleanup_pids}; do kill -KILL "${p}" 2>/dev/null || true; done
  rm -rf "${tmp_root}" 2>/dev/null || true
}
trap cleanup EXIT
unset ESHU_DEADCODE_GOMEMLIMIT ESHU_DEADCODE_TESTUTIL_GOMEMLIMIT ESHU_DEADCODE_MEMORY_INTERVAL ESHU_DEADCODE_RSS_WARN_KIB
unset ESHU_DEADCODE_MEMINFO ESHU_DEADCODE_TIME_BIN ESHU_DEADCODE_PROC_ROOT

module_dir="${tmp_root}/module"
mkdir -p "${module_dir}"
: >"${tmp_root}/empty-baseline.txt"
meminfo_file="${tmp_root}/meminfo"
seed_meminfo() {
  printf 'MemTotal: 16384000 kB\nMemAvailable: 8192000 kB\nSwapTotal: 4194304 kB\nSwapFree: 2097152 kB\n' >"${meminfo_file}"
}

fake_bin="${tmp_root}/fake-deadcode"
cat >"${fake_bin}" <<'FAKE'
#!/usr/bin/env bash
[ -z "${FAKE_IGNORE_TERM:-}" ] || trap '' TERM
FAKE
cat >>"${fake_bin}" <<'FAKE'
[ -z "${FAKE_PID_OUT:-}" ] || printf '%s' "$$" >"${FAKE_PID_OUT}"
if [ -n "${FAKE_CHILD_PID_OUT:-}" ]; then
  if [ -n "${FAKE_CHILD_IGNORE_TERM:-}" ]; then
    bash -c 'trap "" TERM; while :; do sleep 1; done' &
  else
    sleep 30 &
  fi
  printf '%s' "$!" >"${FAKE_CHILD_PID_OUT}"
fi
FAKE
cat >>"${fake_bin}" <<'FAKE'
[ -z "${FAKE_READY_OUT:-}" ] || : >"${FAKE_READY_OUT}"
while :; do sleep 1; done
FAKE
fake_time="${tmp_root}/fake-time"
cat >"${fake_time}" <<'FAKETIME'
#!/usr/bin/env bash
[ "$1" = -f ] && [ "$2" = %M ] && [ "$3" = -o ] || exit 97
time_out="$4"; shift 4; time_rc=0; "$@" || time_rc=$?
FAKETIME
cat >>"${fake_time}" <<'FAKETIME'
if [ -n "${FAKE_TIME_EMPTY:-}" ]; then
  : >"${time_out}"
else
  printf '%s\n' 2097152 >"${time_out}"
fi
exit "${time_rc}"
FAKETIME
chmod +x "${fake_bin}" "${fake_time}"

# proc_dead <pid>: true when the pid is gone or a zombie.
proc_dead() {
  [ -n "$1" ] || return 1
  kill -0 "$1" 2>/dev/null || return 0
  if [ -r "/proc/$1/stat" ]; then
    local rest
    rest="$(cat "/proc/$1/stat" 2>/dev/null || true)"
    rest="${rest##*) }"
    [ "${rest%% *}" = "Z" ] && return 0
  fi
  return 1
}

# skip_case <label> [reason]: six skipped assertions keep the pinned total.
skip_case() {
  local reason="${2:-needs /proc and setsid}"
  note_skip "$1: exit code" "${reason}"
  note_skip "$1: one interrupted line" "${reason}"
  note_skip "$1: interrupted values" "${reason}"
  note_skip "$1: fake deadcode stops" "${reason}"
  note_skip "$1: grandchild stops" "${reason}"
  note_skip "$1: no job or peak noise" "${reason}"
}

signals_ok=0
if [ -d /proc ] && command -v setsid >/dev/null 2>&1; then signals_ok=1; fi

# Signal-disposition reset: env --default-signal undoes an inherited
# ignore before the verifier starts. Without it, whether SIGHUP can be
# trapped at all is probed in a throwaway shell; exit 42 means trappable.
ds_args=()
hup_ok=1
if env --default-signal=HUP,INT,TERM true 2>/dev/null; then
  ds_args=('--default-signal=HUP,INT,TERM')
else
  probe_rc=0
  bash -c 'trap "exit 42" HUP; kill -HUP $$' 2>/dev/null || probe_rc=$?
  if [ "${probe_rc}" -ne 42 ]; then hup_ok=0; fi
fi

# Real GNU time probe, mirroring scripts/tests/test-verify-go-deadcode.sh.
real_time_ok=1
if [ -x /usr/bin/time ] && /usr/bin/time -f '%M' -o /dev/null true 2>/dev/null; then real_time_ok=0; fi

# A PATH without setsid: links to every tool the verifier and the
# fakes use, so only setsid is missing on the no-setsid case.
nosetsid_bin="${tmp_root}/nosetsid-bin"
mkdir -p "${nosetsid_bin}"
for tool in awk bash cat comm dirname env getconf mkdir mkfifo mktemp nproc rm sed sleep sort tail tr wc; do
  tool_path="$(command -v "${tool}" || true)"
  if [ -n "${tool_path}" ]; then ln -s "${tool_path}" "${nosetsid_bin}/${tool}"; fi
done
# A setsid that crashes only for the watchdog launch (its bash -c name
# is the fourth argument), so the verifier must not block on the FIFO.
crash_bin="${tmp_root}/crash-bin"
mkdir -p "${crash_bin}"
{
  printf '#!/usr/bin/env bash\n'
  # The ${4:-} is the wrapper's own argument, expanded when it runs.
  # shellcheck disable=SC2016
  printf 'if [ "${4:-}" = "deadcode-pdeath" ]; then exit 1; fi\n'
  printf 'exec %s "$@"\n' "$(command -v setsid)"
} >"${crash_bin}/setsid"
chmod +x "${crash_bin}/setsid"

# One-shot launch switches, reset by run_signal_case after each case.
launch_mode=direct
double_signal=0
second_signal=""

# run_signal_case <label> <signal> <want-rc> <line-pattern> [VAR=value ...]
run_signal_case() {
  local label="$1" sig="$2" want_rc="$3" pattern="$4"
  shift 4
  local mode="${launch_mode}" dbl="${double_signal}" second="${second_signal}"
  launch_mode=direct
  double_signal=0
  second_signal=""
  if [ "${signals_ok}" -eq 0 ]; then
    skip_case "${label}"
    return 0
  fi
  if [ "${sig}" = "HUP" ] && [ "${hup_ok}" -eq 0 ]; then
    skip_case "${label}" "SIGHUP inherited ignored and env lacks --default-signal"
    return 0
  fi
  seed_meminfo
  local dir="${tmp_root}/${label}"
  mkdir -p "${dir}"
  set -m
  if [ "${mode}" = "exec" ]; then
    # The hosted runner wraps a step in bash -e; exec must replace that
    # wrapper so the signal below reaches the verifier, not a shell
    # that ignores SIGINT and forwards nothing. The single-quoted $1
    # is the inner shell's own argument, expanded there.
    # shellcheck disable=SC2016
    env ${ds_args[@]+"${ds_args[@]}"} FAKE_PID_OUT="${dir}/fake.pid" FAKE_CHILD_PID_OUT="${dir}/child.pid" \
      FAKE_READY_OUT="${dir}/ready" ESHU_DEADCODE_BIN="${fake_bin}" \
      ESHU_DEADCODE_MEMINFO="${meminfo_file}" ESHU_DEADCODE_TIME_BIN="${fake_time}" \
      ESHU_DEADCODE_REPO_ROOT="${module_dir}" ESHU_DEADCODE_MODULE_DIR="${module_dir}" \
      ESHU_DEADCODE_BASELINE="${tmp_root}/empty-baseline.txt" ESHU_DEADCODE_PKGS="./..." \
      ESHU_DEADCODE_MEMORY_INTERVAL=1 \
      "$@" bash -e -c 'exec bash "$1"' deadcode-execwrap "${verifier}" >"${dir}/log" 2>&1 &
  else
    env ${ds_args[@]+"${ds_args[@]}"} FAKE_PID_OUT="${dir}/fake.pid" FAKE_CHILD_PID_OUT="${dir}/child.pid" \
      FAKE_READY_OUT="${dir}/ready" ESHU_DEADCODE_BIN="${fake_bin}" \
      ESHU_DEADCODE_MEMINFO="${meminfo_file}" ESHU_DEADCODE_TIME_BIN="${fake_time}" \
      ESHU_DEADCODE_REPO_ROOT="${module_dir}" ESHU_DEADCODE_MODULE_DIR="${module_dir}" \
      ESHU_DEADCODE_BASELINE="${tmp_root}/empty-baseline.txt" ESHU_DEADCODE_PKGS="./..." \
      ESHU_DEADCODE_MEMORY_INTERVAL=1 \
      "$@" bash "${verifier}" >"${dir}/log" 2>&1 &
  fi
  local vpid=$!
  set +m
  # The hang watchdog runs in its own session so stopping it by group
  # also ends its sleep, which would otherwise hold stdout open.
  # shellcheck disable=SC2016
  setsid bash -c 'sleep 15; kill -KILL "$1" 2>/dev/null' deadcode-hangwd "${vpid}" &
  local wd=$!
  local ready=1
  for _ in $(seq 1 100); do
    if [ -e "${dir}/ready" ] && rg -q -e 'deadcode memory: start' "${dir}/log"; then ready=0; break; fi
    sleep 0.1
  done
  local fake_pid="" child_pid=""
  fake_pid="$(cat "${dir}/fake.pid" 2>/dev/null || true)"
  child_pid="$(cat "${dir}/child.pid" 2>/dev/null || true)"
  cleanup_pids="${cleanup_pids} ${vpid} ${fake_pid} ${child_pid}"
  kill -"${sig}" "${vpid}" 2>/dev/null || true
  if [ -n "${second}" ]; then
    sleep 0.2
    kill -"${second}" "${vpid}" 2>/dev/null || true
  fi
  if [ "${dbl}" -eq 1 ]; then
    kill -"${sig}" "${vpid}" 2>/dev/null || true
    sleep 0.2
    kill -"${sig}" "${vpid}" 2>/dev/null || true
  fi
  local rc=0
  wait "${vpid}" 2>/dev/null || rc=$?
  kill -KILL -- "-${wd}" 2>/dev/null || true
  wait "${wd}" 2>/dev/null || true
  local ok=1
  if [ "${ready}" -eq 0 ] && [ "${rc}" -eq "${want_rc}" ]; then ok=0; fi
  verdict "${label}: SIG${sig} exits ${want_rc}" "${ok}"
  local lines
  lines="$(rg -c -e 'deadcode memory: interrupted' "${dir}/log" || true)"
  ok=1
  if [ "${lines:-0}" -eq 1 ]; then ok=0; fi
  verdict "${label}: exactly one interrupted line" "${ok}"
  ok=1
  if rg -q -e "${pattern}" "${dir}/log"; then ok=0; fi
  verdict "${label}: interrupted line carries signal and memory values" "${ok}"
  if [ "${ok}" -ne 0 ]; then dump_out "${dir}/log"; fi
  ok=1
  if proc_dead "${fake_pid}"; then ok=0; fi
  verdict "${label}: fake deadcode process stops" "${ok}"
  ok=1
  if proc_dead "${child_pid}"; then ok=0; fi
  verdict "${label}: grandchild process stops" "${ok}"
  ok=0
  if rg -q -e 'deadcode memory: peak|\] Done|Terminated' "${dir}/log"; then ok=1; fi
  verdict "${label}: no peak line or job-control noise" "${ok}"
  kill -KILL "${fake_pid}" 2>/dev/null || true
  kill -KILL "${child_pid}" 2>/dev/null || true
}

base='deadcode memory: interrupted signal=SIG%s max_rss=2048MiB max_rss_source=gnu-time mem_available=8000MiB swap_free=2048MiB min_mem_available=8000MiB mem_total=16000MiB wall=[0-9]+s gomemlimit=8GiB$'
# shellcheck disable=SC2059
run_signal_case sigterm TERM 143 "$(printf "${base}" TERM)"
# shellcheck disable=SC2059
run_signal_case sighup HUP 129 "$(printf "${base}" HUP)"
# shellcheck disable=SC2059
run_signal_case sigint INT 130 "$(printf "${base}" INT)"
# shellcheck disable=SC2059
run_signal_case ignore-term TERM 143 "$(printf "${base}" TERM)" FAKE_IGNORE_TERM=1
run_signal_case empty-time TERM 143 \
  'deadcode memory: interrupted signal=SIGTERM max_rss=[0-9]+MiB max_rss_source=vm-hwm mem_available=8000MiB' \
  FAKE_TIME_EMPTY=1
run_signal_case unmeasured TERM 143 \
  'deadcode memory: interrupted signal=SIGTERM max_rss=n/a max_rss_source=none max_rss_reason=gnu-time-empty-and-vm-hwm-unavailable mem_available=8000MiB' \
  ESHU_DEADCODE_TIME_BIN="${tmp_root}/no-such-time" ESHU_DEADCODE_PROC_ROOT="${tmp_root}/no-such-proc"
launch_mode="exec"
# shellcheck disable=SC2059
run_signal_case exec-int INT 130 "$(printf "${base}" INT)"
# shellcheck disable=SC2059
run_signal_case child-ignores-term TERM 143 "$(printf "${base}" TERM)" FAKE_CHILD_IGNORE_TERM=1
double_signal=1
# shellcheck disable=SC2059
run_signal_case double-term TERM 143 "$(printf "${base}" TERM)"
second_signal=TERM
# shellcheck disable=SC2059
run_signal_case int-then-term INT 130 "$(printf "${base}" INT)" FAKE_IGNORE_TERM=1
# shellcheck disable=SC2059
run_signal_case no-setsid TERM 143 "$(printf "${base}" TERM)" FAKE_CHILD_IGNORE_TERM=1 PATH="${nosetsid_bin}"
# shellcheck disable=SC2059
run_signal_case watchdog-crash TERM 143 "$(printf "${base}" TERM)" PATH="${crash_bin}:${PATH}"
# shellcheck disable=SC2059
run_signal_case monitor TERM 143 "$(printf "${base}" TERM)" \
  'SHELLOPTS=braceexpand:hashall:interactive-comments:monitor'
if [ "${real_time_ok}" -eq 0 ]; then
  run_signal_case real-time TERM 143 \
    'deadcode memory: interrupted signal=SIGTERM max_rss=[0-9]+MiB max_rss_source=gnu-time mem_available=8000MiB' \
    ESHU_DEADCODE_TIME_BIN=/usr/bin/time
else
  skip_case real-time "no GNU time"
fi

# run_sigkill_case: a SIGKILL of the verifier's whole group runs no trap,
# and setsid puts the fake outside that group; only the parent-death
# watchdog can end it. The verifier leads its own session here, so the
# group kill reaches the verifier and its memory watcher but neither
# the fake's session nor the watchdog's.
run_sigkill_case() {
  if [ "${signals_ok}" -eq 0 ]; then
    note_skip "sigkill-group: verifier exits 137" "needs /proc and setsid"
    note_skip "sigkill-group: fake deadcode stops" "needs /proc and setsid"
    note_skip "sigkill-group: grandchild stops" "needs /proc and setsid"
    note_skip "sigkill-group: scratch directory removed" "needs /proc and setsid"
    return 0
  fi
  seed_meminfo
  local dir="${tmp_root}/sigkill-group"
  mkdir -p "${dir}/vtmp"
  env ${ds_args[@]+"${ds_args[@]}"} TMPDIR="${dir}/vtmp" FAKE_PID_OUT="${dir}/fake.pid" FAKE_CHILD_PID_OUT="${dir}/child.pid" \
    FAKE_READY_OUT="${dir}/ready" ESHU_DEADCODE_BIN="${fake_bin}" \
    ESHU_DEADCODE_MEMINFO="${meminfo_file}" ESHU_DEADCODE_TIME_BIN="${fake_time}" \
    ESHU_DEADCODE_REPO_ROOT="${module_dir}" ESHU_DEADCODE_MODULE_DIR="${module_dir}" \
    ESHU_DEADCODE_BASELINE="${tmp_root}/empty-baseline.txt" ESHU_DEADCODE_PKGS="./..." \
    ESHU_DEADCODE_MEMORY_INTERVAL=1 \
    setsid bash "${verifier}" >"${dir}/log" 2>&1 &
  local vpid=$!
  # shellcheck disable=SC2016
  setsid bash -c 'sleep 15; kill -KILL "$1" 2>/dev/null' deadcode-hangwd "${vpid}" &
  local wd=$!
  local ready=1
  for _ in $(seq 1 100); do
    if [ -e "${dir}/ready" ] && rg -q -e 'deadcode memory: start' "${dir}/log"; then ready=0; break; fi
    sleep 0.1
  done
  local fake_pid="" child_pid=""
  fake_pid="$(cat "${dir}/fake.pid" 2>/dev/null || true)"
  child_pid="$(cat "${dir}/child.pid" 2>/dev/null || true)"
  cleanup_pids="${cleanup_pids} ${vpid} ${fake_pid} ${child_pid}"
  kill -KILL -- "-${vpid}" 2>/dev/null || true
  local rc=0
  wait "${vpid}" 2>/dev/null || rc=$?
  kill -KILL -- "-${wd}" 2>/dev/null || true
  wait "${wd}" 2>/dev/null || true
  local fake_dead=1 child_dead=1 scratch_gone=1 entry
  for _ in $(seq 1 50); do
    if proc_dead "${fake_pid}"; then fake_dead=0; fi
    if proc_dead "${child_pid}"; then child_dead=0; fi
    scratch_gone=0
    for entry in "${dir}/vtmp"/* "${dir}/vtmp"/.[!.]*; do
      if [ -e "${entry}" ]; then scratch_gone=1; fi
    done
    if [ "${fake_dead}" -eq 0 ] && [ "${child_dead}" -eq 0 ] && [ "${scratch_gone}" -eq 0 ]; then break; fi
    sleep 0.1
  done
  local ok=1
  if [ "${ready}" -eq 0 ] && [ "${rc}" -eq 137 ]; then ok=0; fi
  verdict "sigkill-group: group SIGKILL exits the verifier 137" "${ok}"
  verdict "sigkill-group: fake deadcode process stops" "${fake_dead}"
  verdict "sigkill-group: grandchild process stops" "${child_dead}"
  verdict "sigkill-group: scratch directory removed" "${scratch_gone}"
  if [ "${fake_dead}" -ne 0 ] || [ "${child_dead}" -ne 0 ]; then dump_out "${dir}/log"; fi
  kill -KILL "${fake_pid}" 2>/dev/null || true
  kill -KILL "${child_pid}" 2>/dev/null || true
}
run_sigkill_case

printf 'pass=%d fail=%d skip=%d\n' "${pass}" "${fail}" "${skips}"
if [ "${fail}" -ne 0 ]; then exit 1; fi
if [ $((pass + skips)) -ne "${expected_assertions}" ]; then
  printf 'not ok - assertion count %d (pass %d + skip %d), want the pinned %d\n' \
    $((pass + skips)) "${pass}" "${skips}" "${expected_assertions}" >&2
  exit 1
fi
