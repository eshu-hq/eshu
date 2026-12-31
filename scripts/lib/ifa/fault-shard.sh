#!/usr/bin/env bash
# shellcheck disable=SC2154,SC2034
# Shard and per-PR path selector for scripts/verify/ifa-fault-injection.sh.
# Plain function library (deliberately does NOT set `set -euo pipefail`).
#
# --list-cells prints the active ordered cell list (or shard k/n with --shard)
# hermetically (no Docker, compose, Go build, or Postgres).
# --event / --ref / --changed-files-file select the cadence
# (scripts/lib/ifa/fault-path-select.sh): pull_request narrows by path with a
# fail-safe FULL, push on refs/heads/main runs the fixed core smoke set, and
# every other event or ref runs FULL. The ref is read only from --ref or
# IFA_FAULT_REF, never from GITHUB_REF, so no caller gets the smoke by accident.
# --cells <csv> runs an explicit cell subset (local debugging).
#
# INPUT DATA (scripts/lib/ifa/fault-shard-cells.sh):
# - IFA_FAULT_ALL_CELLS: ordered non-baseline cells (cell_baseline repeats per
#   active shard; skipped on empty path-selected shards).
# - IFA_FAULT_ATOMIC_GROUPS: co-location constraints so family-scoped baselines
#   always land in the same shard as their recovery cells in dispatch order.
# - IFA_FAULT_CELL_WEIGHT_SECONDS: generated measured Neo4j wall-time weights.
#
# Weighted deterministic assignment (ifa_fault_shard_assign_groups): heaviest
# group first (ties by group index) to least-loaded shard (ties by lowest shard
# number) under LC_ALL=C.
IFA_FAULT_SHARD_BASELINE_CELL="cell_baseline"
readonly IFA_FAULT_SHARD_BASELINE_CELL

# Default shard count for `--shard k/N`. A single named constant so changing
# the default is a one-line edit; the workflow matrix, its job name, the
# registry check names and the docs move with it (the exact-cover and
# workflow-matrix mirrors fail when they disagree).
readonly IFA_FAULT_SHARD_DEFAULT_N=15

# The fault-injection job's wall-clock cap, in seconds. It MUST equal the
# workflow job's timeout-minutes (35 minutes today); ifa_fault_shard_check_job_cap
# compares the two, so raising the timeout without this line, or the reverse,
# goes red instead of silently widening the budget.
readonly IFA_FAULT_JOB_CAP_SECONDS=2100

# Seconds a shard job spends before its first measured cell: checkout, Go
# setup, module download, the tagged unit tests and the host binary builds
# (~210s, main run 39942214133).
readonly IFA_FAULT_JOB_SETUP_SECONDS=210

# Share of the job cap a shard must leave unused. Cells are noisy (any cell can
# take one more one-minute wait, and a Neo4j cell can swing by ~90s), so a plan
# that only just fits the cap is a plan that gets cancelled.
readonly IFA_FAULT_JOB_HEADROOM_PERCENT=20

# The ordered cell list and co-location constraints live in
# scripts/lib/ifa/fault-shard-cells.sh (split out at the 500-line cap) and
# are sourced here through a variable path plus an rg pin, the same
# mechanism as the ifa_live_gate_* splits: the sourced-to-triggered drift
# walk cannot resolve the path, so nothing else would notice the source
# line being deleted -- and a deleted source leaves every function below
# iterating unset arrays.
ifa_fault_shard_cells_lib="${BASH_SOURCE[0]%/*}/fault-shard-cells.sh"
rg --quiet --fixed-strings --line-regexp -- 'source "${ifa_fault_shard_cells_lib}"' "${BASH_SOURCE[0]}" ||
	{ printf 'ifa_fault_shard: cell roster must be sourced from scripts/lib/ifa/fault-shard-cells.sh\n' >&2; exit 1; }
# shellcheck source=scripts/lib/ifa/fault-shard-cells.sh
source "${ifa_fault_shard_cells_lib}"
ifa_fault_path_select_lib="${BASH_SOURCE[0]%/*}/fault-path-select.sh"
rg --quiet --fixed-strings --line-regexp -- 'source "${ifa_fault_path_select_lib}"' "${BASH_SOURCE[0]}" ||
	{ printf 'ifa_fault_shard: path selector must be sourced from scripts/lib/ifa/fault-path-select.sh\n' >&2; exit 1; }
# shellcheck source=scripts/lib/ifa/fault-path-select.sh
source "${ifa_fault_path_select_lib}"

# Most estimated cell seconds any one shard may carry: the job cap, less the
# required headroom, the setup every shard pays, and the cell_baseline every
# shard repeats (IFA_FAULT_SHARD_BASELINE_WEIGHT_SECONDS, generated from the
# measured wall times). With a 2100s cap, 20% headroom, 210s setup and a 95s
# baseline the budget is 1375s. When the shard-balance mirror reports the
# busiest shard over this, raise IFA_FAULT_SHARD_DEFAULT_N and the workflow
# matrix with it, rather than the job timeout.
IFA_FAULT_SHARD_BUDGET_SECONDS=$((IFA_FAULT_JOB_CAP_SECONDS * (100 - IFA_FAULT_JOB_HEADROOM_PERCENT) / 100 - IFA_FAULT_JOB_SETUP_SECONDS - IFA_FAULT_SHARD_BASELINE_WEIGHT_SECONDS))
readonly IFA_FAULT_SHARD_BUDGET_SECONDS


# ifa_fault_shard_build_groups walks IFA_FAULT_ALL_CELLS in order and merges
# in any IFA_FAULT_ATOMIC_GROUPS co-location constraint, populating the
# global indexed array ifa_fault_shard_groups: one entry per atomic group
# (a space-separated cell-name list), in the order the group's earliest
# member appears in IFA_FAULT_ALL_CELLS. Every ifa_fault_shard_* function
# below that needs the group list calls this first rather than caching it,
# so a caller (including a test) that mutates IFA_FAULT_ALL_CELLS or
# IFA_FAULT_ATOMIC_GROUPS between calls always sees a freshly rebuilt
# partition -- cheap, since this gate has at most a few dozen cells.
ifa_fault_shard_build_groups() {
	local -A cell_to_group=() active_set=() emitted=()
	local -a source_cells=()
	local group cell member
	if [[ "${ifa_fault_filter_active:-0}" -eq 1 ]]; then
		source_cells=("${ifa_fault_active_cells[@]}")
	else
		source_cells=("${IFA_FAULT_ALL_CELLS[@]}")
	fi
	for cell in "${source_cells[@]}"; do
		active_set["${cell}"]=1
	done
	for group in "${IFA_FAULT_ATOMIC_GROUPS[@]}"; do
		# Intentional word-splitting: an entry is a space-separated cell list.
		# shellcheck disable=SC2086
		for cell in ${group}; do
			cell_to_group["${cell}"]="${group}"
		done
	done

	ifa_fault_shard_groups=()
	for cell in "${source_cells[@]}"; do
		[[ -n "${emitted[${cell}]:-}" ]] && continue
		if [[ -n "${cell_to_group[${cell}]:-}" ]]; then
			local g="${cell_to_group[${cell}]}" filtered_g=""
			# shellcheck disable=SC2086
			for member in ${g}; do
				if [[ -n "${active_set[${member}]:-}" ]]; then
					filtered_g="${filtered_g:+${filtered_g} }${member}"
					emitted["${member}"]=1
				fi
			done
			[[ -n "${filtered_g}" ]] && ifa_fault_shard_groups+=("${filtered_g}")
		else
			ifa_fault_shard_groups+=("${cell}")
			emitted["${cell}"]=1
		fi
	done
}

# ifa_fault_shard_all_cells prints the active ordered cell list (cell_baseline
# first when enabled, then every active atomic group's members in order).
ifa_fault_shard_all_cells() {
	ifa_fault_shard_build_groups
	if [[ "${ifa_fault_include_baseline:-1}" -eq 1 ]]; then
		if [[ "${ifa_fault_filter_active:-0}" -eq 0 || "${#ifa_fault_shard_groups[@]}" -gt 0 || "${ifa_fault_path_select_mode:-full}" == "explicit" ]]; then
			printf '%s\n' "${IFA_FAULT_SHARD_BASELINE_CELL}"
		fi
	fi
	local group member
	for group in "${ifa_fault_shard_groups[@]}"; do
		# shellcheck disable=SC2086
		for member in ${group}; do
			printf '%s\n' "${member}"
		done
	done
}

# ifa_fault_shard_group_weights prints one "<seconds> <group index>" line per
# atomic group, in group order: the sum of its cells' entries in
# IFA_FAULT_CELL_WEIGHT_SECONDS, with IFA_FAULT_CELL_DEFAULT_WEIGHT_SECONDS
# for a cell the table does not list. Returns non-zero, naming the cell, on
# a weight that is not a positive integer rather than letting the arithmetic
# fail where no caller would see it.
ifa_fault_shard_group_weights() {
	ifa_fault_shard_build_groups
	local i member w cell_w
	for i in "${!ifa_fault_shard_groups[@]}"; do
		w=0
		# shellcheck disable=SC2086
		for member in ${ifa_fault_shard_groups[i]}; do
			cell_w="${IFA_FAULT_CELL_WEIGHT_SECONDS[${member}]:-${IFA_FAULT_CELL_DEFAULT_WEIGHT_SECONDS:-}}"
			if [[ ! "${cell_w}" =~ ^[1-9][0-9]*$ ]]; then
				printf 'ifa_fault_shard: weight for %s must be a positive integer of seconds, got %s\n' "${member}" "${cell_w:-<unset>}" >&2
				return 1
			fi
			w=$((w + cell_w))
		done
		printf '%s %s\n' "${w}" "${i}"
	done
}

# ifa_fault_shard_assign_groups assigns every atomic group to one of n shards
# and sets two caller-visible globals: ifa_fault_shard_group_shard (group
# index -> shard number) and ifa_fault_shard_load (shard number -> estimated
# seconds, excluding the per-shard cell_baseline every shard repeats).
# Heaviest group first, ties by group index; each goes to the least-loaded
# shard, ties to the lowest shard number. The sort runs under LC_ALL=C so
# every shard job computes the identical partition. Returns non-zero when a
# weight is malformed or a group ends up with no shard: a partial partition
# would run a smaller matrix and still pass.
ifa_fault_shard_assign_groups() {
	local n="$1"
	declare -ga ifa_fault_shard_group_shard=() ifa_fault_shard_load=()
	local k w i best weights sorted
	for ((k = 1; k <= n; k++)); do
		ifa_fault_shard_load[k]=0
	done
	# Built here, in this shell: ifa_fault_shard_group_weights below runs in a
	# command substitution, so the ifa_fault_shard_groups it builds never
	# reaches the caller, and ifa_fault_shard_select_cells reads this one.
	ifa_fault_shard_build_groups
	[[ "${#ifa_fault_shard_groups[@]}" -eq 0 ]] && return 0
	# Captured, not read from a process substitution, so a failure here
	# reaches the caller instead of vanishing.
	weights="$(ifa_fault_shard_group_weights)" || return 1
	sorted="$(printf '%s\n' "${weights}" | LC_ALL=C sort -k1,1nr -k2,2n)" || return 1
	while read -r w i; do
		best=1
		for ((k = 2; k <= n; k++)); do
			((ifa_fault_shard_load[k] < ifa_fault_shard_load[best])) && best="${k}"
		done
		ifa_fault_shard_group_shard[i]="${best}"
		ifa_fault_shard_load[best]=$((ifa_fault_shard_load[best] + w))
	done < <(printf '%s\n' "${sorted}")
	for i in "${!ifa_fault_shard_groups[@]}"; do
		if [[ -z "${ifa_fault_shard_group_shard[i]:-}" ]]; then
			printf 'ifa_fault_shard: group %s (%s) was assigned to no shard\n' "${i}" "${ifa_fault_shard_groups[i]}" >&2
			return 1
		fi
	done
}

# ifa_fault_shard_loads prints one "<shard> <estimated seconds>" line per
# shard of n, from ifa_fault_shard_assign_groups.
ifa_fault_shard_loads() {
	local n="$1" k
	ifa_fault_shard_assign_groups "${n}" || return 1
	for ((k = 1; k <= n; k++)); do
		printf '%s %s\n' "${k}" "${ifa_fault_shard_load[k]}"
	done
}

# ifa_fault_shard_check_weights returns non-zero, naming the entry, when
# IFA_FAULT_CELL_WEIGHT_SECONDS holds a key that is not in IFA_FAULT_ALL_CELLS
# (a stale entry: its renamed successor silently costs the default) or a
# weight that is not a positive integer, or when the default weight is not a
# positive integer.
ifa_fault_shard_check_weights() {
	local -A known=()
	local cell rc=0
	for cell in "${IFA_FAULT_ALL_CELLS[@]}"; do
		known["${cell}"]=1
	done
	[[ "${IFA_FAULT_CELL_DEFAULT_WEIGHT_SECONDS:-}" =~ ^[1-9][0-9]*$ ]] || {
		printf 'ifa_fault_shard: IFA_FAULT_CELL_DEFAULT_WEIGHT_SECONDS must be a positive integer, got %s\n' "${IFA_FAULT_CELL_DEFAULT_WEIGHT_SECONDS:-<unset>}" >&2
		rc=1
	}
	for cell in "${!IFA_FAULT_CELL_WEIGHT_SECONDS[@]}"; do
		if [[ -z "${known[${cell}]:-}" ]]; then
			printf 'ifa_fault_shard: weight for %s names no cell in IFA_FAULT_ALL_CELLS (stale entry)\n' "${cell}" >&2
			rc=1
		fi
		if [[ ! "${IFA_FAULT_CELL_WEIGHT_SECONDS[${cell}]}" =~ ^[1-9][0-9]*$ ]]; then
			printf 'ifa_fault_shard: weight for %s must be a positive integer of seconds, got %s\n' "${cell}" "${IFA_FAULT_CELL_WEIGHT_SECONDS[${cell}]}" >&2
			rc=1
		fi
	done
	return "${rc}"
}

# ifa_fault_shard_check_job_cap returns non-zero when the fault-injection job in
# the given workflow file has a timeout-minutes other than
# IFA_FAULT_JOB_CAP_SECONDS / 60, or none. The budget is derived from the cap, so
# this is the link that keeps the plan honest about the timeout CI enforces.
#
# Args: workflow_file
ifa_fault_shard_check_job_cap() {
	local workflow="${1:?ifa_fault_shard_check_job_cap: workflow file required}" minutes
	minutes="$(awk '/^  fault-injection:/ { in_job = 1; next } in_job && /^  [a-z]/ { exit } in_job && /^    timeout-minutes:/ { print $2; exit }' "${workflow}")"
	if [[ ! "${minutes}" =~ ^[1-9][0-9]*$ ]]; then
		printf 'ifa_fault_shard: no timeout-minutes found for the fault-injection job in %s\n' "${workflow}" >&2
		return 1
	fi
	if ((minutes * 60 != IFA_FAULT_JOB_CAP_SECONDS)); then
		printf 'ifa_fault_shard: %s sets the fault-injection job to %s minutes but IFA_FAULT_JOB_CAP_SECONDS is %ss; change both together and re-derive the shard count\n' \
			"${workflow}" "${minutes}" "${IFA_FAULT_JOB_CAP_SECONDS}" >&2
		return 1
	fi
}

# ifa_fault_shard_check_budget returns non-zero when any shard of n carries
# more than IFA_FAULT_SHARD_BUDGET_SECONDS of estimated cell time, printing
# every shard's estimate and the fix.
ifa_fault_shard_check_budget() {
	local n="$1" k over=0
	ifa_fault_shard_assign_groups "${n}" || return 1
	for ((k = 1; k <= n; k++)); do
		((ifa_fault_shard_load[k] > IFA_FAULT_SHARD_BUDGET_SECONDS)) && over=1
	done
	((over == 0)) && return 0
	printf 'ifa_fault_shard: a shard is over its %ss budget of estimated cell time:\n' "${IFA_FAULT_SHARD_BUDGET_SECONDS}" >&2
	for ((k = 1; k <= n; k++)); do
		printf '  shard %s/%s: %ss\n' "${k}" "${n}" "${ifa_fault_shard_load[k]}" >&2
	done
	printf 'ifa_fault_shard: raise IFA_FAULT_SHARD_DEFAULT_N, the workflow matrix, and the registry check_names together; do not raise the job timeout instead\n' >&2
	return 1
}

# ifa_fault_shard_select_cells prints cell_baseline (always -- see the file
# header) plus every cell in the atomic groups ifa_fault_shard_assign_groups
# gives to shard k of n, in IFA_FAULT_ALL_CELLS order (the gate's dispatch
# order, so a family baseline still precedes its recovery cells).
ifa_fault_shard_select_cells() {
	local k="$1" n="$2"
	ifa_fault_shard_assign_groups "${n}" || return 1
	local -a shard_members=()
	local i member
	for i in "${!ifa_fault_shard_groups[@]}"; do
		if ((ifa_fault_shard_group_shard[i] == k)); then
			# shellcheck disable=SC2086
			for member in ${ifa_fault_shard_groups[i]}; do
				shard_members+=("${member}")
			done
		fi
	done
	if [[ "${ifa_fault_filter_active:-0}" -eq 1 && "${#shard_members[@]}" -eq 0 ]]; then
		if [[ "${ifa_fault_path_select_mode:-}" == "explicit" && "${ifa_fault_include_baseline:-0}" -eq 1 && "${k}" -eq 1 ]]; then
			printf '%s\n' "${IFA_FAULT_SHARD_BASELINE_CELL}"
		fi
		return 0
	fi
	if [[ "${ifa_fault_include_baseline:-1}" -eq 1 ]]; then
		printf '%s\n' "${IFA_FAULT_SHARD_BASELINE_CELL}"
	fi
	for member in "${shard_members[@]}"; do
		printf '%s\n' "${member}"
	done
}

# ifa_fault_shard_parse_spec validates a "k/n" --shard argument and, on
# success, sets the caller-visible globals shard_k and shard_n. On failure it
# prints a clear message to stderr and returns 2 (never partially setting
# shard_k/shard_n) -- the caller decides whether to `exit` with that code, so
# this function stays safely callable from a test subshell.
ifa_fault_shard_parse_spec() {
	local spec="$1"
	if [[ -z "${spec}" ]]; then
		echo "verify-ifa-fault-injection: --shard requires a k/n argument (e.g. --shard 2/15)" >&2
		return 2
	fi
	if [[ "${spec}" != */* ]]; then
		echo "verify-ifa-fault-injection: --shard argument '${spec}' is malformed, expected k/n" >&2
		return 2
	fi
	local k_raw="${spec%%/*}" n_raw="${spec#*/}"
	if [[ ! "${k_raw}" =~ ^[0-9]+$ || ! "${n_raw}" =~ ^[0-9]+$ ]]; then
		echo "verify-ifa-fault-injection: --shard argument '${spec}' is not numeric, expected k/n" >&2
		return 2
	fi
	# 10# forces base-10 so a leading zero (e.g. "08") is never read as an
	# invalid octal literal.
	local k=$((10#${k_raw})) n=$((10#${n_raw}))
	if (( n < 1 )); then
		echo "verify-ifa-fault-injection: --shard n must be >= 1, got ${n}" >&2
		return 2
	fi
	if (( k < 1 || k > n )); then
		echo "verify-ifa-fault-injection: --shard k must satisfy 1 <= k <= n, got k=${k} n=${n}" >&2
		return 2
	fi
	shard_k="${k}"
	shard_n="${n}"
	return 0
}

# ifa_fault_shard_run invokes cell function "$1" unless a shard was
# requested and this cell was not assigned to it, in which case it prints a
# one-line skip notice and returns 0 without running the cell. cell_baseline
# is always present in ifa_fault_shard_selected (ifa_fault_shard_select_cells
# emits it unconditionally), so it is never skipped.
ifa_fault_shard_run() {
	local cell="$1"
	if [[ ( -n "${shard_spec:-}" || "${ifa_fault_filter_active:-0}" -eq 1 ) && -z "${ifa_fault_shard_selected[${cell}]:-}" ]]; then
		printf '%s: skipped (not selected for shard %s/%s)\n' "${cell}" "${shard_k:-all}" "${shard_n:-all}"
		return 0
	fi
	printf '%s\n' "${cell}" >"${work_dir}/current-cell"
	"${cell}"
}

ifa_fault_shard_parse_args() {
	local self_path="$1"
	shift
	use_compose=1; keep=0; list_cells=0
	shard_spec=""; shard_k=""; shard_n=""
	local event_name="${IFA_FAULT_EVENT:-${GITHUB_EVENT_NAME:-}}"
	local changed_files_file="${IFA_FAULT_CHANGED_FILES_FILE:-}"
	local ref_name="${IFA_FAULT_REF:-}"
	local cells_override="${IFA_FAULT_CELLS_OVERRIDE:-}"
	ifa_fault_path_reset_selection "default full matrix"
	while [[ $# -gt 0 ]]; do
		case "$1" in
		--no-compose) use_compose=0 ;;
		--keep) keep=1 ;;
		--list-cells) list_cells=1 ;;
		--shard)
			shift
			[[ $# -gt 0 ]] || { echo "verify-ifa-fault-injection: --shard requires a k/n argument" >&2; exit 2; }
			shard_spec="$1"
			;;
		--event)
			shift; [[ $# -gt 0 ]] || { echo "verify-ifa-fault-injection: --event requires a value" >&2; exit 2; }
			event_name="$1"
			;;
		--ref)
			shift; [[ $# -gt 0 ]] || { echo "verify-ifa-fault-injection: --ref requires a value" >&2; exit 2; }
			ref_name="$1"
			;;
		--changed-files-file)
			shift; [[ $# -gt 0 ]] || { echo "verify-ifa-fault-injection: --changed-files-file requires a path" >&2; exit 2; }
			changed_files_file="$1"
			;;
		--cells)
			shift; [[ $# -gt 0 ]] || { echo "verify-ifa-fault-injection: --cells requires a comma-separated cell list" >&2; exit 2; }
			cells_override="$1"
			;;
		-h | --help)
			sed -n '/^# Usage:$/,/^$/p' "${self_path}"
			exit 0
			;;
		*)
			echo "verify-ifa-fault-injection: unknown argument: $1" >&2
			exit 2
			;;
		esac
		shift
	done

	if [[ -n "${shard_spec}" ]]; then
		ifa_fault_shard_parse_spec "${shard_spec}" || exit "$?"
	fi
	if [[ -n "${cells_override}" ]]; then
		ifa_fault_path_apply_explicit_cells "${cells_override}" || exit "$?"
	elif [[ -n "${changed_files_file}" || -n "${ref_name}" ]]; then
		ifa_fault_path_resolve_selection "${event_name}" "${changed_files_file}" "${ref_name}"
	fi

	if [[ "${list_cells}" -eq 1 ]]; then
		if [[ -n "${shard_spec}" ]]; then
			ifa_fault_shard_select_cells "${shard_k}" "${shard_n}" || exit 1
		else
			ifa_fault_shard_all_cells
		fi
		exit 0
	fi

	declare -gA ifa_fault_shard_selected=()
	if [[ -n "${shard_spec}" || "${ifa_fault_filter_active:-0}" -eq 1 ]]; then
		local c selected
		if [[ -n "${shard_spec}" ]]; then
			selected="$(ifa_fault_shard_select_cells "${shard_k}" "${shard_n}")" || exit 1
		else
			selected="$(ifa_fault_shard_all_cells)" || exit 1
		fi
		while IFS= read -r c; do
			[[ -n "${c}" ]] && ifa_fault_shard_selected["${c}"]=1
		done < <(printf '%s\n' "${selected}")
		if [[ "${#ifa_fault_shard_selected[@]}" -eq 0 ]]; then
			printf 'verify-ifa-fault-injection: shard %s/%s has 0 selected cells (%s); skipping cleanly\n' \
				"${shard_k:-all}" "${shard_n:-all}" "${ifa_fault_path_select_reason}"
			exit 0
		fi
	fi
}
