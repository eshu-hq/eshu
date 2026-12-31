#!/usr/bin/env bash
#
# golden-corpus-query-shell-cases.sh — query-truth shell cases for
# scripts/tests/test-verify-golden-corpus-gate.sh.
#
# Sourced by that mirror and by nothing else; it calls the mirror's fail()
# and shares its require_in/require/require_in_region/require_invocation
# helpers from golden-corpus-mirror-matcher.sh.

query_shell_lib="${repo_root}/scripts/lib/golden-corpus-query-shell.sh"
[[ -f "${query_shell_lib}" ]] || fail "missing query shell lib: ${query_shell_lib}"
bash -n "${query_shell_lib}" || fail "golden-corpus-query-shell.sh has a syntax error"
query_shell_host_helpers="${repo_root}/scripts/lib/golden-corpus-host-helpers.sh"
[[ -f "${query_shell_host_helpers}" ]] || fail "missing host helpers lib: ${query_shell_host_helpers}"

require "query shell lib source" "golden-corpus-query-shell.sh"
require_invocation "query shell build invocation" "build_query_shell"
require_invocation "query truth entry point" "start_api_with_winners_resweep"
require_in "entry point delegates to query shell" "${query_shell_host_helpers}" 'start_query_shell'

# The orchestrator must delegate query-shell build/start to the extracted lib
# and must never reference the retired local-api binary.
if rg --quiet -- '^build_bin api$' "${script}"; then
	fail "orchestrator must not build api inline (use build_query_shell)"
fi
if rg --quiet -- 'eshu-local-api' "${script}" "${query_shell_lib}" "${query_shell_host_helpers}"; then
	fail "golden-corpus query shell must not reference retired eshu-local-api (#13260)"
fi

require_in_region "build gates on neo4j" "${query_shell_lib}" \
	'/^build_query_shell/,/^}/' '"${ESHU_GRAPH_BACKEND}" != "neo4j"'
require_in_region "start gates on neo4j" "${query_shell_lib}" \
	'/^start_query_shell/,/^}/' '"${ESHU_GRAPH_BACKEND}" != "neo4j"'
require_in "satellite shell build" "${query_shell_lib}" 'build_bin api'
require_in "satellite shell start" "${query_shell_lib}" '"${bin_dir}/eshu-api"'
require_in "satellite readyz names the shell" "${query_shell_lib}" 'eshu-api /readyz never returned'
require_in "host helper builds satellite api" "${query_shell_host_helpers}" 'build_satellite_api_bin() {'

query_shell_cases_completed=1
