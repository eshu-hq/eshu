#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# verify-go-deadcode.sh -- whole-program deadcode ratchet over go/cmd/... and
# go/tools/internal/devcmd/... plus a scoped internal/testutil reachability pass
# (#12383, #12627). Runs golang.org/x/tools/cmd/deadcode against the committed
# baseline specs/baselines/go-deadcode-baseline.v1.txt and fails only on NEWLY
# unreachable functions, so audited debt cannot grow while old findings stay
# grandfathered until pruned.
#
# Two-pass reachability (#12627): under default ESHU_DEADCODE_PKGS
# ("./cmd/... ./internal/devcmd/..."), Pass 1 runs deadcode -test over that
# scope (excluding internal/testutil/ findings when Pass 2 runs) and Pass 2
# runs `deadcode -test -filter ^<mod>/internal/testutil(/|$)` over only
# internal/testutil/... and module packages that transitively depend on them
# (discovered in scripts/lib/common/deadcode-testutil.sh). Helpers called only by
# internal/** tests stay live, truly unused internal/testutil helpers are
# still caught, and peak RSS stays bounded by max(Pass 1, Pass 2).
#
# deadcode always exits 0 (findings are stdout, not failures), so this
# gate diffs normalized output: both sides are stripped of blanks,
# sorted, and compared with comm. A missing baseline fails closed (exit
# 2): without it new code cannot be told from old debt.
#
# The deadcode binary resolves as ESHU_DEADCODE_BIN, else a PATH deadcode,
# else a pinned install (golang.org/x/tools/cmd/deadcode@v0.54.0, the
# x/tools revision go/go.mod pins) through
# scripts/ci/go-install-retry.sh into a throwaway GOBIN.
#
# Test seams (scripts/tests/test-verify-go-deadcode.sh): ESHU_DEADCODE_REPO_ROOT
# is the repository root (default: this script's repository),
# ESHU_DEADCODE_MODULE_DIR the Go module to analyze (default:
# <root>/go), ESHU_DEADCODE_BASELINE the baseline file (default:
# <root>/specs/baselines/go-deadcode-baseline.v1.txt), ESHU_DEADCODE_PKGS the
# package list (default: ./cmd/... ./internal/devcmd/...), ESHU_DEADCODE_BIN
# the binary, ESHU_DEADCODE_VERSION the pin for the fallback install,
# ESHU_DEADCODE_MEMINFO the meminfo file (default /proc/meminfo),
# ESHU_DEADCODE_TIME_BIN the GNU time binary (default /usr/bin/time), and
# ESHU_DEADCODE_PROC_ROOT the proc root (default /proc) for VmHWM peaks.
# --print-current prints normalized current findings (harness seam, exit 0).
#
# Memory (#12594, #12597, #12627): the whole-tree analysis loads every
# dependency of every command with syntax. Before #12597, cmd/webhook-intake
# and cmd/workflow-coordinator pulled in the full AWS SDK v2 service tree,
# pushing max RSS to 15.6-15.9 GiB uncapped (11.5-11.9 GiB under 8GiB).
# Dropping those unused blank imports (#12597) cut Pass 1 peak RSS to ~4.2 GiB
# at GOMAXPROCS=4 under ESHU_DEADCODE_GOMEMLIMIT (default 8GiB); Pass 2 defaults
# to 6GiB (ESHU_DEADCODE_TESTUTIL_GOMEMLIMIT, ~7.0 GiB RSS measured 7119 MiB).
#
# The verifier logs "deadcode memory:" lines to stderr, so --print-current
# stdout stays findings only: a start line before deadcode runs (MemTotal,
# SwapTotal, nproc, GOMEMLIMIT), a heartbeat every
# ESHU_DEADCODE_MEMORY_INTERVAL seconds (default 5; MemAvailable, SwapFree,
# lowest MemAvailable; it stops when the verifier dies, so a runner kill
# leaves the last sample close to the kill), and a peak report after
# deadcode returns (GNU time max RSS when present, lowest MemAvailable,
# wall seconds). A GitHub ::warning:: goes to stderr, as in other repo
# scripts, when max RSS passes ESHU_DEADCODE_RSS_WARN_KIB
# (KiB, default 8388608 = 8 GiB). Memory fields come from the meminfo file
# (ESHU_DEADCODE_MEMINFO) and are n/a where it is absent (macOS).
#
# Signals (#12605): deadcode runs in the background in its own session
# (setsid where present), so SIGTERM, SIGHUP, or SIGINT to the verifier
# runs a handler instead of stranding the tree. It snapshots the tree
# peak (largest VmHWM), sends TERM to the descendants for a bounded 2 s
# while sparing a GNU time leader so time still writes its max RSS, then
# KILLs what remains (see stop_deadcode_tree). It prints one interrupted
# line (signal, max_rss with its source, last heartbeat values) and
# exits 128+signal, with no job-control noise. max_rss is GNU time's
# value, else the VmHWM snapshot, else "n/a" with a max_rss_reason.
# A SIGKILL runs no handler, so a FIFO parent-death watchdog in its
# own session KILLs the deadcode tree and removes the scratch
# directory when the verifier's write end closes without the
# clean-stop marker (see start_pdeath_watch).
#
# NOTE: scripts/lib/common/gate-fix-hint.sh does not exist on this branch, so
# the failure below emits a literal FIX: line in that helper's format;
# switch to the helper when it lands.
#
# Exit: 0 clean; 1 new unreachable functions; 2 invalid knob, deadcode
# failure, or missing tool or baseline; 128+signal on an interrupt.
set -euo pipefail
# An inherited SHELLOPTS=monitor (an interactive or job-control parent)
# would put the background deadcode in its own job group, where setsid
# forks and wait reaps the setsid parent at once: a false PASS while
# deadcode still runs. This script manages its children by pid, never
# by job, so monitor mode is always off here.
set +m

script_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
# Physical path: findings are matched against the baseline by relative
# path, and through a symlinked checkout (macOS /tmp, /var) the module
# directory differs from the recorded one, so every line reads as new.
repo_root="$(cd "${ESHU_DEADCODE_REPO_ROOT:-${script_root}}" && pwd -P)"
module_dir="${ESHU_DEADCODE_MODULE_DIR:-${repo_root}/go}"
baseline="${ESHU_DEADCODE_BASELINE:-${repo_root}/specs/baselines/go-deadcode-baseline.v1.txt}"
pkgs="${ESHU_DEADCODE_PKGS:-./cmd/... ./internal/devcmd/...}"
# Default runs split by module (devcmd moved to go/tools); overrides stay single-module.
default_scope=0; tools_pkgs="./cmd/... ./internal/devcmd/..."
if [ -z "${ESHU_DEADCODE_MODULE_DIR:-}" ] && [ -z "${ESHU_DEADCODE_PKGS:-}" ]; then default_scope=1; pkgs="./cmd/..."; fi
version="${ESHU_DEADCODE_VERSION:-v0.54.0}"

tmp_root="$(mktemp -d)"
watch_pid=""
dc_pid=""
dc_start=0
peak_rss_kib=""
peak_gomemlimit=""
active_gomemlimit=""
pdeath_pid=""
pdeath_wr=""
pdeath_dc_file="${tmp_root}/deadcode.pid"
pdeath_clean_file="${tmp_root}/pdeath.clean"
stop_memory_watch() {
  if [ -n "${watch_pid}" ]; then
    kill "${watch_pid}" 2>/dev/null || true
    wait "${watch_pid}" 2>/dev/null || true
    watch_pid=""
  fi
}
# stop_pdeath_watch marks the stop clean, closes the parent-death FIFO
# write end, and reaps the watchdog (start_pdeath_watch below). The
# marker is written before the close, so at EOF the watchdog can tell
# this stop from a SIGKILL, whose kernel close writes nothing; asking
# whether the verifier pid is alive is not enough, because a zombie
# awaiting reap still answers. Defined here, before the EXIT trap,
# because knob and baseline failures exit before the later definitions
# run and the trap must still find it.
stop_pdeath_watch() {
  if [ -n "${pdeath_pid}" ]; then
    : >"${pdeath_clean_file}" 2>/dev/null || true
  fi
  if [ -n "${pdeath_wr}" ]; then
    exec {pdeath_wr}>&-
    pdeath_wr=""
  fi
  if [ -n "${pdeath_pid}" ]; then
    wait "${pdeath_pid}" 2>/dev/null || true
    pdeath_pid=""
  fi
}
# on_exit stops the watchers and removes the scratch directory.
on_exit() {
  stop_pdeath_watch
  stop_memory_watch
  rm -rf "${tmp_root}" 2>/dev/null || true
}
trap on_exit EXIT
export TMPDIR="${TMPDIR:-$HOME/.cache/eshu-goal-tmp}"
mkdir -p "${TMPDIR}"

# Knob validation runs first, so a typo exits 2 before the baseline check and
# before any network install of deadcode. The knobs read with
# ${VAR-default} (no colon), so a set-but-empty value reaches validation
# and exits 2 instead of silently taking the default -- or, for
# GOMEMLIMIT, silently dropping the heap cap.
gomemlimit="${ESHU_DEADCODE_GOMEMLIMIT-8GiB}"
testutil_gomemlimit="${ESHU_DEADCODE_TESTUTIL_GOMEMLIMIT-${ESHU_DEADCODE_GOMEMLIMIT-6GiB}}"
mem_interval="${ESHU_DEADCODE_MEMORY_INTERVAL-5}"
rss_warn_kib="${ESHU_DEADCODE_RSS_WARN_KIB-8388608}"
meminfo_file="${ESHU_DEADCODE_MEMINFO:-/proc/meminfo}"
time_bin="${ESHU_DEADCODE_TIME_BIN:-/usr/bin/time}"
# proc_root is read by the sourced deadcode-proc helpers.
# shellcheck disable=SC2034
proc_root="${ESHU_DEADCODE_PROC_ROOT:-/proc}"
# GOMEMLIMIT must be a byte count Go accepts; "off" is rejected because the
# cap is the fix, not an option to waive.
validate_gomemlimit() {
  [[ "$2" =~ ^[0-9]+(B|KiB|MiB|GiB|TiB)?$ ]] && return 0
  printf 'verify-go-deadcode: %s must be a byte count such as 8GiB (digits with an optional B, KiB, MiB, GiB, or TiB suffix): %s\n' "$1" "$2" >&2
  exit 2
}
validate_gomemlimit ESHU_DEADCODE_GOMEMLIMIT "${gomemlimit}"
validate_gomemlimit ESHU_DEADCODE_TESTUTIL_GOMEMLIMIT "${testutil_gomemlimit}"
# Both numeric knobs share one rule: a positive integer, no leading zero
# (shell arithmetic would read it as octal), at most 9 digits (arithmetic
# cannot overflow).
knob_is_positive() {
  case "$1" in
    '' | 0* | *[!0-9]* | ??????????*) return 1 ;;
    *) return 0 ;;
  esac
}
if ! knob_is_positive "${rss_warn_kib}"; then
  printf 'verify-go-deadcode: ESHU_DEADCODE_RSS_WARN_KIB must be a positive integer of at most 9 digits, no leading zero (KiB): %s\n' "${rss_warn_kib}" >&2
  exit 2
fi
if ! knob_is_positive "${mem_interval}"; then
  printf 'verify-go-deadcode: ESHU_DEADCODE_MEMORY_INTERVAL must be a positive integer of at most 9 digits, no leading zero (seconds): %s\n' "${mem_interval}" >&2
  exit 2
fi

if [ ! -f "${baseline}" ]; then
  printf 'verify-go-deadcode: baseline not found: %s\n' "${baseline}" >&2
  printf 'FIX: restore %s or pass ESHU_DEADCODE_BASELINE pointing at it\n' "${baseline}" >&2
  exit 2
fi

bin="${ESHU_DEADCODE_BIN:-}"
if [ -z "${bin}" ]; then
  bin="$(command -v deadcode || true)"
fi
if [ -z "${bin}" ] || [ ! -x "${bin}" ]; then
  install_bin="${tmp_root}/bin"
  mkdir -p "${install_bin}"
  GOBIN="${install_bin}" bash "${repo_root}/scripts/ci/go-install-retry.sh" \
    "golang.org/x/tools/cmd/deadcode@${version}" >&2
  bin="${install_bin}/deadcode"
fi
if [ ! -x "${bin}" ]; then
  printf 'verify-go-deadcode: deadcode binary not usable: %s\n' "${bin}" >&2
  printf 'FIX: install golang.org/x/tools/cmd/deadcode@%s or set ESHU_DEADCODE_BIN\n' "${version}" >&2
  exit 2
fi

current="${tmp_root}/current.txt"
raw_file="${tmp_root}/raw.txt"
mem_min_file="${tmp_root}/min-mem-available.txt"
mem_last_file="${tmp_root}/last-heartbeat.txt"
procs_file="${tmp_root}/procs.txt"
time_file="${tmp_root}/gnu-time.txt"

# meminfo_mib prints one meminfo field in MiB, or nothing where the file
# is absent (macOS, or a missing ESHU_DEADCODE_MEMINFO seam path).
meminfo_mib() {
  awk -v field="$1:" '$1 == field { printf "%d", $2 / 1024 }' "${meminfo_file}" 2>/dev/null || true
}

# mem_available_mib prints MemAvailable; empty turns the watcher off.
mem_available_mib() {
  meminfo_mib MemAvailable
}

# mib_or_na prints "<n>MiB", or n/a for an empty value.
mib_or_na() {
  if [ -n "$1" ]; then printf '%sMiB' "$1"; else printf 'n/a'; fi
}

# log_start records the host facts a kill post-mortem needs before deadcode
# runs: total memory, swap (a runner without swap is killed sooner), CPU
# count, and the heap cap deadcode receives.
log_start() {
  local cpus
  cpus="$(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null || true)"
  printf 'verify-go-deadcode: deadcode memory: start mem_total=%s swap_total=%s nproc=%s gomemlimit=%s\n' \
    "$(mib_or_na "$(meminfo_mib MemTotal)")" \
    "$(mib_or_na "$(meminfo_mib SwapTotal)")" \
    "${cpus:-n/a}" "${gomemlimit}" >&2
}

# watch_memory <parent-pid> polls MemAvailable once a second, records the
# lowest value, and logs a heartbeat every mem_interval seconds. The
# heartbeat is the attribution trail when the runner kills the job before the
# final report. It exits once the parent is gone: a SIGKILL skips the
# verifier's traps, and an orphaned watcher would keep printing.
watch_memory() {
  local parent="$1" cur swap min tick=0
  min="$(mem_available_mib)"
  [ -n "${min}" ] || return 0
  while :; do
    kill -0 "${parent}" 2>/dev/null || exit 0
    cur="$(mem_available_mib)"
    if [ -n "${cur}" ] && [ "${cur}" -lt "${min}" ]; then min="${cur}"; fi
    printf '%s' "${min}" >"${mem_min_file}.tmp" && mv -f "${mem_min_file}.tmp" "${mem_min_file}"
    swap="$(meminfo_mib SwapFree)"
    printf '%s %s %s' "${cur:-0}" "${swap:-0}" "${min}" >"${mem_last_file}.tmp" && mv -f "${mem_last_file}.tmp" "${mem_last_file}"
    tick=$((tick + 1))
    if [ "${tick}" -ge "${mem_interval}" ]; then
      tick=0
      printf 'verify-go-deadcode: deadcode memory: MemAvailable=%sMiB SwapFree=%sMiB min=%sMiB\n' \
        "${cur:-0}" "${swap:-0}" "${min}" >&2
    fi
    sleep 1
  done
}

# GNU time (-f %M is max resident KiB) is optional: a runner image without
# it still gets the MemAvailable trail. The probe also rejects a seam
# binary that does not speak the GNU -f/-o form.
time_cmd=()
if [ -x "${time_bin}" ] && "${time_bin}" -f '%M' -o /dev/null true 2>/dev/null; then
  time_cmd=("${time_bin}" -f '%M' -o "${time_file}")
fi

# gnu_time_rss_kib prints the GNU time max RSS in KiB, or nothing.
gnu_time_rss_kib() {
  local last=""
  if [ -s "${time_file}" ]; then last="$(tail -n 1 "${time_file}")"; fi
  case "${last}" in
    '' | *[!0-9]*) ;;
    *) printf '%s' "${last}" ;;
  esac
}

# report_memory logs the peak figures once deadcode returns (any exit
# code): GNU time max RSS, the lowest MemAvailable the watcher recorded,
# total memory, and wall seconds. It raises a GitHub warning when max RSS
# passes the threshold, so growth toward the runner limit is visible
# while runs pass.
report_memory() {
  local rss="n/a" rss_kib="" min
  rss_kib="$(max_kib "${peak_rss_kib}" "$(gnu_time_rss_kib)")"
  if [ -n "${rss_kib}" ]; then rss="$((rss_kib / 1024))MiB"; fi
  min="n/a"
  if [ -s "${mem_min_file}" ]; then min="$(cat "${mem_min_file}")MiB"; fi
  printf 'verify-go-deadcode: deadcode memory: peak max_rss=%s min_mem_available=%s mem_total=%s wall=%ss gomemlimit=%s\n' \
    "${rss}" "${min}" "$(mib_or_na "$(meminfo_mib MemTotal)")" "$((SECONDS - dc_start))" "${peak_gomemlimit:-${gomemlimit}}" >&2
  if [ -n "${rss_kib}" ] && [ "${rss_kib}" -gt "${rss_warn_kib}" ]; then
    printf '::warning title=deadcode memory above expected::deadcode max_rss=%s is over the %sMiB warning threshold (ESHU_DEADCODE_RSS_WARN_KIB); about 4.2 GiB (cmd) / 7.0 GiB (testutil) is expected at GOMAXPROCS=4. Check for a new heavy import under go/cmd or internal/testutil. See eshu-hq/eshu#12597.\n' \
      "${rss}" "$((rss_warn_kib / 1024))" >&2
  fi
}

# Process-tree and internal/testutil helpers live in sourced libs so this
# file stays under the 500-line cap.
# shellcheck source=scripts/lib/common/deadcode-proc.sh
source "${script_root}/scripts/lib/common/deadcode-proc.sh"
# shellcheck source=scripts/lib/common/deadcode-testutil.sh
source "${script_root}/scripts/lib/common/deadcode-testutil.sh"

# Parent-death watchdog (#12605): setsid puts deadcode in its own
# process group, so a SIGKILL aimed at the verifier's group cannot
# reach it and no trap runs. The watchdog sits in a third session
# reading a FIFO whose only write end the verifier holds (deadcode's
# subshell closes its copy before exec). Kernel closes that fd on any
# verifier death, so FIFO EOF is instant, with no polling: unless
# stop_pdeath_watch marked the stop clean, the watchdog KILLs the
# deadcode tree and removes the scratch directory a SIGKILL strands.
# On a clean stop it just exits and is reaped. Every FIFO end opens
# here before the watchdog spawns (a read-write end first, which
# never blocks), and its read end passes as the watchdog's stdin with
# the write end closed in the child, so neither side can block on
# open even if setsid fails or a kill lands during startup.
start_pdeath_watch() {
  command -v setsid >/dev/null 2>&1 || return 0
  command -v mkfifo >/dev/null 2>&1 || return 0
  local fifo="${tmp_root}/pdeath.fifo" mine rw="" rd=""
  mkfifo "${fifo}" 2>/dev/null || return 0
  snapshot_procs
  mine="$(pgrp_of "$$")"
  exec {rw}<>"${fifo}" || return 0
  exec {rd}<"${fifo}" || return 0
  exec {pdeath_wr}>"${fifo}" || return 0
  exec {rw}>&-
  # Single quotes are deliberate: the watchdog expands its own $1..$4.
  # kill -- "-<pid>" names only the group whose leader is that pid, so
  # before setsid runs it finds nothing and the plain kill ends just
  # the child; the verifier's own group is never in reach either way.
  # shellcheck disable=SC2016
  setsid bash -c '
    clean="$1" dcfile="$2" tmpdir="$3" mine="$4"
    while IFS= read -r _; do :; done
    [ -e "${clean}" ] && exit 0
    dcp="$(cat "${dcfile}" 2>/dev/null || true)"
    case "${dcp}" in "" | *[!0-9]*) dcp="" ;; esac
    if [ -n "${dcp}" ] && [ -n "${mine}" ] && [ "${dcp}" != "${mine}" ] && [ "${dcp}" != "$$" ]; then
      kill -KILL -- "-${dcp}" 2>/dev/null || kill -KILL "${dcp}" 2>/dev/null || true
    fi
    rm -rf "${tmpdir}"
  ' deadcode-pdeath "${pdeath_clean_file}" "${pdeath_dc_file}" "${tmp_root}" "${mine}" \
    <&"${rd}" {pdeath_wr}>&- >/dev/null 2>&1 &
  pdeath_pid=$!
  exec {rd}<&-
}

# on_signal <name> <number>: stop the tree, report, exit 128+signal.
on_signal() {
  local sig_name="$1" sig_num="$2" vmhwm="" rss_kib="" rss="n/a"
  local source="none" reason="" cur="" swap="" min=""
  trap '' TERM HUP INT
  if [ -n "${dc_pid}" ]; then
    vmhwm="$(tree_vmhwm_kib "${dc_pid}" || true)"
    stop_deadcode_tree "${dc_pid}"
    dc_pid=""
  else
    # The signal landed between the background launch and dc_pid=$!:
    # find the just-started child among this shell's direct children
    # (sparing the two watchers) and stop its tree the same way.
    local kids child
    snapshot_procs
    kids="$(awk -v p="$$" '$2 == p { printf "%s ", $1 }' "${procs_file}")"
    # shellcheck disable=SC2086
    for child in ${kids}; do
      case " ${watch_pid} ${pdeath_pid} " in *" ${child} "*) continue ;; esac
      vmhwm="$(tree_vmhwm_kib "${child}" || true)"
      stop_deadcode_tree "${child}"
    done
  fi
  stop_memory_watch
  if [ -s "${mem_last_file}" ]; then read -r cur swap min <"${mem_last_file}" || true; fi
  if [ -z "${cur}" ]; then
    cur="$(mem_available_mib)"
    swap="$(meminfo_mib SwapFree)"
    if [ -s "${mem_min_file}" ]; then min="$(cat "${mem_min_file}")"; else min="${cur}"; fi
  fi
  rss_kib="$(max_kib "${peak_rss_kib}" "$(gnu_time_rss_kib)")"
  if [ -n "${rss_kib}" ]; then
    rss="$((rss_kib / 1024))MiB"
    source="gnu-time"
  elif [ -n "${vmhwm}" ]; then
    rss="$((vmhwm / 1024))MiB"
    source="vm-hwm"
  else
    reason=" max_rss_reason=gnu-time-empty-and-vm-hwm-unavailable"
  fi
  printf 'verify-go-deadcode: deadcode memory: interrupted signal=SIG%s max_rss=%s max_rss_source=%s%s mem_available=%s swap_free=%s min_mem_available=%s mem_total=%s wall=%ss gomemlimit=%s\n' \
    "${sig_name}" "${rss}" "${source}" "${reason}" \
    "$(mib_or_na "${cur}")" "$(mib_or_na "${swap}")" "$(mib_or_na "${min}")" \
    "$(mib_or_na "$(meminfo_mib MemTotal)")" "$((SECONDS - dc_start))" "${active_gomemlimit:-${gomemlimit}}" >&2
  exit $((128 + sig_num))
}

# run_deadcode replaces this background subshell with the deadcode
# command, in its own session (setsid) so reparented members stay
# reachable by group. The module directory is the working directory,
# so findings print module-relative, as the baseline stores them. The
# exec keeps the pid: dc_pid is the GNU time leader, or deadcode
# itself where time is absent. The sort runs after deadcode returns.
run_deadcode() {
  local pass_gomemlimit="$1" cmd=()
  shift
  # The watchdog needs this pid from the first moment it exists: the
  # exec below keeps it, so BASHPID is the pid the parent records.
  printf '%s' "${BASHPID}" >"${pdeath_dc_file}"
  cd "${module_dir}" || exit 2
  cmd+=(env "GOMEMLIMIT=${pass_gomemlimit}")
  if [ "${#time_cmd[@]}" -gt 0 ]; then cmd+=("${time_cmd[@]}"); fi
  cmd+=("${bin}" -test "$@")
  # The watchdog FIFO write end must stay verifier-only, or EOF would
  # wait for this tree too and never fire on a verifier SIGKILL.
  if [ -n "${pdeath_wr}" ]; then exec {pdeath_wr}>&-; fi
  if command -v setsid >/dev/null 2>&1; then
    exec setsid "${cmd[@]}"
  else
    exec "${cmd[@]}"
  fi
}

log_start
watch_parent=$$
watch_memory "${watch_parent}" >/dev/null &
watch_pid=$!
start_pdeath_watch

trap 'on_signal TERM 15' TERM
trap 'on_signal HUP 1' HUP
trap 'on_signal INT 2' INT
dc_rc=0
dc_start="${SECONDS}"
active_gomemlimit="${gomemlimit}"
# pkgs is an intentional word-split list.
# shellcheck disable=SC2086
run_deadcode "${gomemlimit}" ${pkgs} >"${raw_file}" 2>"${tmp_root}/stderr.txt" &
dc_pid=$!
wait "${dc_pid}" || dc_rc=$?
dc_pid=""
p1_rss_kib="$(gnu_time_rss_kib)"
record_peak "${p1_rss_kib}" "${gomemlimit}"
if [ "${dc_rc}" -ne 0 ]; then
  trap - TERM HUP INT
  stop_pdeath_watch
  stop_memory_watch
  report_memory
  printf 'verify-go-deadcode: deadcode failed over %s %s\n' "${module_dir}" "${pkgs}" >&2
  sed 's/^/    | /' "${tmp_root}/stderr.txt" >&2
  exit 2
fi
tu_ran=0
if testutil_pass_enabled "${pkgs}" "${module_dir}"; then
  run_testutil_pass "${p1_rss_kib}" "$((SECONDS - dc_start))"
fi
tools_ran=0
if [ "${default_scope}" -eq 1 ] && [ -f "${repo_root}/go/tools/go.mod" ]; then run_tools_module_pass; fi
trap - TERM HUP INT
stop_pdeath_watch
stop_memory_watch
report_memory
assemble_current_findings

if [ "${1:-}" = "--print-current" ]; then
  cat "${current}"
  exit 0
fi

known="${tmp_root}/known.txt"
# sed (not rg -v): filtering everything out must still exit 0, or
# pipefail plus set -e would kill the gate on an empty baseline.
sed -e '/^[[:space:]]*#/d' -e '/^[[:space:]]*$/d' "${baseline}" | LC_ALL=C sort -u >"${known}"
new="${tmp_root}/new.txt"
comm -23 "${current}" "${known}" >"${new}" || true

if [ -s "${new}" ]; then
  count="$(wc -l <"${new}" | tr -d ' ')"
  printf 'verify-go-deadcode: FAIL: %s newly unreachable function(s):\n' "${count}" >&2
  sed 's/^/    | /' "${new}" >&2
  printf 'FIX: prune the function(s) above, or accept them deliberately and re-baseline after review\n' >&2
  exit 1
fi
printf 'verify-go-deadcode: PASS (no new unreachable functions)\n'
