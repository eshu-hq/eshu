#!/usr/bin/env bash
# shellcheck shell=bash
# shellcheck disable=SC2034,SC2154
# Fault-cell cadence and per-PR path-to-family selection engine for
# scripts/lib/ifa/fault-shard.sh (issues #8791, #13648).
#
# DESIGN CONTRACT (an allowlist; FULL is the default for everything else):
# - pull_request (this includes the caller event of a workflow_call): if EVERY
#   changed file maps exclusively to known fault-matrix families
#   (scripts/lib/ifa/fault-path-rules.sh), selection narrows to
#   IFA_FAULT_CORE_REQUIRED_CELLS U union(family cells) in IFA_FAULT_ALL_CELLS
#   dispatch order, preserving atomic groups intact. Any shared/core/unmapped
#   path, or an empty/unreadable file list, FAILS SAFE to FULL.
# - push on refs/heads/main: the fixed smoke set -- cell_baseline plus
#   IFA_FAULT_CORE_REQUIRED_CELLS -- whatever the diff says. It never widens
#   to FULL (arbiter ruling for #13648 4b: 39 of the last 40 main diffs
#   classified FULL, so diff narrowing would run the whole matrix every push).
# - Every other event or ref (schedule, workflow_dispatch, tag pushes, other
#   branches, unset or unknown events) resolves to FULL: every cell in
#   IFA_FAULT_ALL_CELLS across all 15 shards. The nightly cron, dispatch and
#   v* tag pushes are where full coverage runs.
# This file is a plain function library: it does NOT set `set -euo pipefail`.

ifa_fault_path_rules_lib="${BASH_SOURCE[0]%/*}/fault-path-rules.sh"
rg --quiet --fixed-strings --line-regexp -- 'source "${ifa_fault_path_rules_lib}"' "${BASH_SOURCE[0]}" ||
	{ printf 'ifa_fault_path_select: rules must be sourced from scripts/lib/ifa/fault-path-rules.sh\n' >&2; exit 1; }
# shellcheck source=scripts/lib/ifa/fault-path-rules.sh
source "${ifa_fault_path_rules_lib}"

ifa_fault_filter_active=0
ifa_fault_include_baseline=1
ifa_fault_path_select_mode="full"
ifa_fault_path_select_reason="default full matrix"
ifa_fault_path_select_families=""
declare -ga ifa_fault_active_cells=()

ifa_fault_path_reset_selection() {
	ifa_fault_filter_active=0
	ifa_fault_include_baseline=1
	ifa_fault_path_select_mode="full"
	ifa_fault_path_select_reason="${1:-full matrix}"
	ifa_fault_path_select_families=""
	ifa_fault_active_cells=()
}

# ifa_fault_path_cadence prints the cadence for an (event, ref) pair: "pr"
# (path-narrowed, fail-safe full), "smoke" (push on refs/heads/main), or
# "full" (every other event or ref). The event is checked before the ref, so a
# schedule or workflow_dispatch run on refs/heads/main is still full.
ifa_fault_path_cadence() {
	local event_name="${1:-}" ref="${2:-}"
	case "${event_name}" in
	pull_request) printf 'pr\n' ;;
	push)
		if [[ "${ref}" == "refs/heads/main" ]]; then
			printf 'smoke\n'
		else
			printf 'full\n'
		fi
		;;
	*) printf 'full\n' ;;
	esac
}

# ifa_fault_path_apply_smoke selects the fixed push-to-main smoke set:
# IFA_FAULT_CORE_REQUIRED_CELLS in IFA_FAULT_ALL_CELLS dispatch order, plus
# cell_baseline on every shard that keeps a cell. Built from the core roster,
# never a copied list, so the smoke follows any roster change.
ifa_fault_path_apply_smoke() {
	local -A want_cells=()
	local cell
	for cell in "${IFA_FAULT_CORE_REQUIRED_CELLS[@]}"; do
		want_cells["${cell}"]=1
	done
	ifa_fault_active_cells=()
	for cell in "${IFA_FAULT_ALL_CELLS[@]}"; do
		[[ -n "${want_cells[${cell}]:-}" ]] && ifa_fault_active_cells+=("${cell}")
	done
	ifa_fault_filter_active=1
	ifa_fault_include_baseline=1
	ifa_fault_path_select_mode="smoke"
	ifa_fault_path_select_families="smoke"
	ifa_fault_path_select_reason="push to refs/heads/main runs the fixed core smoke set (${#ifa_fault_active_cells[@]} core cells + cell_baseline); full matrix runs nightly, on dispatch and on v* tags"
}

# ifa_fault_path_resolve_selection resolves the active cell list from an event
# name, a changed-files file and a git ref (see the design contract above).
# A pull_request fails safe to full on missing/empty file lists or any
# shared/core/unmapped path; a push on refs/heads/main ignores the file list.
ifa_fault_path_resolve_selection() {
	local event_name="${1:-}" changed_file="${2:-}" ref="${3:-}"
	case "$(ifa_fault_path_cadence "${event_name}" "${ref}")" in
	smoke)
		ifa_fault_path_apply_smoke
		return 0
		;;
	pr) ;;
	*)
		ifa_fault_path_reset_selection "event=${event_name:-<unset>} ref=${ref:-<unset>} requires full matrix"
		return 0
		;;
	esac
	if [[ -z "${changed_file}" ]]; then
		ifa_fault_path_reset_selection "no changed-files filter provided"
		return 0
	fi
	if [[ ! -r "${changed_file}" ]]; then
		ifa_fault_path_reset_selection "changed-files list unreadable (${changed_file}); fail-safe to full"
		return 0
	fi

	local -A matched_families=()
	local path families fam file_count=0
	while IFS= read -r path || [[ -n "${path}" ]]; do
		[[ -n "${path}" ]] || continue
		file_count=$((file_count + 1))
		families="$(ifa_fault_path_classify_file "${path}")"
		if [[ -z "${families}" || "${families}" == "FULL" ]]; then
			ifa_fault_path_reset_selection "shared/core/unmapped path: ${path}"
			return 0
		fi
		# shellcheck disable=SC2086
		for fam in ${families}; do
			if [[ -z "${IFA_FAULT_FAMILY_CELLS[${fam}]:-}" ]]; then
				ifa_fault_path_reset_selection "unknown family ${fam} for path: ${path}"
				return 0
			fi
			matched_families["${fam}"]=1
		done
	done <"${changed_file}"

	if [[ "${file_count}" -eq 0 || "${#matched_families[@]}" -eq 0 ]]; then
		ifa_fault_path_reset_selection "empty changed-files list; fail-safe to full"
		return 0
	fi

	local -A want_cells=()
	local cell
	for cell in "${IFA_FAULT_CORE_REQUIRED_CELLS[@]}"; do
		want_cells["${cell}"]=1
	done
	local -a sorted_families=()
	while IFS= read -r fam; do
		[[ -n "${fam}" ]] && sorted_families+=("${fam}")
	done < <(printf '%s\n' "${!matched_families[@]}" | LC_ALL=C sort)

	for fam in "${sorted_families[@]}"; do
		# shellcheck disable=SC2086
		for cell in ${IFA_FAULT_FAMILY_CELLS[${fam}]}; do
			want_cells["${cell}"]=1
		done
	done

	ifa_fault_active_cells=()
	for cell in "${IFA_FAULT_ALL_CELLS[@]}"; do
		[[ -n "${want_cells[${cell}]:-}" ]] && ifa_fault_active_cells+=("${cell}")
	done
	ifa_fault_filter_active=1
	ifa_fault_include_baseline=1
	ifa_fault_path_select_mode="selected"
	ifa_fault_path_select_families="${sorted_families[*]}"
	ifa_fault_path_select_reason="PR paths matched families: ${sorted_families[*]}"
	return 0
}

# ifa_fault_path_apply_explicit_cells restricts the active roster to an explicit
# comma-separated list of cells (local debugging: --cells on the verify script).
# Fails closed (returns 2) on any unknown cell name or empty list.
ifa_fault_path_apply_explicit_cells() {
	local csv="$1"
	local -A known=() want=()
	local cell
	known["${IFA_FAULT_SHARD_BASELINE_CELL}"]=1
	for cell in "${IFA_FAULT_ALL_CELLS[@]}"; do
		known["${cell}"]=1
	done
	local -a items=()
	IFS=',' read -ra items <<<"${csv}"
	local count=0
	for cell in "${items[@]}"; do
		cell="${cell//[[:space:]]/}"
		[[ -n "${cell}" ]] || continue
		if [[ -z "${known[${cell}]:-}" ]]; then
			printf 'ifa_fault_path_select: unknown cell in --cells: %s\n' "${cell}" >&2
			return 2
		fi
		want["${cell}"]=1
		count=$((count + 1))
	done
	if [[ "${count}" -eq 0 ]]; then
		printf 'ifa_fault_path_select: --cells requires at least one cell name\n' >&2
		return 2
	fi
	ifa_fault_active_cells=()
	for cell in "${IFA_FAULT_ALL_CELLS[@]}"; do
		[[ -n "${want[${cell}]:-}" ]] && ifa_fault_active_cells+=("${cell}")
	done
	ifa_fault_filter_active=1
	ifa_fault_include_baseline=0
	[[ -n "${want[${IFA_FAULT_SHARD_BASELINE_CELL}]:-}" ]] && ifa_fault_include_baseline=1
	ifa_fault_path_select_mode="explicit"
	ifa_fault_path_select_families="explicit"
	ifa_fault_path_select_reason="explicit --cells (${count} requested)"
	return 0
}

# ifa_fault_path_check_registry verifies 100% consistency between
# IFA_FAULT_ALL_CELLS, IFA_FAULT_ATOMIC_GROUPS, IFA_FAULT_CORE_REQUIRED_CELLS,
# and IFA_FAULT_FAMILY_CELLS.
ifa_fault_path_check_registry() {
	local -A known=() covered=()
	local cell fam group member rc=0
	for cell in "${IFA_FAULT_ALL_CELLS[@]}"; do
		known["${cell}"]=1
	done
	for cell in "${IFA_FAULT_CORE_REQUIRED_CELLS[@]}"; do
		if [[ -z "${known[${cell}]:-}" ]]; then
			printf 'ifa_fault_path_select: core-required cell %s is not in IFA_FAULT_ALL_CELLS\n' "${cell}" >&2
			rc=1
		fi
		covered["${cell}"]=1
	done
	for fam in "${!IFA_FAULT_FAMILY_CELLS[@]}"; do
		# shellcheck disable=SC2086
		for cell in ${IFA_FAULT_FAMILY_CELLS[${fam}]}; do
			if [[ -z "${known[${cell}]:-}" ]]; then
				printf 'ifa_fault_path_select: family %s names unknown cell %s\n' "${fam}" "${cell}" >&2
				rc=1
			fi
			covered["${cell}"]=1
		done
	done
	for cell in "${IFA_FAULT_ALL_CELLS[@]}"; do
		if [[ -z "${covered[${cell}]:-}" ]]; then
			printf 'ifa_fault_path_select: cell %s in IFA_FAULT_ALL_CELLS is mapped to neither core-required nor any family\n' "${cell}" >&2
			rc=1
		fi
	done
	for group in "${IFA_FAULT_ATOMIC_GROUPS[@]}"; do
		local found_whole=0
		for fam in "${!IFA_FAULT_FAMILY_CELLS[@]}"; do
			local -A fam_set=()
			local all_in=1 any_in=0
			# shellcheck disable=SC2086
			for cell in ${IFA_FAULT_FAMILY_CELLS[${fam}]}; do
				fam_set["${cell}"]=1
			done
			# shellcheck disable=SC2086
			for member in ${group}; do
				if [[ -n "${fam_set[${member}]:-}" ]]; then
					any_in=1
				else
					all_in=0
				fi
			done
			if [[ "${any_in}" -eq 1 && "${all_in}" -eq 0 ]]; then
				printf 'ifa_fault_path_select: family %s splits atomic group "%s"\n' "${fam}" "${group}" >&2
				rc=1
			fi
			[[ "${all_in}" -eq 1 ]] && found_whole=1
		done
		if [[ "${found_whole}" -ne 1 ]]; then
			printf 'ifa_fault_path_select: atomic group "%s" is not wholly owned by any family\n' "${group}" >&2
			rc=1
		fi
	done
	return "${rc}"
}
