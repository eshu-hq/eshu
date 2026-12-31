#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Shard split and merge cases for scripts/tests/test-verify-go-mutation.sh
# (#12634). Sourced by that test, never run alone: it reads repo_root,
# verifier, scratch, tmp_root and counts into pass / fail. Two shards
# over the seeded module must give the same exit code and summary as one
# unsharded run, and a merge that lacks any verdict must fail closed.
# The sourcing test assigns the variables named above.
# shellcheck disable=SC2154

# mutation_run <out> [VAR=value ...]: run the verifier on the scratch
# module; returns the verifier's exit code.
mutation_run() {
  local run_out="$1"
  shift
  env ESHU_MUTATION_MODULE_DIR="${scratch}" \
    ESHU_MUTATION_TOOL_DIR="${repo_root}/tools/go-mutate" \
    ESHU_MUTATION_BASELINE="${scratch}/baseline.txt" \
    ESHU_MUTATION_MAX=50 \
    "$@" bash "${verifier}" >"${run_out}" 2>&1
}

# mutation_summary <out>: the lines a reader and the gate act on.
mutation_summary() {
  rg -e '^(NEW SURVIVOR:|package |INVALID |MUTATION |verify-go-mutation: PASS)' "$1" || true
}

shard_report() {
  local name="$1" ok="$2" log="$3"
  if [ "${ok}" -eq 1 ]; then
    printf 'ok - %s\n' "${name}"
    pass=$((pass + 1))
  else
    printf 'not ok - %s\n' "${name}" >&2
    [ -f "${log}" ] && sed 's/^/    | /' "${log}" >&2
    fail=$((fail + 1))
  fi
}

# split_and_merge <name> <files> <want-exit>: unsharded run vs 2 shards
# plus merge. Leaves the shard result files in ${shard_dir}.
split_and_merge() {
  local name="$1" files="$2" want="$3" rc_whole=0 rc_merge=0 rc ok=1 i
  shard_dir="${tmp_root}/shards-${name// /-}"
  mkdir -p "${shard_dir}"
  mutation_run "${tmp_root}/whole.txt" ESHU_MUTATION_FILES="${files}" || rc_whole=$?
  for i in 1 2; do
    rc=0
    mutation_run "${shard_dir}/shard-${i}.log" ESHU_MUTATION_FILES="${files}" \
      ESHU_MUTATION_SHARD="${i}/2" \
      ESHU_MUTATION_RESULTS="${shard_dir}/mutation-shard-${i}.txt" || rc=$?
    # A shard never judges: the merge owns the verdict.
    [ "${rc}" -eq 0 ] || ok=0
    if rg -q -e '^(MUTATION |NEW SURVIVOR:|verify-go-mutation: PASS)' "${shard_dir}/shard-${i}.log"; then
      ok=0
    fi
  done
  mutation_run "${tmp_root}/merge.txt" ESHU_MUTATION_MERGE_DIR="${shard_dir}" || rc_merge=$?
  [ "${rc_whole}" -eq "${want}" ] && [ "${rc_merge}" -eq "${want}" ] || ok=0
  [ -n "$(mutation_summary "${tmp_root}/whole.txt")" ] || ok=0
  if [ "$(mutation_summary "${tmp_root}/whole.txt")" != "$(mutation_summary "${tmp_root}/merge.txt")" ]; then
    ok=0
  fi
  cat "${shard_dir}"/shard-*.log "${tmp_root}/whole.txt" >"${tmp_root}/split.log" 2>/dev/null || true
  cat "${tmp_root}/merge.txt" >>"${tmp_root}/split.log"
  shard_report "two shards match unsharded: ${name} (exit ${rc_whole}/${rc_merge})" "${ok}" "${tmp_root}/split.log"
}

# merge_fails <name> <dir> <pattern>: the merge exits 2 and says why.
merge_fails() {
  local name="$1" dir="$2" pattern="$3" rc=0 ok=1
  mutation_run "${tmp_root}/merge.txt" ESHU_MUTATION_MERGE_DIR="${dir}" || rc=$?
  [ "${rc}" -eq 2 ] || ok=0
  rg -q -e "${pattern}" "${tmp_root}/merge.txt" || ok=0
  if rg -q -e '^verify-go-mutation: PASS' "${tmp_root}/merge.txt"; then ok=0; fi
  shard_report "merge fails closed: ${name} (exit ${rc})" "${ok}" "${tmp_root}/merge.txt"
}

mixed_files="internal/reducer/calc.go,internal/reducer/auth.go,internal/reducer/pcount.go,internal/reducer/nestchild/nest.go"

: >"${scratch}/baseline.txt"
split_and_merge "new survivors" "${mixed_files}" 1

# The split is an interleaved partition: no mutant twice, every n-th address.
ok=1
verdicts="$(cat "${shard_dir}"/mutation-shard-*.txt 2>/dev/null | rg '^(KILLED|SURVIVED|INVALID) ' || true)"
all_addrs="$(printf '%s\n' "${verdicts}" | awk '{print $2}' | LC_ALL=C sort)"
[ -z "$(printf '%s\n' "${all_addrs}" | uniq -d)" ] || ok=0
[ "$(printf '%s\n' "${all_addrs}" | rg -c . || true)" = "4" ] || ok=0
s1_addrs="$(rg '^(KILLED|SURVIVED|INVALID) ' "${shard_dir}/mutation-shard-1.txt" | awk '{print $2}' | LC_ALL=C sort)"
s2_addrs="$(rg '^(KILLED|SURVIVED|INVALID) ' "${shard_dir}/mutation-shard-2.txt" | awk '{print $2}' | LC_ALL=C sort)"
[ "${s1_addrs}" = "$(printf '%s\n' "${all_addrs}" | sed -n '1p;3p')" ] || ok=0
[ "${s2_addrs}" = "$(printf '%s\n' "${all_addrs}" | sed -n '2p;4p')" ] || ok=0
shard_report "shards interleave the sorted mutant list (1,3 vs 2,4)" "${ok}" "${tmp_root}/split.log"
full_dir="${shard_dir}"

mutation_run "${tmp_root}/whole.txt" ESHU_MUTATION_FILES="${mixed_files}" || true
rg -o -e "NEW SURVIVOR: [^ ]+" "${tmp_root}/whole.txt" | sed 's/^NEW SURVIVOR: //' >"${scratch}/baseline.txt" || true
split_and_merge "baselined survivors" "${mixed_files}" 0

: >"${scratch}/baseline.txt"
split_and_merge "invalid mutant" "internal/reducer/calc.go,internal/reducer/str.go" 2
split_and_merge "no in-scope lines" "internal/reducer/calc_test.go" 0
split_and_merge "fewer mutants than shards" "internal/reducer/calc.go" 0

# --- merge fails closed on anything short of full, consistent coverage --------
broken="${tmp_root}/broken"
reset_broken() {
  rm -rf "${broken}"
  mkdir -p "${broken}"
  cp "${full_dir}"/mutation-shard-*.txt "${broken}/" 2>/dev/null || true
}
mkdir -p "${tmp_root}/empty"
merge_fails "no shard results" "${tmp_root}/empty" "no shard result files"
reset_broken
rm -f "${broken}/mutation-shard-2.txt"
merge_fails "missing shard" "${broken}" "missing shard 2/2"
reset_broken
sed -i '/^DONE$/d' "${broken}/mutation-shard-2.txt" 2>/dev/null || true
merge_fails "cancelled shard" "${broken}" "shard 2/2 did not finish"
expect_in_merge() {
  local ok=1
  rg -q -e "$2" "${tmp_root}/merge.txt" || ok=0
  shard_report "$1" "${ok}" "${tmp_root}/merge.txt"
}
expect_in_merge "cancelled shard's finished verdicts still print" '^VERDICT (KILLED|SURVIVED) internal/reducer/'
reset_broken
sed -i '0,/^\(KILLED\|SURVIVED\) /{//d}' "${broken}/mutation-shard-1.txt" 2>/dev/null || true
merge_fails "dropped verdict line" "${broken}" "do not cover the mutant list"
reset_broken
dup_addr="$(rg '^(KILLED|SURVIVED|INVALID) ' "${broken}/mutation-shard-2.txt" | head -n 1 | awk '{print $2}')"
awk -v repl="${dup_addr}" '
  !done && /^(KILLED|SURVIVED|INVALID) / { print $1 " " repl; done = 1; next }
  { print }
' "${broken}/mutation-shard-1.txt" >"${broken}/mutation-shard-1.tmp" && mv "${broken}/mutation-shard-1.tmp" "${broken}/mutation-shard-1.txt"
merge_fails "swapped verdict address (same count, digest mismatch)" "${broken}" "do not cover the mutant list"
reset_broken
sed -i 's/^\(PLAN .* digest=\).*/\1deadbeef/' "${broken}/mutation-shard-2.txt" 2>/dev/null || true
merge_fails "shards disagree on the mutant list" "${broken}" "shards disagree"
reset_broken
cp "${broken}/mutation-shard-1.txt" "${broken}/mutation-shard-9.txt" 2>/dev/null || true
merge_fails "duplicate shard" "${broken}" "duplicate shard 1/2"
reset_broken
sed '1s|^SHARD 1/2$|SHARD 3/2|' "${broken}/mutation-shard-1.txt" | rg -v '^(KILLED|SURVIVED|INVALID) ' >"${broken}/mutation-shard-9.txt"
merge_fails "out-of-range shard index" "${broken}" "malformed shard header 3/2"
rm -rf "${broken}"
mkdir -p "${broken}"
printf 'SHARD 0/0\nPLAN total=0 dropped=0 capped-at=40 digest=e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855\nEMPTY no in-scope lines\nDONE\n' >"${broken}/mutation-shard-0.txt"
merge_fails "zero-count shard header" "${broken}" "malformed shard result file"

# --- bad shard settings fail closed -------------------------------------------
shard_rejects() {
  local name="$1" pattern="$2" rc=0 ok=1
  shift 2
  mutation_run "${tmp_root}/bad.txt" ESHU_MUTATION_FILES="internal/reducer/calc.go" "$@" || rc=$?
  [ "${rc}" -eq 2 ] || ok=0
  rg -q -e "${pattern}" "${tmp_root}/bad.txt" || ok=0
  shard_report "rejects ${name} (exit ${rc})" "${ok}" "${tmp_root}/bad.txt"
}
for spec in 0/2 3/2 1 a/b 1/0; do
  shard_rejects "shard spec ${spec}" "invalid ESHU_MUTATION_SHARD" \
    ESHU_MUTATION_SHARD="${spec}" ESHU_MUTATION_RESULTS="${tmp_root}/r.txt"
done
shard_rejects "a shard with no results file" "ESHU_MUTATION_RESULTS" ESHU_MUTATION_SHARD="1/2"
