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
# each pull in the full AWS SDK v2 service tree, so the default Go GC let the
# heap reach ~15.7 GiB resident on a 16 GB hosted runner and the runner was
# torn down mid-step. The deadcode process runs under GOMEMLIMIT
# (ESHU_DEADCODE_GOMEMLIMIT, default 8GiB) so the collector compacts to the
# live heap (~11.6 GiB peak measured) instead of the GC-percent ceiling. The
# verifier logs "deadcode memory:" lines to stderr: a MemAvailable heartbeat
# every ESHU_DEADCODE_MEMORY_INTERVAL seconds (default 15; survives a kill)
# and a final peak report (GNU time max RSS when present, lowest MemAvailable
# seen, wall seconds). Findings stay the only stdout.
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
stop_memory_watch() {
  if [ -n "${watch_pid}" ]; then
    kill "${watch_pid}" 2>/dev/null || true
    wait "${watch_pid}" 2>/dev/null || true
    watch_pid=""
  fi
}
trap 'stop_memory_watch; rm -rf "${tmp_root}" 2>/dev/null || true' EXIT
export TMPDIR="${TMPDIR:-$HOME/.cache/eshu-goal-tmp}"
mkdir -p "${TMPDIR}"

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
gomemlimit="${ESHU_DEADCODE_GOMEMLIMIT:-8GiB}"
mem_interval="${ESHU_DEADCODE_MEMORY_INTERVAL:-15}"
mem_min_file="${tmp_root}/min-mem-available.txt"
time_file="${tmp_root}/gnu-time.txt"

# mem_available_mib prints the kernel's MemAvailable in MiB, or nothing
# where /proc/meminfo is absent (macOS), which turns the watcher off.
mem_available_mib() {
  awk '/^MemAvailable:/ { printf "%d", $2 / 1024 }' /proc/meminfo 2>/dev/null || true
}

# watch_memory polls MemAvailable once a second, records the lowest value,
# and logs a heartbeat every mem_interval seconds. The heartbeat is the
# attribution trail when the runner kills the job before the final report.
watch_memory() {
  local cur min tick=0
  min="$(mem_available_mib)"
  [ -n "${min}" ] || return 0
  while :; do
    cur="$(mem_available_mib)"
    if [ -n "${cur}" ] && [ "${cur}" -lt "${min}" ]; then min="${cur}"; fi
    printf '%s' "${min}" >"${mem_min_file}"
    tick=$((tick + 1))
    if [ "${tick}" -ge "${mem_interval}" ]; then
      tick=0
      printf 'verify-go-deadcode: deadcode memory: MemAvailable=%sMiB min=%sMiB\n' "${cur}" "${min}" >&2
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

# report_memory logs the peak figures once deadcode returns.
report_memory() {
  local rss="n/a" min total
  if [ -s "${time_file}" ]; then
    rss="$(tail -n 1 "${time_file}" | awk '{ printf "%dMiB", $1 / 1024 }')"
  fi
  min="n/a"
  if [ -s "${mem_min_file}" ]; then min="$(cat "${mem_min_file}")MiB"; fi
  total="$(awk '/^MemTotal:/ { printf "%dMiB", $2 / 1024 }' /proc/meminfo 2>/dev/null || true)"
  printf 'verify-go-deadcode: deadcode memory: peak max_rss=%s min_mem_available=%s mem_total=%s wall=%ss gomemlimit=%s\n' \
    "${rss}" "${min}" "${total:-n/a}" "$((SECONDS - dc_start))" "${gomemlimit}" >&2
}

watch_memory >/dev/null &
watch_pid=$!

# The module directory is the deadcode working directory, so findings
# print module-relative (apilib/readyz.go:...), the same spelling the
# committed baseline stores. pkgs is an intentional word-split list.
dc_rc=0
dc_start="${SECONDS}"
# shellcheck disable=SC2086
(cd "${module_dir}" && GOMEMLIMIT="${gomemlimit}" ${time_cmd[@]+"${time_cmd[@]}"} "${bin}" -test ${pkgs} 2>"${tmp_root}/stderr.txt" | LC_ALL=C sort -u >"${current}") || dc_rc=$?
stop_memory_watch
report_memory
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
