#!/usr/bin/env bash
# Focused contract test for scripts/dev/readiness-refit-evidence/reproduce.sh.
# Sources reproduce.sh to exercise its live resolve_readiness_weight_path
# function against specs/generated/ and legacy specs/ fixture trees, verifies
# relocated weights JSON files, and checks fail-closed EVAL_REF error handling.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_root="$(cd "${script_dir}/../.." && pwd)"
target="${repo_root}/scripts/dev/readiness-refit-evidence/reproduce.sh"

fail() {
  printf 'test-reproduce: FAIL: %s\n' "$*" >&2
  exit 1
}

bash -n "${target}" || fail "bash -n failed on ${target}"

# Source reproduce.sh directly to exercise its real weight-path resolver.
# shellcheck source=scripts/dev/readiness-refit-evidence/reproduce.sh
source "${target}"
declare -F resolve_readiness_weight_path >/dev/null \
  || fail "reproduce.sh must define resolve_readiness_weight_path"

for ver in v1 v2; do
  rel="specs/generated/live-postgres-readiness-weights.${ver}.json"
  [[ -f "${repo_root}/${rel}" ]] || fail "missing relocated weights file: ${rel}"
  python3 -c 'import json, sys; json.load(open(sys.argv[1]))' "${repo_root}/${rel}" \
    || fail "invalid JSON in ${rel}"
  got_repo="$(cd "${repo_root}" && resolve_readiness_weight_path "${ver}")"
  [[ "${got_repo}" == "${rel}" ]] || fail "repo_root resolved ${ver} to ${got_repo}, want ${rel}"
done

# Exercise resolve_readiness_weight_path against isolated new and legacy trees.
tmp="$(mktemp -d "${TMPDIR:-/tmp}/test-reproduce.XXXXXX")"
trap 'rm -rf "${tmp}"' EXIT

mkdir -p "${tmp}/new-tree/specs/generated" "${tmp}/old-tree/specs"
: > "${tmp}/new-tree/specs/generated/live-postgres-readiness-weights.v2.json"
: > "${tmp}/new-tree/specs/generated/live-postgres-readiness-weights.v1.json"
: > "${tmp}/old-tree/specs/live-postgres-readiness-weights.v2.json"
: > "${tmp}/old-tree/specs/live-postgres-readiness-weights.v1.json"

for ver in v1 v2; do
  got_new="$(cd "${tmp}/new-tree" && resolve_readiness_weight_path "${ver}")"
  want_new="specs/generated/live-postgres-readiness-weights.${ver}.json"
  [[ "${got_new}" == "${want_new}" ]] || fail "new-tree ${ver}: got ${got_new}, want ${want_new}"

  got_old="$(cd "${tmp}/old-tree" && resolve_readiness_weight_path "${ver}")"
  want_old="specs/live-postgres-readiness-weights.${ver}.json"
  [[ "${got_old}" == "${want_old}" ]] || fail "old-tree ${ver}: got ${got_old}, want ${want_old}"
done

# Verify reproduce.sh fails closed on an unresolvable EVAL_REF without leaving
# a stale worktree behind.
bash_bin="bash"
if (( BASH_VERSINFO[0] >= 4 )); then
  bash_bin="${BASH}"
elif [[ -x /opt/homebrew/bin/bash ]]; then
  bash_bin="/opt/homebrew/bin/bash"
fi
worktree_count_before="$(git -C "${repo_root}" worktree list --porcelain | rg -c '^worktree ')"
mkdir -p "${tmp}/empty-runs"
if EVAL_REF="0000000000000000000000000000000000000000" "${bash_bin}" "${target}" "${tmp}/empty-runs" >"${tmp}/out.log" 2>"${tmp}/err.log"; then
  fail "expected non-zero exit for invalid EVAL_REF"
fi
rg --quiet 'cannot (make a worktree|read main'\''s previous weights)' "${tmp}/err.log" \
  || fail "expected fail-closed worktree/history error, got: $(cat "${tmp}/err.log")"
worktree_count_after="$(git -C "${repo_root}" worktree list --porcelain | rg -c '^worktree ')"
[[ "${worktree_count_before}" == "${worktree_count_after}" ]] \
  || fail "worktree count changed (${worktree_count_before} -> ${worktree_count_after})"

printf 'test-reproduce: PASS\n'
