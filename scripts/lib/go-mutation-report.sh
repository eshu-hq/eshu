#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# go-mutation-report.sh -- verdict files, shard merge, baseline
# comparison and summary for scripts/verify-go-mutation.sh. Sourced by
# the verifier, never run alone. An unsharded run and the shard merge
# end in the same report_and_gate, so they cannot disagree.
#
# Shard result file (ESHU_MUTATION_RESULTS), appended as the run goes so
# a cancelled run keeps every finished verdict:
#   SHARD <index>/<count>
#   PLAN total=<n> dropped=<n> capped-at=<n> digest=<sha256 of the list>
#   KILLED|SURVIVED|INVALID <file:line:col:OP>
#   EMPTY <why there is nothing to mutate>   (only when total=0)
#   DONE
#
# Reads the verifier's tmp_root, baseline and max_mutants.
# shellcheck disable=SC2154

# record_line <line>: append to the result file, when one was requested.
record_line() {
  [ -n "${ESHU_MUTATION_RESULTS:-}" ] || return 0
  printf '%s\n' "$1" >>"${ESHU_MUTATION_RESULTS}"
}

# list_digest <file of addresses>: order-independent identity of a
# mutant list.
list_digest() {
  LC_ALL=C sort "$1" | sha256sum | cut -d' ' -f1
}

merge_fail() {
  gate_fail_with_fix "$1" \
    "re-run the failed or cancelled mutation shard jobs, then the merge job" || true
  exit 2
}

# merge_shards <dir>: rebuild one run from <dir>/mutation-shard-*.txt.
# Prints every recorded verdict, then fails closed unless all shards
# finished, agree on one mutant list, and cover it exactly once.
merge_shards() {
  local dir="$1" f header index i seen=" " shard_count="" plan="" this_plan digest
  local files=("$1"/mutation-shard-*.txt)
  [ -f "${files[0]}" ] || merge_fail "no shard result files in ${dir}; every verdict is NOT_CHECKED"
  : >"${tmp_root}/verdicts.txt"
  for f in "${files[@]}"; do
    rg -e '^(KILLED|SURVIVED|INVALID) ' "${f}" >>"${tmp_root}/verdicts.txt" || true
  done
  sed 's/^/VERDICT /' "${tmp_root}/verdicts.txt"

  for f in "${files[@]}"; do
    header="$(sed -n '1s/^SHARD \([1-9][0-9]*\/[1-9][0-9]*\)$/\1/p' "${f}")"
    [ -n "${header}" ] || merge_fail "malformed shard result file ${f}"
    index="${header%/*}"
    [ -n "${shard_count}" ] || shard_count="${header#*/}"
    [ "${header#*/}" = "${shard_count}" ] || merge_fail "shards disagree on the shard count"
    [ "${index}" -le "${shard_count}" ] || merge_fail "malformed shard header ${header} in ${f}"
    case "${seen}" in
      *" ${index} "*) merge_fail "duplicate shard ${header}" ;;
    esac
    seen="${seen}${index} "
    [ "$(tail -n 1 "${f}")" = "DONE" ] || merge_fail "shard ${header} did not finish"
    this_plan="$(sed -n '2s/^PLAN //p' "${f}")"
    [ -n "${this_plan}" ] || merge_fail "shard ${header} recorded no mutant list"
    [ -n "${plan}" ] || plan="${this_plan}"
    [ "${this_plan}" = "${plan}" ] || merge_fail "shards disagree on the mutant list (base or source differs)"
  done
  for ((i = 1; i <= shard_count; i++)); do
    case "${seen}" in
      *" ${i} "*) ;;
      *) merge_fail "missing shard ${i}/${shard_count}" ;;
    esac
  done

  total="$(printf '%s' "${plan}" | sed -n 's/^total=\([0-9]*\) .*/\1/p')"
  dropped="$(printf '%s' "${plan}" | sed -n 's/.* dropped=\([0-9]*\) .*/\1/p')"
  max_mutants="$(printf '%s' "${plan}" | sed -n 's/.* capped-at=\([0-9]*\) .*/\1/p')"
  digest="${plan##*digest=}"
  cut -d' ' -f2 "${tmp_root}/verdicts.txt" >"${tmp_root}/covered.txt"
  if [ "$(wc -l <"${tmp_root}/covered.txt" | tr -d ' ')" != "${total}" ] ||
    [ "$(list_digest "${tmp_root}/covered.txt")" != "${digest}" ]; then
    merge_fail "shard verdicts do not cover the mutant list exactly once"
  fi
  if [ "${total}" -eq 0 ]; then
    printf 'verify-go-mutation: PASS (%s)\n' "$(sed -n 's/^EMPTY //p' "${files[0]}")"
    return 0
  fi
  # Same order as an unsharded run: file, numeric line, numeric column.
  awk '{ print $2 ":" $1 }' "${tmp_root}/verdicts.txt" |
    LC_ALL=C sort -t: -k1,1 -k2,2n -k3,3n -k4,4 |
    awk -F: '{ print $5 " " $1 ":" $2 ":" $3 ":" $4 }' >"${tmp_root}/results.txt"
  awk '{ print $2 }' "${tmp_root}/results.txt" | cut -d: -f1 | xargs -n1 dirname |
    LC_ALL=C sort -u >"${tmp_root}/pkgs.txt"
  report_and_gate
}

# report_and_gate: compare ${tmp_root}/results.txt with the baseline,
# print the package rows and the summary, and exit 1 or 2 on failure.
report_and_gate() {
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

  # Per-package kill rate over the mutants that carry a verdict and are
  # not baselined debt: killed / (killed + survived - baselined). It is
  # reported for triage only -- the gate is the new-survivor ratchet
  # below, so no percentage can mask or invent a survivor.
  while IFS= read -r pkg; do
    [ -n "${pkg}" ] || continue
    pk="$(rg -c "^KILLED ${pkg}/[^/]+:" "${tmp_root}/results.txt" || true)"
    ps="$(rg -c "^SURVIVED ${pkg}/[^/]+:" "${tmp_root}/results.txt" || true)"
    pi="$(rg -c "^INVALID ${pkg}/[^/]+:" "${tmp_root}/results.txt" || true)"
    [ -n "${pk}" ] || pk=0
    [ -n "${ps}" ] || ps=0
    [ -n "${pi}" ] || pi=0
    pb=0
    while IFS= read -r s; do
      case "${s}" in
        "${pkg}/"*)
          rest="${s#"${pkg}"/}"
          case "${rest}" in
            */*) ;;
            *) rg -qxF -- "${s}" "${tmp_root}/known.txt" 2>/dev/null && pb=$((pb + 1)) || true ;;
          esac ;;
      esac
    done <"${tmp_root}/survivors.txt"
    denom=$((pk + ps - pb))
    if [ "${denom}" -gt 0 ]; then
      rate=$((pk * 100 / denom))
    else
      rate=100
    fi
    printf 'package %s: killed=%d survived=%d baselined=%d invalid=%d kill-rate=%d%%\n' \
      "${pkg}" "${pk}" "${ps}" "${pb}" "${pi}" "${rate}"
  done <"${tmp_root}/pkgs.txt"

  killed="$(rg -c '^KILLED' "${tmp_root}/results.txt" || true)"
  survived="$(rg -c '^SURVIVED' "${tmp_root}/results.txt" || true)"
  invalid="$(rg -c '^INVALID' "${tmp_root}/results.txt" || true)"
  [ -n "${killed}" ] || killed=0
  [ -n "${survived}" ] || survived=0
  [ -n "${invalid}" ] || invalid=0
  baselined=0
  while IFS= read -r s; do
    [ -n "${s}" ] || continue
    rg -qxF -- "${s}" "${tmp_root}/known.txt" 2>/dev/null && baselined=$((baselined + 1)) || true
  done <"${tmp_root}/survivors.txt"
  while IFS= read -r r; do
    case "${r}" in
      INVALID*) printf '%s (build failed or timed out; no kill signal)\n' "${r}" ;;
    esac
  done <"${tmp_root}/results.txt"
  printf 'MUTATION killed=%d survived=%d baselined=%d invalid=%d total=%d dropped=%d capped-at=%s\n' \
    "${killed}" "${survived}" "${baselined}" "${invalid}" "${total}" "${dropped}" "${max_mutants}"

  if [ "${invalid}" -gt 0 ]; then
    gate_fail_with_fix "${invalid} invalid mutant(s): the mutated code did not build or timed out, so the kill signal is untrusted" \
      "inspect the INVALID sites above (a type-breaking operator swap or a hanging mutant), fix the code or the tool, then re-run bash scripts/verify-go-mutation.sh" || true
    exit 2
  fi
  if [ "${new_survivors}" -gt 0 ]; then
    gate_fail_with_fix "${new_survivors} new surviving mutant(s); tests miss real logic changes" \
      "strengthen the owning package tests to kill them, or audit and append to ${baseline}" || true
    exit 1
  fi
  printf 'verify-go-mutation: PASS (%d killed, %d baselined survivors)\n' \
    "${killed}" "${baselined}"
}
