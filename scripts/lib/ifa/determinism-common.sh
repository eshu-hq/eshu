#!/usr/bin/env bash
# Shared helpers for Ifá P3 (#4396) Docker-backed determinism verifiers:
# building host binaries, waiting for the Postgres + graph-backend Compose
# backends, querying Postgres (compose or --no-compose), and starting/
# tracking background host processes. Extracted so
# scripts/verify/ifa-determinism.sh (the N-cell graph-determinism matrix,
# slice 5) does not reimplement the same build/wait/pg/start_bg idiom
# scripts/verify/ifa-replay-drive.sh (slice 2) and
# scripts/verify/ifa-dead-letter-determinism.sh (slice 4) each already prove
# standalone.
#
# This file is a plain function library, not a script: it deliberately does
# NOT set `set -euo pipefail` (sourcing it would rebind the caller's shell
# options). The calling script owns strict mode, its own log/die helpers, and
# its own exit trap. Every function here returns a non-zero status and prints
# its own diagnostic to stderr on failure; callers decide whether to `die`.
#
# Not sourced by scripts/verify/ifa-replay-drive.sh or
# scripts/verify/ifa-dead-letter-determinism.sh: those slice 2/4 scripts stay
# exactly as already proven. scripts/verify/ifa-determinism.sh (slice 5, plus
# its own --teeth mode from slice 6) and scripts/verify-ifa-dead-letter-
# matrix.sh (slice 6's failure-path determinism leg) both source this file.

# #9066: cgo needs -std=gnu17 on GCC 15 + glibc 2.43; see cgo-cflags.sh.
# shellcheck source=scripts/lib/common/cgo-cflags.sh
# (The literal scripts/ path lets the ci-gates trigger walk see this dependency.)
source "$(dirname "${BASH_SOURCE[0]}")/../../../scripts/lib/common/cgo-cflags.sh"
# Graph-backend selection (Neo4j by default; see ifa_graph_backend.sh).
# shellcheck source=scripts/lib/ifa/graph-backend.sh
source "$(dirname "${BASH_SOURCE[0]}")/graph-backend.sh"

# ifa_det_build_bin builds cmd/<cmd> into <bin_dir>/eshu-<cmd> with cgo
# enabled (the graph drivers' build needs cgo), from go/tools when the
# command lives in the nested tools module and from go otherwise. An
# optional third argument
# names one or more comma-separated Go build tags (passed to `go build
# -tags`); the default (omitted or empty) builds exactly what every normal
# and CI build links. verify-ifa-determinism.sh's own --teeth mode is the
# only caller that ever passes a non-empty tags argument (build_tags=
# ifadeterminismteeth), to compile in the build-tag-gated deliberately
# non-idempotent CloudResource write (go/internal/reducer/gcp_resource_
# materialization_teeth.go, go/internal/storage/cypher/cloud_resource_node_
# writer_teeth.go) that lets --teeth prove the matrix catches a real
# non-idempotent write. Returns non-zero on build failure; the caller's own
# `go build` stderr already explains why.
ifa_det_build_bin() {
	local bin_dir="$1" cmd="$2" tags="${3:-}"
	eshu_export_cgo_cflags
	local tag_args=()
	if [[ -n "${tags}" ]]; then
		tag_args=(-tags "${tags}")
	fi
	# ${tag_args[@]+"${tag_args[@]}"} — NOT "${tag_args[@]}" and NOT
	# "${tag_args[@]:-}". Two hazards this idiom navigates:
	#   1. Bare "${tag_args[@]}" under `set -u` aborts on macOS's bundled bash 3.2
	#      when the array is empty ("unbound variable"). The caller's
	#      `trap cleanup EXIT` then reads a fresh 0 from its own `local status=$?`
	#      builtin, not this aborted command's status, so the matrix script would
	#      exit 0 on a real build crash (a false pass).
	#   2. "${tag_args[@]:-}" avoids the abort but expands an EMPTY array to a
	#      single empty-string argument on every bash version, so the normal
	#      (no-tags) build becomes `go build "" -o ...` — go then rejects the ""
	#      package and the build fails on CI too.
	# The `[@]+word` form expands to nothing when the array is empty and to the
	# quoted elements when it is not, identically on bash 3.2 and >=4.4.
	local mod_dir=go
	if [[ -d "go/tools/cmd/${cmd}" ]]; then
		mod_dir=go/tools
	fi
	CGO_ENABLED=1 go -C "${mod_dir}" build ${tag_args[@]+"${tag_args[@]}"} -o "${bin_dir}/eshu-${cmd}" "./cmd/${cmd}"
}

# ifa_det_start_bg starts "$@" as a background process, redirecting its
# stdout/stderr to <log_dir>/<name>.log, appends its PID to the caller's
# global `bg_pids` array (so the caller's own exit trap can reap it), and
# stores the PID in the variable named by pidvar via `printf -v` — required
# because `local pid=$!` inside this function would otherwise be invisible to
# the caller's shell once this function returns. It also appends "pid=name" to
# ifa_det_bg_labels, so a caller can tell which tracked PID was a reducer after
# bash has reaped it (a dead child leaves no process entry to inspect).
ifa_det_start_bg() {
	local log_dir="$1" name="$2" pidvar="$3"
	shift 3
	"$@" >"${log_dir}/${name}.log" 2>&1 &
	local pid=$!
	bg_pids+=("${pid}")
	ifa_det_bg_labels+=("${pid}=${name}")
	printf -v "${pidvar}" '%s' "${pid}"
}

# ifa_det_start_pre_maintenance_reducer starts eshu-reducer with its automatic
# incremental relationship maintenance loops disabled ONLY so the explicit
# pre-maintenance cells isolate the closed readiness gate before bootstrap-index
# runs (#11942 Stage 2B). Post-maintenance drains and the targeted
# production-default convergence cell (ifa_deployable_unit_live_run_incremental_default_cell)
# run with unmodified production defaults enabled.
ifa_det_start_pre_maintenance_reducer() {
	local log_dir="$1" name="$2" pidvar="$3" bin_path="$4"
	ifa_det_start_bg "${log_dir}" "${name}" "${pidvar}" \
		env \
		"ESHU_ACTIVATION_OBLIGATION_CONSUMER_ENABLED=false" \
		"ESHU_PRODUCER_ACTIVATION_CONSUMER_ENABLED=false" \
		"ESHU_RELATIONSHIP_BACKSTOP_ENABLED=false" \
		"${bin_path}"
}

# ifa_det_untrack_bg_pid removes a joined process from the caller's bg_pids
# ownership set. Once wait has reaped a child, its numeric PID can be reused by
# the OS; leaving it tracked lets a later teardown signal an unrelated process.
ifa_det_untrack_bg_pid() {
	local joined_pid="$1" pid
	local retained=()
	for pid in "${bg_pids[@]:-}"; do
		[[ -n "${pid}" && "${pid}" != "${joined_pid}" ]] && retained+=("${pid}")
	done
	if [[ "${#retained[@]}" -eq 0 ]]; then
		bg_pids=()
	else
		bg_pids=("${retained[@]}")
	fi
}

# ifa_det_stop_join_untrack_bg_pid stops one caller-owned child, waits until
# the shell has reaped it, then removes its numeric PID from bg_pids before a
# replacement process can be started. Joining before untracking prevents a
# reused PID from being signaled by later teardown. The signal defaults to TERM;
# kill/reclaim fault cells pass KILL because abrupt death is their test seam.
ifa_det_stop_join_untrack_bg_pid() {
	local pid="$1" signal="${2:-TERM}" tracked_pid owned=0 wait_rc=0
	[[ "${pid}" =~ ^[1-9][0-9]*$ ]] || {
		printf 'ifa_det_stop_join_untrack_bg_pid: invalid PID %q\n' "${pid}" >&2
		return 1
	}
	case "${signal}" in
	TERM | KILL) ;;
	*)
		printf 'ifa_det_stop_join_untrack_bg_pid: unsupported signal %q\n' "${signal}" >&2
		return 1
		;;
	esac
	for tracked_pid in "${bg_pids[@]:-}"; do
		[[ "${tracked_pid}" != "${pid}" ]] || owned=1
	done
	if [[ "${owned}" -ne 1 ]]; then
		printf 'ifa_det_stop_join_untrack_bg_pid: PID %s is not in the caller ownership set\n' "${pid}" >&2
		return 1
	fi
	if kill -0 "${pid}" >/dev/null 2>&1; then
		kill -s "${signal}" "${pid}" >/dev/null 2>&1 || {
			printf 'ifa_det_stop_join_untrack_bg_pid: failed to deliver %s to owned PID %s\n' \
				"${signal}" "${pid}" >&2
			return 1
		}
	elif [[ "${signal}" == "KILL" ]]; then
		printf 'ifa_det_stop_join_untrack_bg_pid: owned PID %s was not live for required KILL injection\n' \
			"${pid}" >&2
		return 1
	fi
	wait "${pid}" 2>/dev/null || wait_rc=$?
	if [[ "${wait_rc}" -eq 127 ]]; then
		printf 'ifa_det_stop_join_untrack_bg_pid: PID %s is not a joinable child\n' "${pid}" >&2
		return 1
	fi
	# A signal-terminated child makes wait non-zero; it is still conclusively
	# joined. TERM cleanup may also join an already-exited owned child without a
	# new signal; KILL fault injection requires a live target above. Only a
	# conclusive join permits ownership cleanup.
	ifa_det_untrack_bg_pid "${pid}"
}

# ifa_det_pg runs a single-value SQL query against the stack's Postgres,
# working in both compose mode (via the postgres container) and --no-compose
# mode (via a local psql client against dsn).
#
# Args: compose_project use_compose dsn sql [compose_file=$IFA_GRAPH_COMPOSE_FILE, else docker-compose.neo4j.yml]
#
# Stdout is streamed straight through unbuffered, byte-identical to the
# pre-existing behavior, on both the success and the failure path -- callers
# that pipe it (e.g. `| tr -d '[:space:]'`) see no change. Stderr used to be
# discarded unconditionally (`2>/dev/null`), which meant every non-zero exit
# was unrecoverable: the caller learned a query failed but never why. Stderr
# is now captured to a temp file and, only when psql exits non-zero, echoed
# to this function's own stderr before returning that same exit code --
# nothing is added to the success path (#5993 fault-injection review: a
# `duplicate-delivery` cell failure in ifa_fault_redeliver_succeeded could not
# be diagnosed past "exited non-zero" because this swallow made the actual
# psql error text unrecoverable).
ifa_det_pg() {
	local compose_project="$1" use_compose="$2" dsn="$3" sql="$4"
	local compose_file="${5:-${IFA_GRAPH_COMPOSE_FILE:-docker-compose.neo4j.yml}}"
	local errfile rc
	errfile="$(mktemp)"
	if [[ "${use_compose}" -eq 1 ]]; then
		bash scripts/ci/compose.sh -p "${compose_project}" -f "${compose_file}" -- exec -T postgres \
			psql -U eshu -d eshu -tA -c "${sql}" 2>"${errfile}"
		rc=$?
	else
		command -v psql >/dev/null 2>&1 || {
			echo "ifa_det_pg: psql client required in --no-compose mode" >&2
			rm -f "${errfile}"
			return 1
		}
		psql "${dsn}" -tA -c "${sql}" 2>"${errfile}"
		rc=$?
	fi
	if [[ ${rc} -ne 0 && -s "${errfile}" ]]; then
		echo "ifa_det_pg: psql failed (exit ${rc}): $(cat "${errfile}")" >&2
	fi
	rm -f "${errfile}"
	return "${rc}"
}

# ifa_det_wait_for_backends polls the compose project's graph-backend (Neo4j by
# default, see ifa_graph_backend.sh) + postgres containers (over their
# in-container ports, not the host-mapped ones — the health checks run via
# `docker compose exec`, so they never see the host port remapping) until both
# report ready, or returns non-zero after the ~120s budget (60 iterations * 2s).
#
# Args: compose_project [compose_file=$IFA_GRAPH_COMPOSE_FILE, else docker-compose.neo4j.yml]
ifa_det_wait_for_backends() {
	local compose_project="$1"
	local compose_file="${2:-${IFA_GRAPH_COMPOSE_FILE:-docker-compose.neo4j.yml}}"
	local _
	ifa_graph_backend_init || return 1
	for _ in $(seq 1 60); do
		if ifa_graph_probe "${compose_project}" "${compose_file}" &&
			bash scripts/ci/compose.sh -p "${compose_project}" -f "${compose_file}" -- exec -T postgres \
				pg_isready -U eshu -d eshu >/dev/null 2>&1; then
			return 0
		fi
		sleep 2
	done
	echo "ifa_det_wait_for_backends: Postgres + ${IFA_GRAPH_LABEL} did not become ready within budget" >&2
	return 1
}

# ifa_det_run_n_loop_maintenance_pass runs the corpus-wide bootstrap-index
# maintenance pass for one shared N-loop cell: the symbol-runtime trio's
# deployment_mapping followup needs backward evidence before its cross-repo
# resolution activates, and the workload write gates on that activation
# (#6184), so the strict N-loop drain stalls without it. Same pass the
# dedicated family cells run; the memo gate keeps repeat passes cheap.
ifa_det_run_n_loop_maintenance_pass() {
	local n="$1" bin_dir="$2" log_dir="$3"
	ifa_repo_dependency_live_run_maintenance_pass "determinism-n${n}" "${bin_dir}" "${log_dir}" \
		|| die "N=${n}: bootstrap-index maintenance pass failed"
}

# ifa_det_drain_dump_queries lists the Postgres state a failed drain dumps
# (#11228), one "title<TAB>sql" pair per line: every scope generation with
# its lifecycle stamps, every parked reducer wait, and every non-terminal
# work item. A stuck generation_active wait is only diagnosable with all
# three: whether the generation activated, when the wait parked, and what
# the queue row's horizon is.
ifa_det_drain_dump_queries() {
	printf '%s\t%s\n' \
		"scope_generations" \
		"SELECT scope_id, generation_id, status, ingested_at, activated_at, superseded_at FROM scope_generations ORDER BY scope_id, ingested_at;" \
		"reducer_waiting_items" \
		"SELECT work_item_id, waits_for_kind, waits_for_key, failure_class, first_deferred_at, updated_at FROM reducer_waiting_items ORDER BY first_deferred_at;" \
		"fact_work_items (non-terminal)" \
		"SELECT stage, domain, scope_id, generation_id, status, attempt_count, failure_class, visible_at, updated_at FROM fact_work_items WHERE status NOT IN ('succeeded', 'superseded') ORDER BY stage, domain, scope_id;"
}

# ifa_det_dump_drain_failure prints the queue and generation state and the
# FULL projector and reducer logs of one cell whose drain did not converge
# (#11228). A `tail -30` hid the projector Ack of the stuck scope in run
# 44992661362, so a lost wake could only be inferred, not observed. Every
# section prints even when a query fails, and the function always returns 0:
# the caller dies with its own message right after.
#
# Args: label compose_project use_compose dsn compose_file log_dir
#       reducer_log_name projector_log_name
ifa_det_dump_drain_failure() {
	local label="$1" compose_project="$2" use_compose="$3" dsn="$4" compose_file="$5" log_dir="$6"
	local reducer_log="${log_dir}/$7.log" projector_log="${log_dir}/$8.log"
	local title sql
	while IFS=$'\t' read -r title sql; do
		printf '\n=== %s: drain failure dump: %s ===\n' "${label}" "${title}" >&2
		ifa_det_pg "${compose_project}" "${use_compose}" "${dsn}" "${sql}" "${compose_file}" >&2 \
			|| printf '%s: query for %s failed\n' "${label}" "${title}" >&2
	done < <(ifa_det_drain_dump_queries)
	local log_file
	for log_file in "${reducer_log}" "${projector_log}"; do
		printf '\n=== %s: drain failure dump: full log %s ===\n' "${label}" "${log_file##*/}" >&2
		cat "${log_file}" >&2 || printf '%s: log %s unreadable\n' "${label}" "${log_file}" >&2
	done
	return 0
}
