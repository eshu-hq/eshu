#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Fast changed-package Go verification hook for `stages: [pre-push]` and `make verify`.
# Closes the edited-after-last-pass gap without repeating work when `make pre-push`
# or `make verify` already passed on the exact committed git tree.
#
# Usage:
#   scripts/dev/prepush-go-test.sh               # vet + go test changed packages (uses tree stamp if clean)
#   scripts/dev/prepush-go-test.sh --with-fmt    # also run gofumpt check on changed packages (`make verify`)
#   scripts/dev/prepush-go-test.sh --stamp-only  # record clean HEAD tree stamp after an external passing run
#
# Bypass (logged, never silent): ESHU_SKIP_PREPUSH_GO_TEST=1
set -euo pipefail

with_fmt=0
stamp_only=0
for arg in "$@"; do
	case "${arg}" in
		--with-fmt) with_fmt=1 ;;
		--stamp-only) stamp_only=1 ;;
		*)
			printf 'prepush-go-test: unknown argument: %s\n' "${arg}" >&2
			exit 2
			;;
	esac
done

if [[ "${ESHU_SKIP_PREPUSH_GO_TEST:-0}" == "1" ]]; then
	printf 'prepush-go-test: bypassed via ESHU_SKIP_PREPUSH_GO_TEST=1 (CI remains authoritative).\n' >&2
	exit 0
fi

# Drop ambient git hook variables so commands resolve cleanly inside linked worktrees.
unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_COMMON_DIR GIT_OBJECT_DIRECTORY \
	GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_NAMESPACE

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_root="$(git -C "${script_dir}" rev-parse --show-toplevel 2>/dev/null || (cd "${script_dir}/../.." && pwd))"
go_dir="${repo_root}/go"
git_dir="$(git -C "${repo_root}" rev-parse --git-dir)"
case "${git_dir}" in /*) ;; *) git_dir="${repo_root}/${git_dir}" ;; esac
stamp_dir="${git_dir}/eshu-precommit-state"
stamp_file="${stamp_dir}/go-test-stamp"

base="${ESHU_PRE_PUSH_BASE:-origin/main}"
if ! git -C "${repo_root}" rev-parse --verify "${base}^{commit}" >/dev/null 2>&1; then
	printf 'prepush-go-test: base %s does not resolve to a commit; set ESHU_PRE_PUSH_BASE or fetch origin main.\n' "${base}" >&2
	exit 2
fi

base_sha="$(git -C "${repo_root}" rev-parse "${base}^{commit}")"
head_tree="$(git -C "${repo_root}" rev-parse 'HEAD^{tree}')"
expected_stamp="${head_tree} ${base_sha}"

# Fail-closed dirty check over the full working tree so dirty fixtures/specs cannot
# produce a stale HEAD stamp; --no-optional-locks avoids index lock contention.
has_dirty_tree() {
	local status_out
	if ! status_out="$(git -C "${repo_root}" --no-optional-locks status --porcelain 2>/dev/null)"; then
		return 0
	fi
	[[ -n "${status_out}" ]]
}

write_stamp() {
	if has_dirty_tree; then
		printf 'prepush-go-test: working tree has uncommitted changes — result not stamped.\n'
		return 0
	fi
	mkdir -p "${stamp_dir}"
	local tmp="${stamp_file}.tmp.$$"
	printf '%s\n' "${expected_stamp}" >"${tmp}"
	mv -f "${tmp}" "${stamp_file}"
}

if [[ "${stamp_only}" -eq 1 ]]; then
	write_stamp
	exit 0
fi

# Fast path: skip duplicate test execution when the exact clean committed tree already passed.
if [[ "${with_fmt}" -eq 0 ]] && ! has_dirty_tree && [[ -f "${stamp_file}" ]]; then
	if [[ "$(cat "${stamp_file}" 2>/dev/null || true)" == "${expected_stamp}" ]]; then
		printf 'prepush-go-test: HEAD tree %s already passed changed-package tests vs %s — skipping.\n' \
			"${head_tree:0:12}" "${base_sha:0:12}"
		exit 0
	fi
fi

# shellcheck source=../lib/common/cgo-cflags.sh
source "${repo_root}/scripts/lib/common/cgo-cflags.sh"
eshu_export_cgo_cflags
# shellcheck source=../lib/common/go-toolchain.sh
source "${repo_root}/scripts/lib/common/go-toolchain.sh"
eshu_export_go_toolchain "${repo_root}"
# shellcheck source=../lib/common/pre-pr-lane.sh
source "${repo_root}/scripts/lib/common/pre-pr-lane.sh"
# shellcheck source=../lib/common/pre-pr-fixture-consumers.sh
source "${repo_root}/scripts/lib/common/pre-pr-fixture-consumers.sh"
# shellcheck source=../lib/common/pre-pr-test-selection.sh
source "${repo_root}/scripts/lib/common/pre-pr-test-selection.sh"
# shellcheck source=../lib/common/pre-pr-go-paths.sh
source "${repo_root}/scripts/lib/common/pre-pr-go-paths.sh"

pre_pr_git_state_init
# shellcheck disable=SC2154  # pre_pr_state_dir is set by pre_pr_git_state_init.
trap '[[ -n "${pre_pr_state_dir}" ]] && rm -rf "${pre_pr_state_dir}"' EXIT

selected=()
while IFS= read -r d; do
	[[ -n "${d}" ]] && selected+=("${d}")
done < <({ changed_go_dirs; fixture_consumer_dirs; } | pre_pr_select_test_dirs)

pre_pr_git_state_check
# shellcheck disable=SC2154  # pre_pr_state_broken / pre_pr_diff_fail_marker set by pre-pr-lane.sh.
if [[ -n "${pre_pr_state_broken}" || ( -n "${pre_pr_diff_fail_marker}" && -e "${pre_pr_diff_fail_marker}" ) ]]; then
	printf 'prepush-go-test: changed-path collection failed against %s — failing closed.\n' "${base}" >&2
	exit 1
fi

if [[ ${#selected[@]} -eq 0 ]]; then
	printf 'prepush-go-test: no changed Go packages vs %s — skipping.\n' "${base}"
	write_stamp
	exit 0
fi

if [[ "${with_fmt}" -eq 1 ]]; then
	if [[ ! -x "${repo_root}/scripts/dev/precommit-go.sh" ]]; then
		printf 'prepush-go-test: --with-fmt requires executable %s/scripts/dev/precommit-go.sh — failing closed.\n' "${repo_root}" >&2
		exit 1
	fi
	fmt_files=()
	while IFS= read -r f; do
		[[ -n "${f}" && -f "${repo_root}/${f}" ]] && fmt_files+=("${f}")
	done < <(changed_go_files)
	if [[ ${#fmt_files[@]} -gt 0 ]]; then
		bash "${repo_root}/scripts/dev/precommit-go.sh" fmt "${fmt_files[@]}"
	fi
fi

pre_pr_partition_go_dirs <<<"$(printf '%s\n' "${selected[@]}")"

status=0
# shellcheck disable=SC2154  # main_go_dirs / nested_go_roots set by pre_pr_partition_go_dirs.
if [[ ${#main_go_dirs[@]} -gt 0 ]]; then
	printf 'prepush-go-test: vetting and testing %d changed Go package(s) in go/\n' "${#main_go_dirs[@]}"
	( cd "${go_dir}" && go vet "${main_go_dirs[@]}" && go test -count=1 "${main_go_dirs[@]}" ) || status=1
fi

# shellcheck disable=SC2154  # nested_go_roots set by pre_pr_partition_go_dirs.
for root in ${nested_go_roots[@]+"${nested_go_roots[@]}"}; do
	pkgs=()
	while IFS= read -r sub; do
		[[ -n "${sub}" ]] && pkgs+=("${sub}")
	done < <(pre_pr_nested_group_pkgs "${root}")
	printf 'prepush-go-test: vetting and testing %d changed Go package(s) in %s\n' "${#pkgs[@]}" "${root}"
	( cd "${repo_root}/${root}" && go vet "${pkgs[@]}" && go test -count=1 "${pkgs[@]}" ) || status=1
done

if [[ ${status} -eq 0 ]]; then
	write_stamp
fi
exit "${status}"
