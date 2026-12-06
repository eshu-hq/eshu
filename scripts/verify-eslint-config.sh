#!/usr/bin/env bash
# Wrapper around `npm run lint` that runs the production ESLint flat config
# against the configured paths, then verifies the shrink-only console ESLint
# ratchet against the git base ref when a prior baseline exists there (#3763, #12038).
#
# Used by the `lint` job in .github/workflows/frontend.yml and local gates.

set -euo pipefail

script_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
repo_root="${ESHU_ESLINT_ROOT:-${script_root}}"
cd "${repo_root}"

eslint_bin="${ESHU_ESLINT_BIN:-${script_root}/node_modules/.bin/eslint}"
if [ ! -x "${eslint_bin}" ]; then
  printf 'verify-eslint-config: eslint binary not installed at %s; run npm ci first\n' "${eslint_bin}" >&2
  exit 1
fi

commit_exists() {
  git rev-parse --verify --quiet "$1^{commit}" >/dev/null
}

maybe_fetch_base_ref() {
  local base_name="$1"
  [[ -z "${base_name}" ]] && return 0
  # Never shallow a full clone: worktrees share one .git/shallow (#8032).
  if commit_exists "origin/${base_name}" || commit_exists "${base_name}"; then
    return 0
  fi
  if [[ "$(git rev-parse --is-shallow-repository 2>/dev/null)" == "false" ]]; then
    git fetch --no-tags origin "${base_name}" >/dev/null 2>&1 || true
  else
    git fetch --no-tags --depth=50 origin "${base_name}" >/dev/null 2>&1 || true
  fi
}

base_ref_from_env() {
  if [[ -n "${ESHU_ESLINT_BASE_REF:-}" ]]; then
    printf '%s\n' "${ESHU_ESLINT_BASE_REF}"
    return 0
  fi

  if [[ "${GITHUB_EVENT_NAME:-}" == "push" ]] && [[ -z "${GITHUB_BASE_REF:-}" ]]; then
    local push_ref_name="${GITHUB_REF_NAME:-${GITHUB_REF:-}}"
    push_ref_name="${push_ref_name#refs/heads/}"
    case "${push_ref_name}" in
      main)
        printf '%s\n' "HEAD~1"
        return 0
        ;;
    esac
  fi

  if [[ -n "${GITHUB_BASE_SHA:-}" ]] && commit_exists "${GITHUB_BASE_SHA}"; then
    printf '%s\n' "${GITHUB_BASE_SHA}"
    return 0
  fi

  if [[ -n "${GITHUB_BASE_REF:-}" ]]; then
    local base_name="${GITHUB_BASE_REF#refs/heads/}"
    maybe_fetch_base_ref "${base_name}"
    if commit_exists "origin/${base_name}"; then
      printf '%s\n' "origin/${base_name}"
      return 0
    fi
    printf '%s\n' "${GITHUB_BASE_REF}"
    return 0
  fi

  printf '%s\n' "origin/main"
}

resolve_compare_ref() {
  local base_ref="$1"
  local merge_base=""

  if commit_exists "${base_ref}"; then
    if merge_base="$(git merge-base "${base_ref}" HEAD 2>/dev/null)"; then
      printf '%s\n' "${merge_base}"
      return 0
    fi
    printf '%s\n' "${base_ref}"
    return 0
  fi

  if commit_exists "HEAD~1"; then
    printf '%s\n' "HEAD~1"
    return 0
  fi

  return 1
}

printf 'verify-eslint-config: running eslint with flat config at %s/eslint.config.js\n' "${repo_root}"
"${eslint_bin}" .

printf 'verify-eslint-config: running shrink-only eslint ratchet verifier\n'
baseline_rel="specs/console-eslint-ratchet.v1.json"
ratchet_args=(
  --root "${repo_root}"
  --baseline "${repo_root}/${baseline_rel}"
)

tmp_base=""
cleanup() {
  if [[ -n "${tmp_base}" ]]; then
    rm -f "${tmp_base}"
  fi
}
trap cleanup EXIT

base_ref="$(base_ref_from_env)"
compare_ref=""
if compare_ref="$(resolve_compare_ref "${base_ref}")"; then
  if git cat-file -e "${compare_ref}:${baseline_rel}" 2>/dev/null; then
    tmp_base="$(mktemp)"
    git show "${compare_ref}:${baseline_rel}" >"${tmp_base}"
    printf 'verify-eslint-config: checking ratchet shrink-only against %s:%s\n' "${compare_ref}" "${baseline_rel}"
    ratchet_args+=(--check-shrink-against "${tmp_base}")
  else
    printf 'verify-eslint-config: %s not present on base %s; skipping --check-shrink-against\n' "${baseline_rel}" "${compare_ref}"
  fi
else
  printf 'verify-eslint-config: base ref %s unavailable; skipping --check-shrink-against\n' "${base_ref}"
fi

node "${script_root}/scripts/verify-eslint-ratchet.mjs" "${ratchet_args[@]}"
