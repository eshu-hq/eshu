#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# verify-go-deadcode.sh -- whole-program deadcode ratchet over go/cmd/...
# (#12383). Runs golang.org/x/tools/cmd/deadcode against the committed
# baseline specs/go-deadcode-baseline.v1.txt and fails only on NEWLY
# unreachable functions, so audited debt cannot grow while old findings
# stay grandfathered until pruned.
#
# deadcode always exits 0 (findings are stdout, not failures), so this
# gate diffs normalized output: both sides are stripped of blanks,
# sorted, and compared with comm. A missing baseline fails closed (exit
# 2): without it new code cannot be told from old debt.
#
# The deadcode binary resolves as ESHU_DEADCODE_BIN, else a PATH deadcode,
# else a pinned install (golang.org/x/tools/cmd/deadcode@v0.52.0, the
# x/tools revision go/go.mod pins) through
# scripts/ci/go-install-retry.sh into a throwaway GOBIN.
#
# Test seams (scripts/test-verify-go-deadcode.sh): ESHU_DEADCODE_REPO_ROOT
# is the repository root (default: this script's repository),
# ESHU_DEADCODE_MODULE_DIR the Go module to analyze (default:
# <root>/go), ESHU_DEADCODE_BASELINE the baseline file (default:
# <root>/specs/go-deadcode-baseline.v1.txt), ESHU_DEADCODE_PKGS the
# package list (default: ./cmd/...), ESHU_DEADCODE_BIN the binary, and
# ESHU_DEADCODE_VERSION the pin for the fallback install. --print-current
# prints the normalized current findings (harness seam, exit 0).
#
# Memory (#12594): the whole-tree analysis loads every dependency of every
# command with syntax, and cmd/webhook-intake and cmd/workflow-coordinator
# each pull in the full AWS SDK v2 service tree. Measured on a dev host, the
# default Go GC let peak resident memory (max RSS) reach 15.6 to 15.9 GiB, as
# much as a 16 GB hosted runner has, and hosted runs of this step were ended
# by a runner shutdown signal. Memory exhaustion is the likely cause but is
# not proven; the log lines below exist to settle it. The deadcode process
# runs under GOMEMLIMIT (ESHU_DEADCODE_GOMEMLIMIT, default 8GiB) so the
# collector compacts toward the live heap; peak RSS then measured about 11.5
# to 11.9 GiB. That is a smaller peak, not a large margin (#12597 tracks the
# AWS SDK closure that sets the floor).
#
# The verifier logs "deadcode memory:" lines to stderr, so --print-current
# stdout stays findings only: a start line before deadcode runs (MemTotal,
# SwapTotal, nproc, GOMEMLIMIT), a heartbeat every
# ESHU_DEADCODE_MEMORY_INTERVAL seconds (default 15; MemAvailable, SwapFree,
# lowest MemAvailable; it survives a kill and stops when the verifier dies),
# and a peak report (GNU time max RSS when present, lowest MemAvailable,
# wall seconds) that also runs when SIGTERM, SIGINT, or SIGHUP ends the
# verifier before deadcode returns (status=interrupted); the EXIT trap then
# also stops the deadcode pipeline. A GitHub ::warning::
# goes to stderr, as in other repo scripts, when max RSS passes
# ESHU_DEADCODE_RSS_WARN_KIB (KiB, default 13631488 = 13 GiB).
#
# NOTE: scripts/lib/gate-fix-hint.sh does not exist on this branch, so
# the failure below emits a literal FIX: line in that helper's format;
# switch to the helper when it lands.
#
# Exit: 0 clean; 1 new unreachable functions; 2 tool or baseline missing.
set -euo pipefail

script_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# Physical path: findings are matched against the baseline by relative
# path, and through a symlinked checkout (macOS /tmp, /var) the module
# directory differs from the recorded one, so every line reads as new
# and the gate fails without checking anything.
repo_root="$(cd "${ESHU_DEADCODE_REPO_ROOT:-${script_root}}" && pwd -P)"
module_dir="${ESHU_DEADCODE_MODULE_DIR:-${repo_root}/go}"
baseline="${ESHU_DEADCODE_BASELINE:-${repo_root}/specs/go-deadcode-baseline.v1.txt}"
pkgs="${ESHU_DEADCODE_PKGS:-./cmd/...}"
version="${ESHU_DEADCODE_VERSION:-v0.52.0}"

tmp_root="$(mktemp -d)"
watch_pid=""
dc_pid=""
dc_started=0
dc_done=0
dc_start=0
stop_memory_watch() {
  if [ -n "${watch_pid}" ]; then
    kill "${watch_pid}" 2>/dev/null || true
    wait "${watch_pid}" 2>/dev/null || true
    watch_pid=""
  fi
}
# kill_tree <pid> sends SIGTERM to a process and all of its descendants,
# children first. It finds descendants with pgrep; on an image without
# pgrep only <pid> itself (the pipeline subshell) is signalled, and the
# deadcode process can outlive the verifier.
kill_tree() {
  local child
  for child in $(pgrep -P "$1" 2>/dev/null || true); do
    kill_tree "${child}"
  done
  kill -TERM "$1" 2>/dev/null || true
}
# on_exit stops the watcher, and when the run ends before deadcode returned
# (bash runs the EXIT trap when SIGTERM, SIGINT, or SIGHUP kills it) stops
# the deadcode pipeline, so it does not outlive the verifier, and still logs
# the peak report. SIGKILL skips it.
on_exit() {
  stop_memory_watch
  if [ "${dc_started}" -eq 1 ] && [ "${dc_done}" -eq 0 ]; then
    [ -z "${dc_pid}" ] || kill_tree "${dc_pid}"
    report_memory interrupted
  fi
  rm -rf "${tmp_root}" 2>/dev/null || true
}
trap on_exit EXIT
export TMPDIR="${TMPDIR:-$HOME/.cache/eshu-goal-tmp}"
mkdir -p "${TMPDIR}"

# Knob validation runs first, so a typo exits 2 before the baseline check and
# before any network install of deadcode.
gomemlimit="${ESHU_DEADCODE_GOMEMLIMIT:-8GiB}"
mem_interval="${ESHU_DEADCODE_MEMORY_INTERVAL:-15}"
rss_warn_kib="${ESHU_DEADCODE_RSS_WARN_KIB:-13631488}"
# Both values are digits only and at most 9 digits long, so shell
# arithmetic cannot overflow; 10# reads a leading zero as decimal, not octal.
case "${rss_warn_kib}" in
  '' | *[!0-9]* | ??????????*)
    printf 'verify-go-deadcode: ESHU_DEADCODE_RSS_WARN_KIB must be an integer of at most 9 digits (KiB): %s\n' "${rss_warn_kib}" >&2
    exit 2
    ;;
esac
rss_warn_kib=$((10#${rss_warn_kib}))
case "${mem_interval}" in
  '' | *[!0-9]* | ??????????*)
    printf 'verify-go-deadcode: ESHU_DEADCODE_MEMORY_INTERVAL must be a positive integer of at most 9 digits (seconds): %s\n' "${mem_interval}" >&2
    exit 2
    ;;
esac
if [ "$((10#${mem_interval}))" -eq 0 ]; then
  printf 'verify-go-deadcode: ESHU_DEADCODE_MEMORY_INTERVAL must be a positive integer of at most 9 digits (seconds): %s\n' "${mem_interval}" >&2
  exit 2
fi
mem_interval=$((10#${mem_interval}))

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
mem_min_file="${tmp_root}/min-mem-available.txt"
time_file="${tmp_root}/gnu-time.txt"

# meminfo_mib prints one /proc/meminfo field in MiB, or nothing where the
# file is absent (macOS).
meminfo_mib() {
  awk -v field="$1:" '$1 == field { printf "%d", $2 / 1024 }' /proc/meminfo 2>/dev/null || true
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
    printf '%s' "${min}" >"${mem_min_file}"
    tick=$((tick + 1))
    if [ "${tick}" -ge "${mem_interval}" ]; then
      tick=0
      swap="$(meminfo_mib SwapFree)"
      printf 'verify-go-deadcode: deadcode memory: MemAvailable=%sMiB SwapFree=%sMiB min=%sMiB\n' \
        "${cur}" "${swap:-0}" "${min}" >&2
    fi
    sleep 1
  done
}

# GNU time (-f %M is max resident KiB) is optional: a runner image without
# it still gets the MemAvailable trail.
time_cmd=()
if [ -x /usr/bin/time ] && /usr/bin/time -f '%M' -o /dev/null true 2>/dev/null; then
  time_cmd=(/usr/bin/time -f '%M' -o "${time_file}")
fi

# report_memory <status> logs the peak figures: status=finished once deadcode
# returns (any exit code), status=interrupted when a signal ended the run
# first (GNU time has not written max RSS then, so only the MemAvailable
# trail is known). It raises a GitHub warning when max RSS passes the
# threshold, so growth toward the runner limit is visible while runs pass.
report_memory() {
  local status="$1" rss="n/a" rss_kib="" min total last
  if [ -s "${time_file}" ]; then
    last="$(tail -n 1 "${time_file}")"
    case "${last}" in
      '' | *[!0-9]*) ;;
      *)
        rss_kib="${last}"
        rss="$((rss_kib / 1024))MiB"
        ;;
    esac
  fi
  min="n/a"
  if [ -s "${mem_min_file}" ]; then min="$(cat "${mem_min_file}")MiB"; fi
  total="$(awk '/^MemTotal:/ { printf "%dMiB", $2 / 1024 }' /proc/meminfo 2>/dev/null || true)"
  printf 'verify-go-deadcode: deadcode memory: peak max_rss=%s min_mem_available=%s mem_total=%s wall=%ss gomemlimit=%s status=%s\n' \
    "${rss}" "${min}" "${total:-n/a}" "$((SECONDS - dc_start))" "${gomemlimit}" "${status}" >&2
  if [ -n "${rss_kib}" ] && [ "${rss_kib}" -gt "${rss_warn_kib}" ]; then
    printf '::warning title=deadcode memory near the runner limit::deadcode max_rss=%s is over the %sMiB warning threshold (ESHU_DEADCODE_RSS_WARN_KIB); a 16 GB hosted runner has less memory than that to spare. See eshu-hq/eshu#12597.\n' \
      "${rss}" "$((rss_warn_kib / 1024))" >&2
  fi
}

log_start
watch_parent=$$
watch_memory "${watch_parent}" >/dev/null &
watch_pid=$!

# The module directory is the deadcode working directory, so findings
# print module-relative (apilib/readyz.go:...), the same spelling the
# committed baseline stores. pkgs is an intentional word-split list. The
# pipeline runs in the background so on_exit knows its pid and can stop it
# when a signal ends the verifier first. A signal that lands between
# dc_started=1 and dc_pid=$! finds dc_pid empty: the report still runs, but
# nothing is signalled and the just-started pipeline can outlive the run.
dc_rc=0
dc_start="${SECONDS}"
dc_started=1
# shellcheck disable=SC2086
(cd "${module_dir}" && GOMEMLIMIT="${gomemlimit}" ${time_cmd[@]+"${time_cmd[@]}"} "${bin}" -test ${pkgs} 2>"${tmp_root}/stderr.txt" | LC_ALL=C sort -u >"${current}") &
dc_pid=$!
wait "${dc_pid}" || dc_rc=$?
dc_done=1
stop_memory_watch
report_memory finished
if [ "${dc_rc}" -ne 0 ]; then
  printf 'verify-go-deadcode: deadcode failed over %s %s\n' "${module_dir}" "${pkgs}" >&2
  sed 's/^/    | /' "${tmp_root}/stderr.txt" >&2
  exit 2
fi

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
