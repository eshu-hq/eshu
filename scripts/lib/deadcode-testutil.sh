#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# deadcode-testutil.sh -- scoped internal/testutil reachability helpers for
# scripts/verify-go-deadcode.sh (#12627). Sourced, never executed. Lives here
# rather than inline to keep the verifier under the repo's 500-line file cap.
# Callers supply tmp_root, module_dir, gomemlimit, testutil_gomemlimit,
# time_file, dc_pid, peak_rss_kib, peak_gomemlimit, active_gomemlimit, and
# tu_ran before calling run_testutil_pass.
#
# Why a second scoped pass: Pass 1 runs `deadcode -test ./cmd/... ./internal/devcmd/...`,
# whose roots are cmd/ and internal/devcmd/ mains and tests. Shared test helpers
# under internal/testutil/... that only internal/** tests call have no call path
# from those roots and would otherwise be reported as unreachable. Pass 2
# discovers only internal/testutil packages plus every module package that
# transitively depends on them (via non-test Imports, TestImports, or
# XTestImports), and runs `deadcode -test -filter ^<mod>/internal/testutil(/|$)`
# over that bounded set. Because Pass 1 and Pass 2 run sequentially and Pass 2
# skips unrelated internal packages, peak RSS stays bounded by max(Pass 1, Pass 2).

# max_kib <a> <b> prints the larger non-empty numeric KiB value, or nothing.
max_kib() {
  local a="$1" b="$2"
  case "${a}" in '' | *[!0-9]*) a="" ;; esac
  case "${b}" in '' | *[!0-9]*) b="" ;; esac
  if [ -z "${a}" ]; then
    printf '%s' "${b}"
  elif [ -z "${b}" ] || [ "${a}" -ge "${b}" ]; then
    printf '%s' "${a}"
  else
    printf '%s' "${b}"
  fi
}

# record_peak <rss_kib> <gomemlimit> raises peak_rss_kib to <rss_kib> when it
# is the larger value and records <gomemlimit> as peak_gomemlimit, so the
# overall peak report names the heap cap of the pass that produced the peak.
# shellcheck disable=SC2154,SC2034
record_peak() {
  local rss="$1"
  case "${rss}" in '' | *[!0-9]*) return 0 ;; esac
  if [ -z "${peak_rss_kib}" ] || [ "${rss}" -ge "${peak_rss_kib}" ]; then
    peak_rss_kib="${rss}"
    peak_gomemlimit="$2"
  fi
}

# testutil_pass_enabled <pkgs> <module_dir>: true when the verifier is running
# a default scope (./cmd/... on the go/ module since internal/devcmd moved
# to go/tools, or the historical ./cmd/... ./internal/devcmd/... on a
# single-module override) on a Go module that contains internal/testutil.
# Explicit ESHU_DEADCODE_PKGS overrides (such as ./... in the test harness
# or a single-command local check) run Pass 1 alone.
testutil_pass_enabled() {
  local scope_pkgs="$1" mod_dir="$2"
  { [ "${scope_pkgs}" = "./cmd/..." ] || [ "${scope_pkgs}" = "./cmd/... ./internal/devcmd/..." ]; } && [ -f "${mod_dir}/go.mod" ] && [ -d "${mod_dir}/internal/testutil" ]
}

# strip_testutil_findings <in_file> <out_file> removes findings whose module-
# relative path starts with internal/testutil/ so Pass 2 is the sole authority
# for internal/testutil/... while sibling prefixes (e.g. internal/testutil2/)
# remain owned by Pass 1.
strip_testutil_findings() {
  awk 'index($0, "internal/testutil/") != 1' "$1" >"$2"
}

# discover_testutil_scope <module_dir> <out_pkgs> <out_filter> <err_file>
# writes the sorted Pass 2 package import paths to <out_pkgs> (empty when no
# buildable packages exist under internal/testutil) and the anchored -filter
# regex to <out_filter>. Fails non-zero with diagnostics in <err_file> if
# go list fails.
discover_testutil_scope() {
  local mod_dir="$1" out_pkgs="$2" out_filter="$3" err_file="$4"
  # rc captures the awk|sort pipeline status below: callers run this under
  # `if !`, which disables set -e here, so without it the trailing rm -f
  # would mask an awk or sort failure and silently skip Pass 2.
  local mod_path mod_re rc=0 list_file="${out_pkgs}.list"
  : >"${out_pkgs}"
  : >"${out_filter}"
  : >"${err_file}"

  if ! mod_path="$(cd "${mod_dir}" && GOWORK=off go list -m 2>"${err_file}")"; then
    return 1
  fi
  mod_path="$(printf '%s\n' "${mod_path}" | head -n 1)"
  if [ -z "${mod_path}" ]; then
    printf 'empty module path from go list -m\n' >"${err_file}"
    return 1
  fi

  # Escape Go RE2 metacharacters in the module path so -filter matches only
  # <mod_path>/internal/testutil and its subpackages.
  if ! mod_re="$(printf '%s' "${mod_path}" | sed 's/[].^$*+?(){}|[\]/\\&/g' 2>"${err_file}")" || [ -z "${mod_re}" ]; then
    [ -s "${err_file}" ] || printf 'failed to escape module path for deadcode filter\n' >"${err_file}"
    return 1
  fi
  printf '^%s/internal/testutil(/|$)\n' "${mod_re}" >"${out_filter}"

  # One go list call collects direct Imports, TestImports, and XTestImports for
  # every buildable package in the module. TestImports/XTestImports never
  # propagate transitively across packages in Go (another package cannot import
  # a package's _test.go files), so a fixed-point reverse closure over non-test
  # Imports followed by a single check of TestImports/XTestImports is exact.
  local fmt
  fmt='{{.ImportPath}}	{{.Name}}	{{len .TestGoFiles}}	{{len .XTestGoFiles}}	{{range .Imports}}{{.}} {{end}}	{{range .TestImports}}{{.}} {{end}}	{{range .XTestImports}}{{.}} {{end}}'
  if ! (cd "${mod_dir}" && GOWORK=off go list -f "${fmt}" ./... >"${list_file}" 2>"${err_file}"); then
    rm -f "${list_file}"
    return 1
  fi

  awk -F'\t' -v prefix="${mod_path}/internal/testutil" '
    {
      p = $1
      pkgs[++n] = p
      is_main = ($2 == "main")
      is_root[p] = (is_main || ($3 + 0) > 0 || ($4 + 0) > 0)
      if (is_main && first_main == "") first_main = p
      if (is_root[p] && first_root == "") first_root = p
      imp[p] = $5
      timp[p] = $6 " " $7
      if (p == prefix || index(p, prefix "/") == 1) {
        reaches[p] = 1
        target_count++
      }
    }
    END {
      if (target_count == 0) exit 0
      changed = 1
      while (changed) {
        changed = 0
        for (i = 1; i <= n; i++) {
          p = pkgs[i]
          if (reaches[p]) continue
          m = split(imp[p], a, " ")
          for (j = 1; j <= m; j++) {
            if (a[j] != "" && reaches[a[j]]) {
              reaches[p] = 1
              changed = 1
              break
            }
          }
        }
      }
      has_root = 0
      for (i = 1; i <= n; i++) {
        p = pkgs[i]
        sel = reaches[p]
        if (!sel) {
          m = split(timp[p], a, " ")
          for (j = 1; j <= m; j++) {
            if (a[j] != "" && reaches[a[j]]) {
              sel = 1
              break
            }
          }
        }
        if (sel) {
          selected[++sc] = p
          if (is_root[p]) has_root = 1
        }
      }
      # If every internal/testutil package is unimported and has no _test.go,
      # include one main (or test) root so deadcode still analyzes them and
      # reports their unreachable functions instead of failing with no mains.
      if (!has_root) {
        fallback = (first_main != "" ? first_main : first_root)
        if (fallback != "") selected[++sc] = fallback
      }
      for (i = 1; i <= sc; i++) print selected[i]
    }
  ' "${list_file}" | LC_ALL=C sort -u >"${out_pkgs}" || rc=$?
  rm -f "${list_file}"
  return "${rc}"
}

# Caller-supplied state for run_testutil_pass (see file header).
# shellcheck disable=SC2154,SC2034
run_testutil_pass() {
  local p1_rss_kib="$1" p1_wall="$2"
  local tu_pkgs_file="${tmp_root}/testutil-pkgs.txt"
  local tu_filter_file="${tmp_root}/testutil-filter.txt"
  local tu_discover_err="${tmp_root}/testutil-discover.err"
  local tu_stderr="${tmp_root}/testutil-stderr.txt"
  local tu_raw="${tmp_root}/testutil-raw.txt"
  if ! discover_testutil_scope "${module_dir}" "${tu_pkgs_file}" "${tu_filter_file}" "${tu_discover_err}"; then
    trap - TERM HUP INT
    stop_pdeath_watch
    stop_memory_watch
    report_memory
    printf 'verify-go-deadcode: failed to discover internal/testutil scope in %s\n' "${module_dir}" >&2
    sed 's/^/    | /' "${tu_discover_err}" >&2
    exit 2
  fi
  [ -s "${tu_pkgs_file}" ] || return 0
  local p1_rss="n/a" p2_rss="n/a" p2_rss_kib="" tu_filter="" p tu_start tu_rc=0
  local tu_pkgs=()
  if [ -n "${p1_rss_kib}" ]; then p1_rss="$((p1_rss_kib / 1024))MiB"; fi
  printf 'verify-go-deadcode: deadcode memory: pass=cmd max_rss=%s wall=%ss gomemlimit=%s\n' \
    "${p1_rss}" "${p1_wall}" "${gomemlimit}" >&2
  tu_filter="$(cat "${tu_filter_file}")"
  while IFS= read -r p; do
    [ -n "${p}" ] && tu_pkgs+=("${p}")
  done <"${tu_pkgs_file}"
  : >"${time_file}"
  tu_start="${SECONDS}"
  active_gomemlimit="${testutil_gomemlimit}"
  run_deadcode "${testutil_gomemlimit}" -filter "${tu_filter}" "${tu_pkgs[@]}" >"${tu_raw}" 2>"${tu_stderr}" &
  dc_pid=$!
  wait "${dc_pid}" || tu_rc=$?
  dc_pid=""
  p2_rss_kib="$(gnu_time_rss_kib)"
  record_peak "${p2_rss_kib}" "${testutil_gomemlimit}"
  if [ -n "${p2_rss_kib}" ]; then p2_rss="$((p2_rss_kib / 1024))MiB"; fi
  printf 'verify-go-deadcode: deadcode memory: pass=testutil packages=%s max_rss=%s wall=%ss gomemlimit=%s\n' \
    "${#tu_pkgs[@]}" "${p2_rss}" "$((SECONDS - tu_start))" "${testutil_gomemlimit}" >&2
  if [ "${tu_rc}" -ne 0 ]; then
    trap - TERM HUP INT
    stop_pdeath_watch
    stop_memory_watch
    report_memory
    printf 'verify-go-deadcode: deadcode failed on internal/testutil pass (%s packages)\n' "${#tu_pkgs[@]}" >&2
    sed 's/^/    | /' "${tu_stderr}" >&2
    exit 2
  fi
  tu_ran=1
}

# run_tools_module_pass runs the go/tools deadcode pass (default scope
# only) and sets tools_ran=1. It runs with -filter= so unreachable
# functions in the parent go/ module (a replace-linked dependency) are
# reported too: a parent function is dead only when neither module's
# commands can reach it, so the caller intersects the two modules'
# parent findings. Output splits into ${tmp_root}/tools-raw.txt
# (go/tools-module findings, tools-relative) and
# ${tmp_root}/tools-parent-raw.txt (parent findings, go/-relative, the
# shape Pass 1 and the baseline store). Caller supplies the same state
# as run_testutil_pass plus repo_root, tools_pkgs, and run_deadcode.
# shellcheck disable=SC2154,SC2034
run_tools_module_pass() {
  module_dir="${repo_root}/go/tools"
  dc_rc=0
  : >"${time_file}"
  active_gomemlimit="${gomemlimit}"
  # tools_pkgs is an intentional word-split list.
  # shellcheck disable=SC2086
  run_deadcode "${gomemlimit}" -filter= ${tools_pkgs} >"${tmp_root}/tools-all-raw.txt" 2>"${tmp_root}/tools-stderr.txt" &
  dc_pid=$!
  wait "${dc_pid}" || dc_rc=$?
  dc_pid=""
  record_peak "$(gnu_time_rss_kib)" "${gomemlimit}"
  if [ "${dc_rc}" -ne 0 ]; then
    trap - TERM HUP INT
    stop_pdeath_watch
    stop_memory_watch
    report_memory
    printf 'verify-go-deadcode: deadcode failed over %s %s\n' "${module_dir}" "${tools_pkgs}" >&2
    sed 's/^/    | /' "${tmp_root}/tools-stderr.txt" >&2
    exit 2
  fi
  # Parent-module findings print absolute (outside the tools cwd);
  # tools-module findings print tools-relative or absolute under
  # go/tools/. Everything else (toolchain, module cache) is dropped.
  awk -v root="${repo_root}" '
    index($0, root "/go/tools/") == 1 { print substr($0, length(root "/go/tools/") + 1); next }
    index($0, root "/go/") == 1 { print "PARENT\t" substr($0, length(root "/go/") + 1); next }
    /^(cmd|internal|pkg)\// { print }
  ' "${tmp_root}/tools-all-raw.txt" >"${tmp_root}/tools-split.txt"
  awk -F '\t' '$1 != "PARENT"' "${tmp_root}/tools-split.txt" >"${tmp_root}/tools-raw.txt"
  awk -F '\t' '$1 == "PARENT" { print $2 }' "${tmp_root}/tools-split.txt" >"${tmp_root}/tools-parent-raw.txt"
  # deadcode only reports on packages loaded into the tools program,
  # so absence from tools-parent-raw proves tools-reachability only
  # for loaded parent packages. Record the loaded parent package dirs
  # (go/-relative) so the caller keeps Pass 1 findings for every
  # parent package the tools roots never load.
  # shellcheck disable=SC2086
  if ! (cd "${module_dir}" && go list -test -deps -f '{{.ImportPath}}' ${tools_pkgs}) >"${tmp_root}/tools-imports.txt" 2>"${tmp_root}/tools-golist-stderr.txt"; then
    trap - TERM HUP INT
    stop_pdeath_watch
    stop_memory_watch
    report_memory
    printf 'verify-go-deadcode: go list failed over %s %s\n' "${module_dir}" "${tools_pkgs}" >&2
    sed 's/^/    | /' "${tmp_root}/tools-golist-stderr.txt" >&2
    exit 2
  fi
  local parent_mod
  parent_mod="$(cd "${repo_root}/go" && GOWORK=off go list -m | head -n 1)"
  awk -v pfx="${parent_mod}/" 'index($0, pfx) == 1 { print substr($0, length(pfx) + 1) }' "${tmp_root}/tools-imports.txt" | LC_ALL=C sort -u >"${tmp_root}/tools-loaded-parent-dirs.txt"
  tools_ran=1
}

# assemble_current_findings merges Pass 1 (testutil-stripped when Pass 2
# ran) and Pass 2 into the parent-module current set, then, when the
# go/tools pass ran, combines both modules' views of parent packages:
# a Pass 1 finding drops only when its package is loaded by the tools
# roots and the tools pass does not report it (reachable from tools
# mains/tests), and a tools-pass parent finding joins when its
# package is never loaded by the parent roots (Pass 1 could not see
# it; internal/testutil stays Pass 2's sole authority when Pass 2
# ran). Tools-module findings union in. Writes ${current}, sorted.
# shellcheck disable=SC2154,SC2034
assemble_current_findings() {
  local parts=("${raw_file}")
  if [ "${tu_ran}" -eq 1 ]; then
    strip_testutil_findings "${raw_file}" "${tmp_root}/pass1-filtered.txt"
    parts=("${tmp_root}/pass1-filtered.txt" "${tmp_root}/testutil-raw.txt")
  fi
  cat "${parts[@]}" | LC_ALL=C sort -u >"${tmp_root}/parent-current.txt"
  if [ "${tools_ran:-0}" -eq 1 ] && [ -s "${tmp_root}/tools-loaded-parent-dirs.txt" ]; then
    # Lookup files load in BEGIN via getline, never multi-file FNR == 1
    # counting: FNR == 1 never fires on a 0-line file, so an empty
    # tools-parent-raw would misclassify every parent-current line as a
    # tools finding and silently drop all parent findings.
    awk -v f1="${tmp_root}/tools-loaded-parent-dirs.txt" -v f2="${tmp_root}/tools-parent-raw.txt" '
      BEGIN {
        while ((getline line < f1) > 0) loaded[line] = 1
        close(f1)
        while ((getline line < f2) > 0) toolsdead[line] = 1
        close(f2)
      }
      {
        path = $0
        sub(/:.*/, "", path)
        dir = path
        sub(/\/[^\/]*$/, "", dir)
        if ((dir in loaded) && !($0 in toolsdead)) next
        print
      }
    ' "${tmp_root}/parent-current.txt" >"${tmp_root}/parent-dead-both.txt"
    if ! (cd "${repo_root}/go" && go list -test -deps -f '{{.ImportPath}}' ./cmd/...) >"${tmp_root}/parent-imports.txt" 2>"${tmp_root}/parent-golist-stderr.txt"; then
      printf 'verify-go-deadcode: go list failed over %s ./cmd/...\n' "${repo_root}/go" >&2
      sed 's/^/    | /' "${tmp_root}/parent-golist-stderr.txt" >&2
      exit 2
    fi
    local parent_mod
    parent_mod="$(cd "${repo_root}/go" && GOWORK=off go list -m | head -n 1)"
    awk -v pfx="${parent_mod}/" 'index($0, pfx) == 1 { print substr($0, length(pfx) + 1) }' "${tmp_root}/parent-imports.txt" | LC_ALL=C sort -u >"${tmp_root}/parent-loaded-dirs.txt"
    awk -v tu="${tu_ran}" -v f1="${tmp_root}/parent-loaded-dirs.txt" '
      BEGIN {
        while ((getline line < f1) > 0) loaded[line] = 1
        close(f1)
      }
      {
        path = $0
        sub(/:.*/, "", path)
        dir = path
        sub(/\/[^\/]*$/, "", dir)
        if (dir in loaded) next
        if (tu == 1 && index(path, "internal/testutil/") == 1) next
        print
      }
    ' "${tmp_root}/tools-parent-raw.txt" >"${tmp_root}/tools-only-parent-dead.txt"
  else
    cp "${tmp_root}/parent-current.txt" "${tmp_root}/parent-dead-both.txt"
    : >"${tmp_root}/tools-only-parent-dead.txt"
  fi
  if [ "${tools_ran:-0}" -eq 1 ]; then
    cat "${tmp_root}/parent-dead-both.txt" "${tmp_root}/tools-only-parent-dead.txt" "${tmp_root}/tools-raw.txt" | LC_ALL=C sort -u >"${current}"
  else
    cp "${tmp_root}/parent-dead-both.txt" "${current}"
  fi
}
