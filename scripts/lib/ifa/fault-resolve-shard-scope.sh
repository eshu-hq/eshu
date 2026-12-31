#!/usr/bin/env bash
# Resolves fault-injection shard scope for .github/workflows/ifa-proofs.yml.
# Prints GITHUB_OUTPUT key=value pairs on stdout and a human summary on stderr.
#
# Cadence (scripts/lib/ifa/fault-path-select.sh's ifa_fault_path_cadence):
#   - push with --ref refs/heads/main: mode=smoke, the fixed core smoke set; a
#     shard with none of those cells reports run_shard=false. No diff is read.
#   - pull_request: path-narrowed (mode=selected), failing safe to mode=full /
#     run_shard=true on a non-merge checkout (missing HEAD^1 or HEAD^2), a git
#     diff error, an empty changed-files list, or any shared/core/unmapped path.
#   - every other event or ref (schedule, workflow_dispatch, tags, other
#     branches, unset): mode=full / run_shard=true.
# The ref is taken from --ref only (the workflow passes "${GITHUB_REF}"), so a
# caller that omits it can never get the smoke.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_root="$(cd "${script_dir}/../../.." && pwd)"
shard_spec=""
event_name="${GITHUB_EVENT_NAME:-}"
out_file=""
changed_files_input=""
ref_name=""

usage() {
	printf 'usage: ifa_fault_resolve_shard_scope.sh --shard k/n [--event NAME] [--ref REF] [--out-file PATH] [--repo-root DIR] [--changed-files PATH]\n' >&2
}

while [[ $# -gt 0 ]]; do
	case "$1" in
	--shard)
		shard_spec="${2:-}"
		shift 2
		;;
	--event)
		event_name="${2:-}"
		shift 2
		;;
	--ref)
		ref_name="${2:-}"
		shift 2
		;;
	--out-file)
		out_file="${2:-}"
		shift 2
		;;
	--repo-root)
		repo_root="${2:-}"
		shift 2
		;;
	--changed-files)
		changed_files_input="${2:-}"
		shift 2
		;;
	-h | --help)
		usage
		exit 0
		;;
	*)
		usage
		exit 2
		;;
	esac
done

# shellcheck source=scripts/lib/ifa/fault-shard.sh
source "${script_dir}/fault-shard.sh"
ifa_fault_shard_parse_spec "${shard_spec}" || exit "$?"

emit_result() {
	local mode="$1" run_shard="$2" cf_path="$3" cell_count="$4" families="$5" reason="$6"
	local summary_line
	summary_line="ifa-fault-scope: shard=${shard_k}/${shard_n} event=${event_name:-<unset>} ref=${ref_name:-<unset>} mode=${mode} run_shard=${run_shard} cells=${cell_count} families=${families} (${reason})"
	printf '%s\n' "${summary_line}" >&2
	if [[ -n "${GITHUB_STEP_SUMMARY:-}" ]]; then
		printf '### Ifá fault-injection shard scope\n\n`%s`\n' "${summary_line}" >>"${GITHUB_STEP_SUMMARY}"
	fi
	printf 'mode=%s\n' "${mode}"
	printf 'run_shard=%s\n' "${run_shard}"
	printf 'changed_files_file=%s\n' "${cf_path}"
	printf 'cell_count=%s\n' "${cell_count}"
	printf 'families=%s\n' "${families}"
	printf 'reason=%s\n' "${reason}"
}

count_shard_cells() {
	local out
	out="$(ifa_fault_shard_select_cells "${shard_k}" "${shard_n}")" || return 1
	if [[ -z "${out}" ]]; then
		printf '0\n'
	else
		printf '%s\n' "${out}" | wc -l | tr -d '[:space:]'
	fi
}

case "$(ifa_fault_path_cadence "${event_name}" "${ref_name}")" in
smoke)
	ifa_fault_path_resolve_selection "${event_name}" "" "${ref_name}"
	smoke_count="$(count_shard_cells)"
	if [[ "${smoke_count}" -gt 0 ]]; then
		emit_result "smoke" "true" "" "${smoke_count}" "${ifa_fault_path_select_families}" "${ifa_fault_path_select_reason}"
	else
		emit_result "smoke" "false" "" "0" "${ifa_fault_path_select_families}" "${ifa_fault_path_select_reason}"
	fi
	exit 0
	;;
pr) ;;
*)
	ifa_fault_path_reset_selection "event=${event_name:-<unset>} ref=${ref_name:-<unset>} requires full matrix"
	full_count="$(count_shard_cells)"
	emit_result "full" "true" "" "${full_count}" "all" "${ifa_fault_path_select_reason}"
	exit 0
	;;
esac

resolved_file=""
if [[ -n "${changed_files_input}" ]]; then
	if [[ -r "${changed_files_input}" ]]; then
		resolved_file="${changed_files_input}"
	else
		ifa_fault_path_reset_selection "changed-files input unreadable; fail-safe to full"
		full_count="$(count_shard_cells)"
		emit_result "full" "true" "" "${full_count}" "all" "${ifa_fault_path_select_reason}"
		exit 0
	fi
else
	if ! git -C "${repo_root}" rev-parse --verify --quiet HEAD^1 >/dev/null ||
		! git -C "${repo_root}" rev-parse --verify --quiet HEAD^2 >/dev/null; then
		ifa_fault_path_reset_selection "non-merge checkout (missing HEAD^1/HEAD^2); fail-safe to full"
		full_count="$(count_shard_cells)"
		emit_result "full" "true" "" "${full_count}" "all" "${ifa_fault_path_select_reason}"
		exit 0
	fi
	if [[ -z "${out_file}" ]]; then
		out_file="$(mktemp -t ifa-changed-files.XXXXXX)"
	fi
	if ! git -C "${repo_root}" diff --no-renames --name-only HEAD^1 HEAD >"${out_file}" 2>/dev/null; then
		rm -f "${out_file}"
		ifa_fault_path_reset_selection "git diff HEAD^1..HEAD failed; fail-safe to full"
		full_count="$(count_shard_cells)"
		emit_result "full" "true" "" "${full_count}" "all" "${ifa_fault_path_select_reason}"
		exit 0
	fi
	resolved_file="${out_file}"
fi

ifa_fault_path_resolve_selection "${event_name}" "${resolved_file}"
cell_count="$(count_shard_cells)"
if [[ "${ifa_fault_path_select_mode}" == "selected" ]]; then
	if [[ "${cell_count}" -gt 0 ]]; then
		emit_result "selected" "true" "${resolved_file}" "${cell_count}" "${ifa_fault_path_select_families}" "${ifa_fault_path_select_reason}"
	else
		emit_result "selected" "false" "${resolved_file}" "0" "${ifa_fault_path_select_families}" "${ifa_fault_path_select_reason}"
	fi
else
	emit_result "full" "true" "" "${cell_count}" "all" "${ifa_fault_path_select_reason}"
fi
