#!/usr/bin/env bash
# Controlled A/B benchmark harness comparing 1-stack (sequential) vs 2-stacks
# (concurrent) execution of the SAME real Ifá fault-injection cell slice on the
# SAME host using the SAME prebuilt binaries and identical Postgres/Neo4j memory
# knobs (issue #8791).
#
# Usage:
#   scripts/run/bench-ifa-two-stacks.sh [--shard k/n | --cells c1,c2,...] \
#     [--slot0-ports pg:bolt:http] [--slot1-ports pg:bolt:http] \
#     [--pg-shared-buffers 1GB] [--neo4j-heap 512m] [--neo4j-pagecache 512m] \
#     [--out-dir DIR] [--dry-run]
set -euo pipefail

if (( BASH_VERSINFO[0] < 4 || (BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] < 4) )); then
	printf '%s: requires bash >= 4.4\n' "${0##*/}" >&2
	exit 3
fi

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "${repo_root}"

# shellcheck source=scripts/lib/ifa/determinism-common.sh
source "${repo_root}/scripts/lib/ifa/determinism-common.sh"
# shellcheck source=scripts/lib/ifa/fault-shard.sh
source "${repo_root}/scripts/lib/ifa/fault-shard.sh"

shard_arg="1/${IFA_FAULT_SHARD_DEFAULT_N}"
cells_arg=""
slot0_ports="15642:7801:7688"
slot1_ports="15652:7811:7698"
pg_shared_buffers="${ESHU_PG_SHARED_BUFFERS:-1GB}"
neo4j_heap="${ESHU_NEO4J_HEAP_MAX_SIZE:-512m}"
neo4j_pagecache="${ESHU_NEO4J_PAGECACHE_SIZE:-512m}"
out_dir=""
dry_run=0

while [[ $# -gt 0 ]]; do
	case "$1" in
	--shard) shard_arg="${2:-}"; cells_arg=""; shift 2 ;;
	--cells) cells_arg="${2:-}"; shard_arg=""; shift 2 ;;
	--slot0-ports) slot0_ports="${2:-}"; shift 2 ;;
	--slot1-ports) slot1_ports="${2:-}"; shift 2 ;;
	--pg-shared-buffers) pg_shared_buffers="${2:-}"; shift 2 ;;
	--neo4j-heap) neo4j_heap="${2:-}"; shift 2 ;;
	--neo4j-pagecache) neo4j_pagecache="${2:-}"; shift 2 ;;
	--out-dir) out_dir="${2:-}"; shift 2 ;;
	--dry-run) dry_run=1; shift ;;
	-h | --help) sed -n '/^# Usage:/,/^$/p' "${BASH_SOURCE[0]}"; exit 0 ;;
	*) printf 'bench-ifa-two-stacks: unknown argument: %s\n' "$1" >&2; exit 2 ;;
	esac
done

parse_port_triple() {
	local triple="$1" label="$2"
	local -a parts=()
	IFS=':' read -ra parts <<<"${triple}"
	if [[ "${#parts[@]}" -ne 3 ]]; then
		printf 'bench-ifa-two-stacks: %s must be pg:bolt:http, got %q\n' "${label}" "${triple}" >&2
		exit 2
	fi
	local p
	for p in "${parts[@]}"; do
		if [[ ! "${p}" =~ ^[1-9][0-9]*$ || "${p}" -gt 65535 ]]; then
			printf 'bench-ifa-two-stacks: invalid port %q in %s\n' "${p}" "${label}" >&2
			exit 2
		fi
	done
}

parse_port_triple "${slot0_ports}" "--slot0-ports"
parse_port_triple "${slot1_ports}" "--slot1-ports"

IFS=':' read -r s0_pg s0_bolt s0_http <<<"${slot0_ports}"
IFS=':' read -r s1_pg s1_bolt s1_http <<<"${slot1_ports}"

# Verify all 6 host ports are pairwise distinct (zero cross-stack collision).
declare -A seen_ports=()
for p in "${s0_pg}" "${s0_bolt}" "${s0_http}" "${s1_pg}" "${s1_bolt}" "${s1_http}"; do
	if [[ -n "${seen_ports[${p}]:-}" ]]; then
		printf 'bench-ifa-two-stacks: port collision detected (%s shared between slots)\n' "${p}" >&2
		exit 2
	fi
	seen_ports["${p}"]=1
done

# Resolve target cell slice and split atomic groups into 2 balanced slots.
slice_label=""
if [[ -n "${cells_arg}" ]]; then
	ifa_fault_path_apply_explicit_cells "${cells_arg}" || exit "$?"
	slice_label="cells:${cells_arg}"
else
	ifa_fault_shard_parse_spec "${shard_arg}" || exit "$?"
	slice_label="shard:${shard_k}/${shard_n}"
	shard_cells_raw="$(ifa_fault_shard_select_cells "${shard_k}" "${shard_n}")" || exit 1
	shard_csv="$(printf '%s\n' "${shard_cells_raw}" | paste -sd, -)"
	ifa_fault_path_apply_explicit_cells "${shard_csv}" || exit "$?"
fi

ifa_fault_shard_assign_groups 2 || exit 1
declare -a all_cells=() slot0_cells=() slot1_cells=()
while IFS= read -r c; do [[ -n "${c}" ]] && all_cells+=("${c}"); done < <(ifa_fault_shard_all_cells)

# A cell needs shared cell_baseline iff it is NOT in a baseline-led atomic group
# and is NOT cell_deltaretract or cell_impact_family.
declare -A family_scoped_cells=()
for g in "${IFA_FAULT_ATOMIC_GROUPS[@]}"; do
	# shellcheck disable=SC2086
	for m in ${g}; do family_scoped_cells["${m}"]=1; done
done

slot_needs_baseline() {
	local cell
	for cell in "$@"; do
		[[ "${cell}" == "cell_deltaretract" || "${cell}" == "cell_impact_family" ]] && continue
		[[ -n "${family_scoped_cells[${cell}]:-}" ]] && continue
		return 0
	done
	return 1
}

declare -a s0_nonbase=() s1_nonbase=()
for i in "${!ifa_fault_shard_groups[@]}"; do
	if ((ifa_fault_shard_group_shard[i] == 1)); then
		# shellcheck disable=SC2086
		for m in ${ifa_fault_shard_groups[i]}; do s0_nonbase+=("${m}"); done
	else
		# shellcheck disable=SC2086
		for m in ${ifa_fault_shard_groups[i]}; do s1_nonbase+=("${m}"); done
	fi
done

if [[ "${ifa_fault_include_baseline:-0}" -eq 1 ]]; then
	if [[ "${#s0_nonbase[@]}" -eq 0 ]] || slot_needs_baseline "${s0_nonbase[@]}"; then
		slot0_cells+=("${IFA_FAULT_SHARD_BASELINE_CELL}")
	fi
	if [[ "${#s1_nonbase[@]}" -gt 0 ]] && slot_needs_baseline "${s1_nonbase[@]}"; then
		slot1_cells+=("${IFA_FAULT_SHARD_BASELINE_CELL}")
	fi
fi
slot0_cells+=("${s0_nonbase[@]}")
slot1_cells+=("${s1_nonbase[@]}")

run_id="${IFA_TWO_STACKS_RUN_ID:-trial-$$-$(date +%s)}"
proj_1stack="eshu-ifa-trial-1s-${run_id}"
proj_2s_s0="eshu-ifa-trial-2s0-${run_id}"
proj_2s_s1="eshu-ifa-trial-2s1-${run_id}"

if [[ -z "${out_dir}" ]]; then
	out_dir="$(mktemp -d -t ifa-two-stacks-trial.XXXXXX)"
else
	mkdir -p "${out_dir}"
fi

join_csv() { local IFS=,; printf '%s' "$*"; }
all_csv="$(join_csv "${all_cells[@]}")"
slot0_csv="$(join_csv "${slot0_cells[@]}")"
slot1_csv="$(join_csv "${slot1_cells[@]}")"

if [[ "${dry_run}" -eq 1 ]]; then
	jq -n \
		--arg slice "${slice_label}" \
		--arg p1 "${proj_1stack}" --arg p20 "${proj_2s_s0}" --arg p21 "${proj_2s_s1}" \
		--arg s0_ports "${slot0_ports}" --arg s1_ports "${slot1_ports}" \
		--arg all_csv "${all_csv}" --arg s0_csv "${slot0_csv}" --arg s1_csv "${slot1_csv}" \
		--arg pg_sb "${pg_shared_buffers}" --arg heap "${neo4j_heap}" --arg pc "${neo4j_pagecache}" \
		'{
			dry_run: true,
			slice: $slice,
			projects: {one_stack: $p1, two_stack_slot0: $p20, two_stack_slot1: $p21},
			ports: {slot0: $s0_ports, slot1: $s1_ports},
			tuning: {pg_shared_buffers: $pg_sb, neo4j_heap: $heap, neo4j_pagecache: $pc},
			cells: {all: ($all_csv | split(",")), slot0: ($s0_csv | split(",")), slot1: ($s1_csv | split(","))}
		}' >"${out_dir}/dry-run-plan.json"
	cat "${out_dir}/dry-run-plan.json"
	exit 0
fi

: "${ESHU_DEPLOY_CHECKOUT:?ESHU_DEPLOY_CHECKOUT must point at an eshu-hq/eshu-deploy checkout}"
ifa_graph_backend_init || exit 2
compose_file="$(ifa_graph_compose_file "${ESHU_DEPLOY_CHECKOUT}")"
[[ -f "${compose_file}" ]] || { printf 'bench-ifa-two-stacks: missing compose file %s\n' "${compose_file}" >&2; exit 1; }

sampler_pid=""
cleanup_trial() {
	[[ -n "${sampler_pid}" ]] && kill "${sampler_pid}" >/dev/null 2>&1 || true
	local p
	for p in "${proj_1stack}" "${proj_2s_s0}" "${proj_2s_s1}"; do
		bash scripts/ci/compose.sh -p "${p}" -f "${compose_file}" -- down -v >/dev/null 2>&1 || true
	done
}
trap cleanup_trial EXIT

# Prebuild all 7 host binaries ONCE so both legs execute identical binaries.
prebuilt_bin="${out_dir}/prebuilt-bin"
prebuilt_tagged="${out_dir}/prebuilt-bin-fault"
mkdir -p "${prebuilt_bin}" "${prebuilt_tagged}"
printf '=== bench-ifa-two-stacks: building shared binaries ===\n'
for cmd in bootstrap-data-plane ifa projector reducer golden-corpus-gate bootstrap-index; do
	ifa_det_build_bin "${prebuilt_bin}" "${cmd}"
done
ifa_det_build_bin "${prebuilt_tagged}" reducer "ifafaultinjection"

start_telemetry_sampler() {
	local out_tsv="$1" iso_log="${2:-}"
	printf 'ts\tcpu_busy_pct\tcpu_iowait_pct\tmem_used_mib\tmem_avail_mib\tswap_used_mib\tdisk_io_util_pct\tdisk_rw_kib_s\tdocker_containers\n' >"${out_tsv}"
	(
		prev_total=0; prev_idle=0; prev_iowait=0; prev_io_ms=0; prev_sectors=0; prev_ts=0
		while true; do
			now="$(date +%s)"
			cpu_busy=""; cpu_iow=""; mem_used=""; mem_avail=""; swap_used=""; disk_util=""; disk_rw=""
			if [[ -r /proc/stat ]]; then
				read -r _ u n s id io irq sirq st _ </proc/stat
				total=$((u + n + s + id + io + irq + sirq + st))
				if ((prev_total > 0 && total > prev_total)); then
					dt=$((total - prev_total))
					cpu_busy="$(awk -v d="${dt}" -v didle="$((id - prev_idle))" -v dio="$((io - prev_iowait))" 'BEGIN { printf "%.1f", ((d - didle - dio) / d) * 100 }')"
					cpu_iow="$(awk -v d="${dt}" -v dio="$((io - prev_iowait))" 'BEGIN { printf "%.1f", (dio / d) * 100 }')"
				fi
				prev_total="${total}"; prev_idle="${id}"; prev_iowait="${io}"
			fi
			if [[ -r /proc/meminfo ]]; then
				eval "$(awk '
					/^MemTotal:/ { t=$2 } /^MemAvailable:/ { a=$2 }
					/^SwapTotal:/ { st=$2 } /^SwapFree:/ { sf=$2 }
					END { printf "mem_used=%.0f mem_avail=%.0f swap_used=%.0f", (t-a)/1024, a/1024, (st-sf)/1024 }
				' /proc/meminfo)"
			fi
			if [[ -r /proc/diskstats ]]; then
				read -r sectors io_ms < <(awk '$3 ~ /^(sd[a-z]|vd[a-z]|nvme[0-9]+n[0-9]+)$/ { s += $6 + $10; io += $13 } END { printf "%d %d\n", s+0, io+0 }' /proc/diskstats)
				if ((prev_ts > 0 && now > prev_ts)); then
					dt_s=$((now - prev_ts))
					disk_util="$(awk -v dio="$((io_ms - prev_io_ms))" -v dt="${dt_s}" 'BEGIN { u=(dio/(dt*1000))*100; if (u>100) u=100; printf "%.1f", u }')"
					disk_rw="$(awk -v ds="$((sectors - prev_sectors))" -v dt="${dt_s}" 'BEGIN { printf "%.1f", (ds * 512 / 1024) / dt }')"
				fi
				prev_sectors="${sectors}"; prev_io_ms="${io_ms}"
			fi
			dcount="$(docker ps -q 2>/dev/null | wc -l | tr -d '[:space:]')"
			printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' \
				"${now}" "${cpu_busy}" "${cpu_iow}" "${mem_used}" "${mem_avail}" "${swap_used}" "${disk_util}" "${disk_rw}" "${dcount}" >>"${out_tsv}"
			if [[ -n "${iso_log}" ]]; then
				c0="$(docker ps --filter "label=com.docker.compose.project=${proj_2s_s0}" -q 2>/dev/null | wc -l | tr -d '[:space:]')"
				c1="$(docker ps --filter "label=com.docker.compose.project=${proj_2s_s1}" -q 2>/dev/null | wc -l | tr -d '[:space:]')"
				if ((c0 > 0 && c1 > 0)); then
					printf 'SIMULTANEOUS ts=%s s0=%s s1=%s\n' "${now}" "${c0}" "${c1}" >>"${iso_log}"
					docker volume ls --filter "label=com.docker.compose.project=${proj_2s_s0}" --format 'VOL0={{.Name}}' >>"${iso_log}" 2>/dev/null || true
					docker volume ls --filter "label=com.docker.compose.project=${proj_2s_s1}" --format 'VOL1={{.Name}}' >>"${iso_log}" 2>/dev/null || true
					docker network ls --filter "label=com.docker.compose.project=${proj_2s_s0}" --format 'NET0={{.Name}}' >>"${iso_log}" 2>/dev/null || true
					docker network ls --filter "label=com.docker.compose.project=${proj_2s_s1}" --format 'NET1={{.Name}}' >>"${iso_log}" 2>/dev/null || true
				fi
			fi
			prev_ts="${now}"
			sleep 5
		done
	) &
	sampler_pid=$!
}

stop_telemetry_sampler() {
	if [[ -n "${sampler_pid}" ]]; then
		kill "${sampler_pid}" >/dev/null 2>&1 || true
		wait "${sampler_pid}" 2>/dev/null || true
		sampler_pid=""
	fi
}

run_gate_leg() {
	local proj="$1" pg_p="$2" bolt_p="$3" http_p="$4" csv="$5" log_path="$6"
	env \
		FAULT_COMPOSE_PROJECT="${proj}" \
		ESHU_POSTGRES_PORT="${pg_p}" \
		NEO4J_BOLT_PORT="${bolt_p}" \
		NEO4J_HTTP_PORT="${http_p}" \
		ESHU_PG_SHARED_BUFFERS="${pg_shared_buffers}" \
		ESHU_NEO4J_HEAP_INITIAL_SIZE="${neo4j_heap}" \
		ESHU_NEO4J_HEAP_MAX_SIZE="${neo4j_heap}" \
		ESHU_NEO4J_PAGECACHE_SIZE="${neo4j_pagecache}" \
		IFA_FAULT_PREBUILT_BIN_DIR="${prebuilt_bin}" \
		IFA_FAULT_PREBUILT_TAGGED_BIN_DIR="${prebuilt_tagged}" \
		bash "${repo_root}/scripts/verify/ifa-fault-injection.sh" --cells "${csv}" \
		>"${log_path}" 2>&1
}

# --- LEG A: 1-stack sequential ---
printf '=== Leg A: 1-stack sequential (%s, %d cells) ===\n' "${slice_label}" "${#all_cells[@]}"
start_telemetry_sampler "${out_dir}/telemetry-1stack.tsv"
t0="$(date +%s)"
one_stack_rc=0
run_gate_leg "${proj_1stack}" "${s0_pg}" "${s0_bolt}" "${s0_http}" "${all_csv}" "${out_dir}/leg-1stack.log" || one_stack_rc=$?
one_stack_wall=$(( $(date +%s) - t0 ))
stop_telemetry_sampler
printf 'Leg A done: wall=%ss rc=%s\n' "${one_stack_wall}" "${one_stack_rc}"

# --- LEG B: 2-stacks concurrent ---
printf '=== Leg B: 2-stacks concurrent (slot0=%d cells, slot1=%d cells) ===\n' "${#slot0_cells[@]}" "${#slot1_cells[@]}"
iso_raw="${out_dir}/isolation-probe.log"
: >"${iso_raw}"
start_telemetry_sampler "${out_dir}/telemetry-2stack.tsv" "${iso_raw}"
t0="$(date +%s)"
s0_t0="$(date +%s)"; s1_t0="${s0_t0}"
run_gate_leg "${proj_2s_s0}" "${s0_pg}" "${s0_bolt}" "${s0_http}" "${slot0_csv}" "${out_dir}/leg-2stack-slot0.log" &
pid_s0=$!
if [[ "${#slot1_cells[@]}" -gt 0 ]]; then
	run_gate_leg "${proj_2s_s1}" "${s1_pg}" "${s1_bolt}" "${s1_http}" "${slot1_csv}" "${out_dir}/leg-2stack-slot1.log" &
	pid_s1=$!
else
	: >"${out_dir}/leg-2stack-slot1.log"
	pid_s1=""
fi
s0_rc=0; wait "${pid_s0}" || s0_rc=$?
s0_wall=$(( $(date +%s) - s0_t0 ))
s1_rc=0; s1_wall=0
if [[ -n "${pid_s1}" ]]; then
	wait "${pid_s1}" || s1_rc=$?
	s1_wall=$(( $(date +%s) - s1_t0 ))
fi
two_stack_wall=$(( $(date +%s) - t0 ))
stop_telemetry_sampler
printf 'Leg B done: wall=%ss (slot0=%ss rc=%s, slot1=%ss rc=%s)\n' "${two_stack_wall}" "${s0_wall}" "${s0_rc}" "${s1_wall}" "${s1_rc}"

# Verify isolation and clean teardown.
leftover_c=0
for p in "${proj_1stack}" "${proj_2s_s0}" "${proj_2s_s1}"; do
	n_c="$(docker ps -a --filter "label=com.docker.compose.project=${p}" -q 2>/dev/null | wc -l | tr -d '[:space:]')"
	n_v="$(docker volume ls --filter "label=com.docker.compose.project=${p}" -q 2>/dev/null | wc -l | tr -d '[:space:]')"
	leftover_c=$((leftover_c + n_c + n_v))
done
sim_obs=false
rg --quiet '^SIMULTANEOUS ' "${iso_raw}" && sim_obs=true
v0="$(rg '^VOL0=' "${iso_raw}" | sed 's/^VOL0=//' | sort -u || true)"
v1="$(rg '^VOL1=' "${iso_raw}" | sed 's/^VOL1=//' | sort -u || true)"
n0="$(rg '^NET0=' "${iso_raw}" | sed 's/^NET0=//' | sort -u || true)"
n1="$(rg '^NET1=' "${iso_raw}" | sed 's/^NET1=//' | sort -u || true)"
overlap_v="$(comm -12 <(printf '%s\n' "${v0}") <(printf '%s\n' "${v1}") | rg -c '.' || true)"
overlap_n="$(comm -12 <(printf '%s\n' "${n0}") <(printf '%s\n' "${n1}") | rg -c '.' || true)"
overlap_total=$((overlap_v + overlap_n))
iso_pass=false
if [[ "${proj_2s_s0}" != "${proj_2s_s1}" && "${overlap_total}" -eq 0 && "${leftover_c}" -eq 0 ]]; then
	if [[ "${#slot1_cells[@]}" -eq 0 || "${sim_obs}" == "true" ]]; then
		iso_pass=true
	fi
fi
jq -n \
	--argjson passed "${iso_pass}" \
	--argjson simultaneous_observed "${sim_obs}" \
	--argjson overlap_count "${overlap_total}" \
	--argjson leftover_count "${leftover_c}" \
	--arg s0_proj "${proj_2s_s0}" --arg s1_proj "${proj_2s_s1}" \
	--arg s0_ports "${slot0_ports}" --arg s1_ports "${slot1_ports}" \
	'{passed:$passed, simultaneous_observed:$simultaneous_observed, overlap_count:$overlap_count, leftover_count:$leftover_count, slot0_project:$s0_proj, slot1_project:$s1_proj, slot0_ports:$s0_ports, slot1_ports:$s1_ports}' \
	>"${out_dir}/isolation-check.json"

host_os="$(uname -s)-$(uname -m)"
host_cpus="$(nproc 2>/dev/null || sysctl -n hw.ncpu 2>/dev/null || echo unknown)"
host_mem_mib="$(awk '/^MemTotal:/ {printf "%.0f", $2/1024}' /proc/meminfo 2>/dev/null || sysctl -n hw.memsize 2>/dev/null | awk '{printf "%.0f", $1/1048576}' || echo unknown)"
head_sha="$(git -C "${repo_root}" rev-parse HEAD 2>/dev/null || echo unknown)"

jq -n \
	--arg head_sha "${head_sha}" --arg host_os "${host_os}" --arg host_cpus "${host_cpus}" --arg host_mem_mib "${host_mem_mib}" \
	--arg slice_label "${slice_label}" --arg all_csv "${all_csv}" --arg s0_csv "${slot0_csv}" --arg s1_csv "${slot1_csv}" \
	--arg pg_sb "${pg_shared_buffers}" --arg heap "${neo4j_heap}" --arg pc "${neo4j_pagecache}" \
	--argjson one_stack_wall_s "${one_stack_wall}" --argjson one_stack_rc "${one_stack_rc}" \
	--argjson two_stack_wall_s "${two_stack_wall}" --argjson two_stack_slot0_wall_s "${s0_wall}" --argjson two_stack_slot1_wall_s "${s1_wall}" \
	--argjson two_stack_slot0_rc "${s0_rc}" --argjson two_stack_slot1_rc "${s1_rc}" \
	'{head_sha:$head_sha, host_os:$host_os, host_cpus:$host_cpus, host_mem_mib:$host_mem_mib, slice_label:$slice_label, all_cells:($all_csv|split(",")), slot0_cells:($s0_csv|split(",")), slot1_cells:(if $s1_csv=="" then [] else ($s1_csv|split(",")) end), pg_shared_buffers:$pg_sb, neo4j_heap:$heap, neo4j_pagecache:$pc, one_stack_wall_s:$one_stack_wall_s, one_stack_rc:$one_stack_rc, two_stack_wall_s:$two_stack_wall_s, two_stack_slot0_wall_s:$two_stack_slot0_wall_s, two_stack_slot1_wall_s:$two_stack_slot1_wall_s, two_stack_slot0_rc:$two_stack_slot0_rc, two_stack_slot1_rc:$two_stack_slot1_rc}' \
	>"${out_dir}/meta.json"

python3 "${repo_root}/scripts/lib/ifa_fault_two_stacks_report.py" \
	--meta "${out_dir}/meta.json" \
	--one-stack-log "${out_dir}/leg-1stack.log" \
	--two-stack-slot0-log "${out_dir}/leg-2stack-slot0.log" \
	--two-stack-slot1-log "${out_dir}/leg-2stack-slot1.log" \
	--telemetry-1stack "${out_dir}/telemetry-1stack.tsv" \
	--telemetry-2stack "${out_dir}/telemetry-2stack.tsv" \
	--isolation-json "${out_dir}/isolation-check.json" \
	--out-json "${out_dir}/report.json" \
	--out-md "${out_dir}/summary.md"

cat "${out_dir}/summary.md"
printf 'Trial artifacts: %s\n' "${out_dir}"
[[ "${one_stack_rc}" -eq 0 && "${s0_rc}" -eq 0 && "${s1_rc}" -eq 0 && "${iso_pass}" == "true" ]]
