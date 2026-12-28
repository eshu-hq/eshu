#!/usr/bin/env bash
# Runtime helpers for scripts/verify-graph-rebuild-from-facts.sh.

# queue_active_count includes every retrying work item until a worker moves it
# to a terminal status. A due retry still waits for the next worker poll;
# treating it as drained makes the residual check fail early.
queue_active_count() {
	psql_scalar "SELECT
	    (SELECT count(*) FROM fact_work_items WHERE status IN ('pending','claimed','running','retrying'))
	  + (SELECT count(*) FROM shared_projection_intents WHERE completed_at IS NULL);"
}

# wait_for_interrupt_point waits until a rebuild has produced graph output
# while work remains active, then records the node-presence sentinel in
# INTERRUPT_NODES and the active-work count in REMAINING. graph_scalar and
# queue_active_count are supplied by the caller.
# The bounded wait fails rather than claiming restart convergence from a kill
# that happened before projection began or after it already finished.
wait_for_interrupt_point() {
	local timeout_seconds="$1" attempt sentinel work
	if [[ ! "${timeout_seconds}" =~ ^[1-9][0-9]*$ ]]; then
		echo "Interrupt wait timeout must be a positive integer (got ${timeout_seconds})." >&2
		return 1
	fi

	for ((attempt = 1; attempt <= timeout_seconds; attempt++)); do
		# Do not use a whole-graph count or a computed numeric projection here.
		# On the retired NornicDB backend an empty result came back for both
		# shapes while label identity queries returned thousands of nodes.
		# A bounded label probe is sufficient: interruption needs to prove
		# that projection started, not count the partial graph exactly.
		sentinel="$(graph_scalar 'MATCH (n) RETURN labels(n)[0] AS present LIMIT 1')"
		work="$(queue_active_count)"
		if [[ -n "${sentinel}" && "${sentinel}" != "0" && "${work}" =~ ^[0-9]+$ ]] \
			&& ((work > 0)); then
			INTERRUPT_NODES="${sentinel}"
			REMAINING="${work}"
			return 0
		fi
		sleep 1
	done

	echo "Timed out waiting for an in-progress rebuild checkpoint " \
		"(last sample: node_sentinel=${sentinel:-unknown}, active_work=${work:-unknown})." >&2
	return 1
}

# enqueue_rebuild_then_start_workers preserves the recovery transaction's
# in-flight reducer fence. request_rebuild must run while projection workers are
# stopped; only an accepted durable enqueue may release them.
enqueue_rebuild_then_start_workers() {
	local idempotency_key="$1" enqueued
	enqueued="$(request_rebuild "${idempotency_key}")" || return $?
	start_services || return $?
	printf '%s\n' "${enqueued}"
}

# assert_identity_snapshot_sane refuses snapshots whose identities are empty,
# null, or only concatenation separators. Such keys can compare equal while
# proving nothing. The patterns are anchored so legitimate names such as
# null_resource.network_placeholder remain valid.
assert_identity_snapshot_sane() {
	local out_dir="$1"
	local nodes_total edges_total nodes_bad edges_bad

	nodes_total="$(wc -l <"$out_dir/nodes.txt" | tr -d ' ')"
	edges_total="$(wc -l <"$out_dir/edges.txt" | tr -d ' ')"
	if [[ "$nodes_total" == "0" ]]; then
		echo "Refusing to compare: node identity snapshot is empty." >&2
		return 1
	fi
	if [[ "$edges_total" == "0" ]]; then
		echo "Refusing to compare: edge identity snapshot is empty." >&2
		return 1
	fi

	nodes_bad="$(rg -c '^\s*$|^null$|\|null$|^[A-Za-z_][A-Za-z0-9_]*\|+$' "$out_dir/nodes.txt" 2>/dev/null || true)"
	edges_bad="$(rg -c '^\s*$|^null$|^\|{6}|\|{6}$' "$out_dir/edges.txt" 2>/dev/null || true)"
	if [[ -n "$nodes_bad" && "$nodes_bad" != "0" ]] || [[ -n "$edges_bad" && "$edges_bad" != "0" ]]; then
		echo "Refusing to compare: ${nodes_bad:-0} node and ${edges_bad:-0} edge identity lines are" \
			"blank, null, or nothing but separators." >&2
		return 1
	fi
	echo "Identity snapshot checked: $nodes_total node and $edges_total edge keys, all distinguishing."
}

# graph_pairs runs a two-column key/count query and emits key=count lines.
graph_pairs() {
	local statement="$1" prefix="$2"
	curl -fsS -u "neo4j:${ESHU_NEO4J_PASSWORD:-change-me}" \
		-H 'Content-Type: application/json' \
		-d "$(jq -nc --arg s "$statement" '{statements:[{statement:$s}]}')" \
		"${GRAPH_BASE}/db/neo4j/tx/commit" \
		| jq -r --arg p "$prefix" '.results[0].data[] | "\($p)\(.row[0])=\(.row[1])"'
}

# snapshot_counts records readable totals. Identity sets remain authoritative.
snapshot_counts() {
	local out_file="$1"
	{
		echo "total_nodes=$(graph_scalar 'MATCH (n) RETURN count(n) AS c')"
		echo "total_rels=$(graph_scalar 'MATCH ()-[r]->() RETURN count(r) AS c')"
		graph_pairs 'MATCH (n) UNWIND labels(n) AS l RETURN l AS k, count(*) AS c ORDER BY l' 'label:'
		graph_pairs 'MATCH ()-[r]->() RETURN type(r) AS k, count(*) AS c ORDER BY k' 'rel:'
	} >"$out_file"
}

# node_identity_expr builds the union identity shared by node and edge scans.
node_identity_expr() {
	local v="$1"
	printf "coalesce(%s.uid, %s.id, %s.ref, %s.locator, '') + '|' + coalesce(%s.name,'') + '|' + coalesce(%s.path,'') + '|' + coalesce(%s.repo_id,'') + '|' + coalesce(%s.lang,'')" \
		"$v" "$v" "$v" "$v" "$v" "$v" "$v" "$v"
}

# graph_lines runs a single-column query and emits one raw line per row.
graph_lines() {
	curl -fsS -u "neo4j:${ESHU_NEO4J_PASSWORD:-change-me}" \
		-H 'Content-Type: application/json' \
		-d "$(jq -nc --arg s "$1" '{statements:[{statement:$s}]}')" \
		"${GRAPH_BASE}/db/neo4j/tx/commit" \
		| jq -r '.results[0].data[] | .row[0] // ""'
}

# snapshot_sets writes every node and edge identity, preserving duplicates so
# multiplicity remains part of the comparison. Nodes are queried one label at a
# time because the retired NornicDB backend returned null when an
# UNWIND-produced label was concatenated, and bare labels are validated
# before interpolation.
snapshot_sets() {
	local out_dir="$1"
	mkdir -p "$out_dir"

	local node_expr edge_expr label
	node_expr="$(node_identity_expr n)"
	: >"$out_dir/nodes.txt"
	while IFS= read -r label; do
		[[ -n "$label" ]] || continue
		if [[ ! "$label" =~ ^[A-Za-z_][A-Za-z0-9_]*$ ]]; then
			echo "Refusing to compare: node label '$label' needs quoting, which the snapshot comparison does not support." >&2
			return 1
		fi
		graph_lines "MATCH (n:${label}) RETURN ${node_expr} AS k ORDER BY k" \
			| sed "s|^|${label}\||" >>"$out_dir/nodes.txt"
	done < <(graph_lines 'MATCH (n) UNWIND labels(n) AS l RETURN l AS k, count(*) AS c ORDER BY l')
	sort -o "$out_dir/nodes.txt" "$out_dir/nodes.txt"

	edge_expr="$(node_identity_expr a) + '||' + type(r) + '||' + $(node_identity_expr b)"
	graph_lines "MATCH (a)-[r]->(b) RETURN ${edge_expr} AS k ORDER BY k" \
		| sort >"$out_dir/edges.txt"

	assert_identity_snapshot_sane "$out_dir"
}

# compare_sets reports the bidirectional identity difference. Callers invoke it
# in an OR-list, so every command that could make a false empty diff is checked.
compare_sets() {
	local before="$1" after="$2" label="$3" failed=0 kind
	for kind in nodes edges; do
		if ! comm -23 "$before/$kind.txt" "$after/$kind.txt" >"$TMP_DIR/$kind.missing" ||
			! comm -13 "$before/$kind.txt" "$after/$kind.txt" >"$TMP_DIR/$kind.extra"; then
			echo "$label: could not diff $kind identities; treating as a failure rather than a match" >&2
			return 1
		fi
		local missing extra
		missing="$(wc -l <"$TMP_DIR/$kind.missing" | tr -d ' ')"
		extra="$(wc -l <"$TMP_DIR/$kind.extra" | tr -d ' ')"
		if [[ "$missing" == "0" && "$extra" == "0" ]]; then
			echo "$label: $kind set difference 0/0."
			continue
		fi
		failed=1
		echo "$label: $kind differ from the pre-wipe snapshot: $missing missing, $extra extra" >&2
		echo "  missing (in pre-wipe, absent after rebuild), first 25:" >&2
		sed -n '1,25p' "$TMP_DIR/$kind.missing" | sed 's/^/    /' >&2
		echo "  extra (absent before, present after rebuild), first 25:" >&2
		sed -n '1,25p' "$TMP_DIR/$kind.extra" | sed 's/^/    /' >&2
	done
	return "$failed"
}

# reapply_graph_schema runs schema bootstrap with the marker override. Without
# it the run is a no-op: the "applied" marker is a Postgres row, Postgres was
# preserved, and bootstrap would return before opening a graph connection,
# leaving the rebuild to write into a backend with no indexes or constraints.
#
# The migrate container is recreated with --no-deps: a plain `up` re-resolves
# depends_on and restarts the exited bootstrap-index one-shot, whose restart
# reopens reducer work and backfills evidence facts into the wiped graph --
# rows the rebuild command under test never issued (#6184 runs 5-6).
reapply_graph_schema() {
	echo "Reapplying graph schema with ESHU_GRAPH_SCHEMA_FORCE_REAPPLY=true..."
	"${COMPOSE_CMD[@]}" rm -sf db-migrate >/dev/null 2>&1 || true
	ESHU_GRAPH_SCHEMA_FORCE_REAPPLY=true "${COMPOSE_CMD[@]}" up -d --no-deps db-migrate >/dev/null
	wait_for_service_exit db-migrate 600

	if ! "${COMPOSE_CMD[@]}" logs db-migrate 2>&1 | rg -q 'bootstrap.graph.applied'; then
		echo "Schema bootstrap did not apply graph schema. The marker override did not take effect:" >&2
		"${COMPOSE_CMD[@]}" logs --tail=50 db-migrate >&2
		return 1
	fi
	echo "Graph schema applied."
}

# bootstrap_container_started_at prints the bootstrap-index container's start
# timestamp. A restart is the same container started again, so the identity pin
# must be the start timestamp, not the container id (which survives a restart).
bootstrap_container_started_at() {
	local container
	container="$("${COMPOSE_CMD[@]}" ps -a -q bootstrap-index | tr -d '\r')"
	if [[ -z "$container" ]]; then
		return 1
	fi
	docker inspect --format='{{.State.StartedAt}}' "$container" | tr -d '\r'
}

# record_bootstrap_container pins the bootstrap-index start timestamp once its
# initial indexing run has exited. BOOTSTRAP_STARTED_AT carries the pin.
record_bootstrap_container() {
	BOOTSTRAP_STARTED_AT="$(bootstrap_container_started_at)" || return $?
	if [[ -z "$BOOTSTRAP_STARTED_AT" ]]; then
		echo "Could not resolve the bootstrap-index container start timestamp" >&2
		return 1
	fi
}

# assert_bootstrap_container_unchanged fails when bootstrap-index started again
# after the pin. Its restart reopens reducer work and backfills facts, so a
# changed pin means the graph was not rebuilt from facts by the command under
# test; fail loudly instead of reporting the injected rows as rebuild drift.
assert_bootstrap_container_unchanged() {
	local current
	if [[ -z "${BOOTSTRAP_STARTED_AT:-}" ]]; then
		echo "Bootstrap container start was never recorded; refusing to compare snapshots" >&2
		return 1
	fi
	current="$(bootstrap_container_started_at)" || {
		echo "Could not resolve the bootstrap-index container start timestamp" >&2
		return 1
	}
	if [[ "$current" != "$BOOTSTRAP_STARTED_AT" ]]; then
		echo "bootstrap-index restarted outside the rebuild command under test; its restart reopens reducer work and backfills facts, so the graph was not rebuilt from facts by the command under test" >&2
		return 1
	fi
}

# start_existing_containers starts existing containers by daemon id without
# resolving Compose dependencies. `docker compose start` is not usable here:
# v5 starts the stopped dependency closure, including the bootstrap-index
# one-shot (a stopped completed-dependency is still started), whose restart
# reopens reducer work and backfills facts the rebuild command never issued
# (#6184 run 7). `ps -a -q` only lists, stopped writers included (run 8);
# `docker start` only starts.
start_existing_containers() {
	local ids id_list
	ids="$("${COMPOSE_CMD[@]}" ps -a -q "$@" | tr -d '\r')"
	if [[ -z "$ids" ]]; then
		echo "No containers to start for: $*" >&2
		return 1
	fi
	# shellcheck disable=SC2206
	id_list=($ids)
	docker start "${id_list[@]}" >/dev/null
}

# start_services restarts the stopped writers without resolving dependencies
# (see start_existing_containers). `ingester` declares depends_on
# bootstrap-index: service_completed_successfully, and any resolving restart
# would re-run that one-shot: it would re-index the corpus and re-project it,
# which both contaminates the rebuild timing and means the graph was not
# rebuilt from facts by the command under test.
start_services() {
	start_existing_containers "${GRAPH_WRITERS[@]}" || return $?
	wait_for_http "${API_BASE}/health" 120
	assert_bootstrap_index_stopped
}

# start_recovery_api starts only the HTTP control plane. Projection workers stay
# stopped until request_rebuild has durably reset and enqueued the generation
# set, eliminating their claim race with the recovery transaction's in-flight
# reducer fence.
start_recovery_api() {
	start_existing_containers eshu || return $?
	wait_for_http "${API_BASE}/health" 120
	assert_bootstrap_index_stopped
}

assert_bootstrap_index_stopped() {
	local bootstrap_state
	bootstrap_state="$(docker inspect --format='{{.State.Status}}' \
		"$("${COMPOSE_CMD[@]}" ps -a -q bootstrap-index)")"
	if [[ "$bootstrap_state" != "exited" ]]; then
		echo "bootstrap-index is $bootstrap_state, expected exited: it restarted and would re-index the corpus, so the rebuild would not be measuring rebuild-from-facts" >&2
		return 1
	fi
}
