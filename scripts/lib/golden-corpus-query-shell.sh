#!/usr/bin/env bash
#
# golden-corpus-query-shell.sh — query-truth shell for the golden corpus gate
# orchestrator (scripts/verify-golden-corpus-gate.sh).
#
# After #13260 stripped the HTTP query mux from go/cmd/core-api and retired
# the legacy local API shell, query truth runs through the pinned eshu-api
# satellite against Neo4j. Non-Neo4j backends fail closed.
#
# Requires (set by the orchestrator before either helper runs): bin_dir,
# log_dir, ESHU_GRAPH_BACKEND, GATE_API_PORT, and build_bin/start_bg/
# wait_for_gate_http plus the die()/log() functions.

build_query_shell() {
	if [[ "${ESHU_GRAPH_BACKEND}" != "neo4j" ]]; then
		die "golden-corpus query shell requires ESHU_GRAPH_BACKEND=neo4j (got ${ESHU_GRAPH_BACKEND:-unset})"
	fi
	build_bin api
}

start_query_shell() {
	if [[ "${ESHU_GRAPH_BACKEND}" != "neo4j" ]]; then
		die "golden-corpus query shell requires ESHU_GRAPH_BACKEND=neo4j (got ${ESHU_GRAPH_BACKEND:-unset})"
	fi
	log "start eshu-api satellite for query truth"
	start_bg api api_pid "${bin_dir}/eshu-api" --addr=":${GATE_API_PORT}"
	wait_for_gate_http "eshu-api /readyz never returned on port ${GATE_API_PORT}" "http://localhost:${GATE_API_PORT}/readyz" "api"
}
