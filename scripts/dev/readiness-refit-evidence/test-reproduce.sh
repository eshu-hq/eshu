#!/usr/bin/env bash
# Focused contract test for scripts/dev/readiness-refit-evidence/reproduce.sh.
# Verifies syntax, post-relocation specs/generated/ weight resolution with
# legacy specs/ fallback for historical EVAL_REF commits, and fail-closed
# behavior when EVAL_REF cannot be resolved.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_root="$(cd "${script_dir}/../../.." && pwd)"
target="${script_dir}/reproduce.sh"

fail() {
  printf 'test-reproduce: FAIL: %s\n' "$*" >&2
  exit 1
}

bash -n "${target}" || fail "bash -n failed on ${target}"

for ver in v1 v2; do
  rel="specs/generated/live-postgres-readiness-weights.${ver}.json"
  legacy="specs/live-postgres-readiness-weights.${ver}.json"
  [[ -f "${repo_root}/${rel}" ]] || fail "missing relocated weights file: ${rel}"
  python3 -c 'import json, sys; json.load(open(sys.argv[1]))' "${repo_root}/${rel}" \
    || fail "invalid JSON in ${rel}"
  rg --fixed-strings --quiet "${ver}=${rel}" "${target}" \
    || fail "reproduce.sh must prefer ${rel}"
  rg --fixed-strings --quiet "[[ -f \"\$${ver}\" ]] || ${ver}=${legacy}" "${target}" \
    || fail "reproduce.sh must keep fallback to ${legacy} for historical EVAL_REF"
done

# Verify weight path resolution picks specs/generated/ when present and falls
# back to legacy specs/ when evaluating a pre-relocation tree.
tmp="$(mktemp -d "${TMPDIR:-/tmp}/test-reproduce.XXXXXX")"
trap 'rm -rf "${tmp}"' EXIT

mkdir -p "${tmp}/new-tree/specs/generated" "${tmp}/old-tree/specs"
: > "${tmp}/new-tree/specs/generated/live-postgres-readiness-weights.v2.json"
: > "${tmp}/new-tree/specs/generated/live-postgres-readiness-weights.v1.json"
: > "${tmp}/old-tree/specs/live-postgres-readiness-weights.v2.json"
: > "${tmp}/old-tree/specs/live-postgres-readiness-weights.v1.json"

resolve_pair() {
  local dir="$1"
  (
    cd "${dir}"
    v2=specs/generated/live-postgres-readiness-weights.v2.json
    [[ -f "$v2" ]] || v2=specs/live-postgres-readiness-weights.v2.json
    v1=specs/generated/live-postgres-readiness-weights.v1.json
    [[ -f "$v1" ]] || v1=specs/live-postgres-readiness-weights.v1.json
    printf '%s|%s\n' "$v1" "$v2"
  )
}

got_new="$(resolve_pair "${tmp}/new-tree")"
want_new="specs/generated/live-postgres-readiness-weights.v1.json|specs/generated/live-postgres-readiness-weights.v2.json"
[[ "${got_new}" == "${want_new}" ]] || fail "new-tree resolved ${got_new}, want ${want_new}"

got_old="$(resolve_pair "${tmp}/old-tree")"
want_old="specs/live-postgres-readiness-weights.v1.json|specs/live-postgres-readiness-weights.v2.json"
[[ "${got_old}" == "${want_old}" ]] || fail "old-tree resolved ${got_old}, want ${want_old}"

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
rg --fixed-strings --quiet "cannot make a worktree" "${tmp}/err.log" \
  || fail "expected worktree error message, got: $(cat "${tmp}/err.log")"
worktree_count_after="$(git -C "${repo_root}" worktree list --porcelain | rg -c '^worktree ')"
[[ "${worktree_count_before}" == "${worktree_count_after}" ]] \
  || fail "worktree count changed (${worktree_count_before} -> ${worktree_count_after})"

printf 'test-reproduce: PASS\n'
