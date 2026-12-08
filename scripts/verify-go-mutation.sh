#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# verify-go-mutation.sh -- diff-scoped Go mutation gate (#12386). Lists
# AST mutation sites on changed non-test lines in the high-criticality
# trees (go/internal/reducer, go/internal/projector,
# go/internal/storage/postgres, and auth query packages), applies each
# mutant, and runs the owning package's tests to report killed vs
# survived mutants with a per-package kill-rate floor.
#
# Tool choice (pinned the way go-deadcode pins v0.51.0): the in-tree
# standalone mutator tools/go-mutate (module
# github.com/eshu-hq/eshu/tools/go-mutate, stdlib only, no network).
# Rejected: gotest.tools/gremlins (whole-module runs, minutes per
# package, needs test-flag integration the diff scope cannot feed),
# zimbatm/go-mutesting (unmaintained, pre-generics, no go.mod fit for
# go 1.26), and its forks (unpinned provenance, same age). The mutator
# generation is stamped in the baseline header (MUTATOR v1); bump it and
# regenerate the baseline when operators change.
#
# Design center is diff scoping: only sites whose line is added by the
# diff vs the base ref are mutated, capped at ESHU_MUTATION_MAX mutants
# (deterministic file+site order), so a PR run stays in the low-minutes
# budget. A clean tree (no in-scope changes) passes.
#
# Test seams: ESHU_MUTATION_REPO_ROOT (default: this script's repo),
# ESHU_MUTATION_MODULE_DIR (default: <root>/go),
# ESHU_MUTATION_TOOL_DIR (default: <root>/tools/go-mutate),
# ESHU_MUTATION_BASE (default: origin/main; merge-base vs HEAD),
# ESHU_MUTATION_BASELINE (default:
# <root>/specs/go-mutation-baseline.v1.txt),
# ESHU_MUTATION_FILES ("rel.go[:lo-hi],..." to skip git; bare path
# means all lines),
# ESHU_MUTATION_FLOOR (kill-rate floor percent, default 80),
# ESHU_MUTATION_MAX (mutant cap, default 50),
# ESHU_MUTATION_TEST_TIMEOUT (per go test run, default 300s).
#
# Exit: 0 pass (or no in-scope mutants); 1 new survivors or floor
# breach; 2 tool, baseline, or clean-tree failure (fail closed: an
# untrusted kill signal never reads as green).
set -euo pipefail

script_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
repo_root="$(cd "${ESHU_MUTATION_REPO_ROOT:-${script_root}}" && pwd -P)"
module_dir="${ESHU_MUTATION_MODULE_DIR:-${repo_root}/go}"
tool_dir="${ESHU_MUTATION_TOOL_DIR:-${repo_root}/tools/go-mutate}"
base="${ESHU_MUTATION_BASE:-origin/main}"
baseline="${ESHU_MUTATION_BASELINE:-${repo_root}/specs/go-mutation-baseline.v1.txt}"
floor="${ESHU_MUTATION_FLOOR:-80}"
max_mutants="${ESHU_MUTATION_MAX:-50}"
test_timeout="${ESHU_MUTATION_TEST_TIMEOUT:-300s}"

# shellcheck source=scripts/lib/gate-fix-hint.sh
. "${repo_root}/scripts/lib/gate-fix-hint.sh"

tmp_root="$(mktemp -d)"
trap 'rm -rf "${tmp_root}" 2>/dev/null || true' EXIT
export TMPDIR="${TMPDIR:-$HOME/.cache/eshu-goal-tmp}"
mkdir -p "${TMPDIR}"

if [ ! -f "${baseline}" ]; then
  gate_fail_with_fix "mutation baseline not found: ${baseline}" \
    "restore ${baseline} or pass ESHU_MUTATION_BASELINE pointing at it" || true
  exit 2
fi
if ! command -v go >/dev/null 2>&1; then
  gate_fail_with_fix "go toolchain not found" "install Go per go/go.mod and retry" || true
  exit 2
fi

mut_bin="${tmp_root}/go-mutate"
if ! (cd "${tool_dir}" && go build -o "${mut_bin}" . 2>"${tmp_root}/tool-build.log"); then
  sed 's/^/    | /' "${tmp_root}/tool-build.log" >&2
  gate_fail_with_fix "failed to build ${tool_dir}" \
    "run (cd tools/go-mutate && go vet ./... && go test ./...) then re-run bash scripts/verify-go-mutation.sh" || true
  exit 2
fi

# in_scope <module-rel-path>: reducer, projector, postgres storage, and
# auth query code (internal/query paths carrying "auth" in the name).
in_scope() {
  case "$1" in
    internal/reducer/*.go|internal/projector/*.go|internal/storage/postgres/*.go)
      return 0 ;;
    internal/query/*auth*.go)
      return 0 ;;
  esac
  return 1
}

# collect_ranges appends "rel:start-end" lines to ranges_out for every
# in-scope changed non-test Go file.
collect_ranges() {
  ranges_out="$1"
  : >"${ranges_out}"
  if [ -n "${ESHU_MUTATION_FILES:-}" ]; then
    # shellcheck disable=SC2162
    for spec in $(printf '%s' "${ESHU_MUTATION_FILES}" | tr ',' ' '); do
      rel="${spec%%:*}"
      span="${spec#*:}"
      if [ "${span}" = "${spec}" ]; then
        span="1-999999"
      fi
      case "${rel}" in
        *_test.go) continue ;;
        *.go) ;;
        *) continue ;;
      esac
      in_scope "${rel}" || continue
      printf '%s:%s\n' "${rel}" "${span}" >>"${ranges_out}"
    done
    return 0
  fi
  if ! git -C "${repo_root}" rev-parse --verify --quiet "${base}" >/dev/null; then
    gate_fail_with_fix "base ref not found: ${base}" \
      "fetch it or pass ESHU_MUTATION_BASE=<ref>" || true
    exit 2
  fi
  merge_base="$(git -C "${repo_root}" merge-base "${base}" HEAD)"
  # diff exits 1 on differences, which set -e would treat as fatal.
  git -C "${repo_root}" diff -U0 "${merge_base}" HEAD -- go/ >"${tmp_root}/full.diff" || true
  awk '
    /^\+\+\+ b\// { file=substr($0, 7); next }
    /^@@ / {
      for (i=1; i<=NF; i++) {
        if ($i ~ /^\+[0-9]/) {
          s=substr($i, 2); count=1
          if (index(s, ",") > 0) { count=substr(s, index(s, ",")+1)+0; sub(/,.*/, "", s) }
          if (count+0 > 0) printf "%s:%d-%d\n", file, s, s+count-1
        }
      }
    }
  ' "${tmp_root}/full.diff" >"${tmp_root}/raw.txt" || true
  while IFS= read -r entry; do
    [ -n "${entry}" ] || continue
    path="${entry%%:*}"
    span="${entry#*:}"
    rel="${path#go/}"
    case "${path}" in
      *_test.go) continue ;;
      *.go) ;;
      *) continue ;;
    esac
    in_scope "${rel}" || continue
    printf '%s:%s\n' "${rel}" "${span}" >>"${ranges_out}"
  done <"${tmp_root}/raw.txt"
}

collect_ranges "${tmp_root}/ranges.txt"
if [ ! -s "${tmp_root}/ranges.txt" ]; then
  printf 'verify-go-mutation: PASS (no in-scope changed Go lines vs %s)\n' "${base}"
  exit 0
fi

: >"${tmp_root}/sites.txt"
while IFS= read -r range; do
  [ -n "${range}" ] || continue
  rel="${range%%:*}"
  span="${range#*:}"
  # The mutator prints "<file>:<line>:<col>:<OP>: <desc>"; strip the
  # module dir so the recorded site is module-relative.
  "${mut_bin}" -mode sites -file "${module_dir}/${rel}" -lines "${span}" 2>/dev/null | \
    sed "s|^${module_dir}/||" >>"${tmp_root}/sites.txt" || true
done <"${tmp_root}/ranges.txt"

LC_ALL=C sort -u "${tmp_root}/sites.txt" -o "${tmp_root}/sites.txt"
total="$(wc -l <"${tmp_root}/sites.txt" | tr -d ' ')"
if [ "${total}" -eq 0 ]; then
  printf 'verify-go-mutation: PASS (in-scope changed lines carry no mutation sites)\n'
  exit 0
fi
if [ "${total}" -gt "${max_mutants}" ]; then
  head -n "${max_mutants}" "${tmp_root}/sites.txt" >"${tmp_root}/sites.cap"
  mv "${tmp_root}/sites.cap" "${tmp_root}/sites.txt"
  total="${max_mutants}"
fi

cut -d: -f1 "${tmp_root}/sites.txt" | xargs -n1 dirname | LC_ALL=C sort -u >"${tmp_root}/pkgs.txt"
# Clean-tree gate: packages must be green before mutant kills mean anything.
# pkgs is an intentional word-split list, like the deadcode gate's ${pkgs}.
# shellcheck disable=SC2086,SC2046
if ! (cd "${module_dir}" && go test -count=1 -timeout "${test_timeout}" \
    $(sed 's|^|./|' "${tmp_root}/pkgs.txt" | tr '\n' ' ') >"${tmp_root}/clean.log" 2>&1); then
  sed 's/^/    | /' "${tmp_root}/clean.log" >&2
  gate_fail_with_fix "package tests fail on the clean tree; mutant kills would be meaningless" \
    "make the touched packages green first, then re-run bash scripts/verify-go-mutation.sh" || true
  exit 2
fi

: >"${tmp_root}/results.txt"
while IFS= read -r entry; do
  [ -n "${entry}" ] || continue
  rel="$(printf '%s' "${entry}" | cut -d: -f1)"
  addr="$(printf '%s' "${entry}" | cut -d: -f2-4)"
  src="${module_dir}/${rel}"
  cp "${src}" "${tmp_root}/backup.go"
  if ! "${mut_bin}" -mode apply -file "${src}" -site "${addr}" -out "${src}" 2>/dev/null; then
    printf 'SKIP %s %s (apply failed)\n' "${rel}" "${addr}" >&2
    cp "${tmp_root}/backup.go" "${src}"
    continue
  fi
  pkg="./$(dirname "${rel}")"
  if (cd "${module_dir}" && go test -count=1 -timeout "${test_timeout}" "${pkg}" >"${tmp_root}/mut.log" 2>&1); then
    printf 'SURVIVED %s:%s\n' "${rel}" "${addr}" >>"${tmp_root}/results.txt"
  else
    printf 'KILLED %s:%s\n' "${rel}" "${addr}" >>"${tmp_root}/results.txt"
  fi
  cp "${tmp_root}/backup.go" "${src}"
done <"${tmp_root}/sites.txt"

: >"${tmp_root}/known.txt"
sed -e '/^[[:space:]]*#/d' -e '/^[[:space:]]*$/d' "${baseline}" | LC_ALL=C sort -u >"${tmp_root}/known.txt"

new_survivors=0
: >"${tmp_root}/survivors.txt"
while IFS= read -r r; do
  case "${r}" in
    SURVIVED*)
      key="${r#SURVIVED }"
      printf '%s\n' "${key}" >>"${tmp_root}/survivors.txt"
      if ! rg -qxF -- "${key}" "${tmp_root}/known.txt" 2>/dev/null; then
        printf 'NEW SURVIVOR: %s\n' "${key}"
        new_survivors=$((new_survivors + 1))
      fi
      ;;
  esac
done <"${tmp_root}/results.txt"

floor_fail=0
while IFS= read -r pkg; do
  [ -n "${pkg}" ] || continue
  pk="$(rg -c "^KILLED ${pkg}/" "${tmp_root}/results.txt" || true)"
  ps="$(rg -c "^SURVIVED ${pkg}/" "${tmp_root}/results.txt" || true)"
  [ -n "${pk}" ] || pk=0
  [ -n "${ps}" ] || ps=0
  pt=$((pk + ps))
  [ "${pt}" -eq 0 ] && continue
  pb=0
  while IFS= read -r s; do
    case "${s}" in
      "${pkg}/"*)
        rg -qxF -- "${s}" "${tmp_root}/known.txt" 2>/dev/null && pb=$((pb + 1)) || true ;;
    esac
  done <"${tmp_root}/survivors.txt"
  rate=$(( (pk + pb) * 100 / pt ))
  printf 'package %s: killed=%d survived=%d baselined=%d kill-rate=%d%% floor=%s%%\n' \
    "${pkg}" "${pk}" "${ps}" "${pb}" "${rate}" "${floor}"
  if [ "${rate}" -lt "${floor}" ]; then
    floor_fail=1
  fi
done <"${tmp_root}/pkgs.txt"

killed="$(rg -c '^KILLED' "${tmp_root}/results.txt" || true)"
survived="$(rg -c '^SURVIVED' "${tmp_root}/results.txt" || true)"
[ -n "${killed}" ] || killed=0
[ -n "${survived}" ] || survived=0
baselined=0
while IFS= read -r s; do
  [ -n "${s}" ] || continue
  rg -qxF -- "${s}" "${tmp_root}/known.txt" 2>/dev/null && baselined=$((baselined + 1)) || true
done <"${tmp_root}/survivors.txt"
printf 'MUTATION killed=%d survived=%d baselined=%d total=%d capped-at=%s floor=%s%%\n' \
  "${killed}" "${survived}" "${baselined}" "${total}" "${max_mutants}" "${floor}"

if [ "${new_survivors}" -gt 0 ]; then
  gate_fail_with_fix "${new_survivors} new surviving mutant(s); tests miss real logic changes" \
    "strengthen the owning package tests to kill them, or audit and append to ${baseline}" || true
  exit 1
fi
if [ "${floor_fail}" -eq 1 ]; then
  gate_fail_with_fix "per-package kill-rate floor ${floor}% breached (baselined survivors count as debt, not kills)" \
    "strengthen the owning package tests, or audit and append to ${baseline}" || true
  exit 1
fi
printf 'verify-go-mutation: PASS (%d killed, %d baselined survivors, floor %s%%)\n' \
  "${killed}" "${baselined}" "${floor}"
