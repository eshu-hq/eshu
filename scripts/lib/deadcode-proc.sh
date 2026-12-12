#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# deadcode-proc.sh -- process-tree helpers for scripts/verify-go-deadcode.sh
# (#12605). Sourced, never executed. Lives here rather than inline to keep
# the verifier under the repo's 500-line file cap. Callers supply
# procs_file (snapshot scratch), proc_root (default /proc), and time_cmd
# (the GNU time prefix array, possibly empty) before the first call;
# resolution happens at call time, so source order does not matter.
#
# The snapshot is the one source every helper reads: one "pid ppid pgrp
# state" line per process, from proc stat files where proc exists, else
# ps. Nothing here searches the process list by name and nothing spawns
# a helper per process on the hot path: the snapshot reads each stat
# file with the read builtin, because a forked reader per process made
# one snapshot cost most of a second on a busy host, and the signal
# handler takes several snapshots inside a runner's short kill window.

# procs_file, proc_root, and time_cmd are caller-supplied (see above).
# shellcheck disable=SC2154
# snapshot_procs writes "pid ppid pgrp state" lines from proc, else ps.
snapshot_procs() {
  local st content rest state ppid pgrp _
  : >"${procs_file}"
  if [ -d "${proc_root}" ]; then
    for st in "${proc_root}"/[0-9]*/stat; do
      [ -r "${st}" ] || continue
      content=""
      IFS= read -r -d '' content 2>/dev/null <"${st}" || true
      [ -n "${content}" ] || continue
      rest="${content##*) }"
      read -r state ppid pgrp _ <<<"${rest}"
      printf '%s %s %s %s\n' "${content%% *}" "${ppid}" "${pgrp}" "${state}" >>"${procs_file}"
    done
  elif command -v ps >/dev/null 2>&1; then
    ps -Ao pid=,ppid=,pgid=,stat= 2>/dev/null >"${procs_file}" || true
  fi
}

# descendants_of <pid> prints every descendant pid, breadth first.
descendants_of() {
  # shellcheck disable=SC2086
  snapshot_procs
  local frontier="$1" found="" next="" pid child kids
  while [ -n "${frontier}" ]; do
    next=""
    for pid in ${frontier}; do
      kids="$(awk -v p="${pid}" '$2 == p { printf "%s ", $1 }' "${procs_file}")"
      for child in ${kids}; do
        found="${found} ${child}"
        next="${next} ${child}"
      done
    done
    frontier="${next}"
  done
  printf '%s' "${found}"
}

# pid_running <pid>: true when the pid exists and is not a zombie.
pid_running() {
  local content rest state
  [ -n "$1" ] || return 1
  if [ -r "${proc_root}/$1/stat" ]; then
    content=""
    IFS= read -r -d '' content 2>/dev/null <"${proc_root}/$1/stat" || true
    [ -n "${content}" ] || return 1
    rest="${content##*) }"
    if [ "${rest%% *}" != "Z" ]; then return 0; else return 1; fi
  fi
  kill -0 "$1" 2>/dev/null || return 1
  if command -v ps >/dev/null 2>&1; then
    state="$(ps -o stat= -p "$1" 2>/dev/null || true)"
    case "${state}" in *Z*) return 1 ;; esac
  fi
  return 0
}

# wait_pid_gone <pid> <tenths>: true when the pid stops within the bound.
wait_pid_gone() {
  local n=0
  while [ "${n}" -lt "$2" ]; do
    pid_running "$1" || return 0
    sleep 0.1
    n=$((n + 1))
  done
  pid_running "$1" && return 1
  return 0
}

# pgrp_of <pid> prints the pid's process group from one proc snapshot.
pgrp_of() {
  awk -v p="$1" '$1 == p { print $3; exit }' "${procs_file}"
}

# signal_pids <signal> <pid...>: signal each pid that still exists.
signal_pids() {
  local sig="$1" p
  shift
  for p in "$@"; do
    [ -n "${p}" ] && kill -"${sig}" "${p}" 2>/dev/null || true
  done
}

# kill_stale_group <pgrp>: KILL a foreign group that still has members.
# An unreadable own group fails closed: without proof the group is
# foreign, a group signal could take out the verifier itself.
kill_stale_group() {
  local pg="$1" mine
  [ -n "${pg}" ] || return 0
  snapshot_procs
  mine="$(pgrp_of "$$")"
  [ -n "${mine}" ] && [ "${pg}" != "${mine}" ] || return 0
  if awk -v g="${pg}" '$3 == g { found = 1 } END { exit !found }' "${procs_file}"; then
    kill -KILL -- "-${pg}" 2>/dev/null || true
  fi
}

# tree_vmhwm_kib <root> prints the largest VmHWM (KiB) in the tree.
tree_vmhwm_kib() {
  # shellcheck disable=SC2086,SC2046
  local max=0 p v
  for p in "$1" $(descendants_of "$1"); do
    [ -r "${proc_root}/${p}/status" ] || continue
    v="$(awk '$1 == "VmHWM:" { print $2 }' "${proc_root}/${p}/status" 2>/dev/null || true)"
    case "${v}" in '' | *[!0-9]*) continue ;; esac
    if [ "${v}" -gt "${max}" ]; then max="${v}"; fi
  done
  if [ "${max}" -gt 0 ]; then printf '%s' "${max}"; fi
}

# signal_stage <signal> <root>: signal the descendants (and the root
# when it is deadcode, not a time leader); true when reaped in 2 s.
signal_stage() {
  local kids
  kids="$(descendants_of "$2")"
  if [ "${#time_cmd[@]}" -eq 0 ]; then kids="${kids} $2"; fi
  # shellcheck disable=SC2086
  signal_pids "$1" ${kids}
  wait_pid_gone "$2" 20 || return 1
  wait "$2" 2>/dev/null || true
}

# kill_survivors <root> <pid...>: KILL recorded descendants that still
# run, sparing the root. Recording matters without setsid: a grandchild
# that ignores TERM is reparented when its parent dies, so a fresh
# descendant walk can no longer find it and its group is the verifier's
# own, which kill_stale_group rightly refuses to signal.
kill_survivors() {
  local root="$1" p
  shift
  for p in "$@"; do
    [ "${p}" != "${root}" ] || continue
    if pid_running "${p}"; then kill -KILL "${p}" 2>/dev/null || true; fi
  done
}

# stop_deadcode_tree <root>: TERM and KILL stages, then leader TERM.
# Every exit path sweeps the descendants recorded before the first
# signal, so reparenting cannot strand a TERM-ignoring grandchild.
stop_deadcode_tree() {
  local root="$1" pg="" recorded=""
  pid_running "${root}" || {
    wait "${root}" 2>/dev/null || true
    return 0
  }
  snapshot_procs
  pg="$(pgrp_of "${root}")"
  recorded="$(descendants_of "${root}")"
  # shellcheck disable=SC2086
  if signal_stage TERM "${root}"; then
    kill_survivors "${root}" ${recorded}
    kill_stale_group "${pg}"
    return 0
  fi
  recorded="${recorded} $(descendants_of "${root}")"
  # shellcheck disable=SC2086
  if signal_stage KILL "${root}"; then
    kill_survivors "${root}" ${recorded}
    kill_stale_group "${pg}"
    return 0
  fi
  signal_pids TERM "${root}"
  wait_pid_gone "${root}" 10 || true
  # shellcheck disable=SC2086
  kill_survivors "${root}" ${recorded}
  kill_stale_group "${pg}"
  signal_pids KILL "${root}"
  wait "${root}" 2>/dev/null || true
  # shellcheck disable=SC2086
  kill_survivors "${root}" ${recorded}
  kill_stale_group "${pg}"
}
