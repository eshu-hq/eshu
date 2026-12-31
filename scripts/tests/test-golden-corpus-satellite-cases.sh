#!/usr/bin/env bash
# Satellite MCP binary cases for the B-7 gate mirror test (#9670).
# This file is sourced by scripts/tests/test-verify-golden-corpus-gate.sh after its
# matcher helpers and shared paths are initialized; it needs require_in,
# host_helpers_lib, and script from that caller.
#
# The in-tree go/cmd/mcp-server is gone: the host build must route mcp-server
# to the pinned satellite clone, or the gate dies at
# `stat go/cmd/mcp-server`. A silent revert reopens every MCP-backed leg
# (corpus-gate x2, differential x5, latency-gate).
require_in "satellite mcp-server build route" "${host_helpers_lib}" "build_satellite_bin() {"
require_in "satellite mcp-server clone pin" "${host_helpers_lib}" "eshu-hq/eshu-mcp.git"
require_in "satellite mcp-server release pin" "${host_helpers_lib}" ': "${ESHU_MCP_REF:=v0.3.1}"'
# The satellite honors the same ESHU_MCP_* env except the listen address and
# core origin, which moved to flags (#9670): the old ESHU_MCP_ADDR-only start
# would bind :8080 and die without --core-base-url, and an unmapped profile
# would serve production truth against a local_full_stack snapshot.
require_in "satellite mcp-server start flags" "${script}" '-core-base-url="http://localhost:${GATE_API_PORT}"'
require_in "satellite mcp-server addr flag" "${script}" '-addr=":${GATE_MCP_PORT}"'
require_in "satellite mcp query profile mapping" "${script}" 'ESHU_MCP_QUERY_PROFILE="${ESHU_QUERY_PROFILE:-}"'
latency_script="${repo_root}/scripts/verify/read-api-latency-gate.sh"
# The satellite MCP start lives in the latency gate's core helper lib since
# #11170 (start_mcp_server); the query profile mapping stays in the script.
latency_core_lib="${repo_root}/scripts/lib/common/read-api-latency-core.sh"
require_in "satellite mcp-server latency start flags" "${latency_core_lib}" '-core-base-url="http://127.0.0.1:${GATE_API_PORT}"'
require_in "satellite mcp-server latency addr flag" "${latency_core_lib}" '-addr="127.0.0.1:${GATE_MCP_PORT}"'
require_in "satellite mcp query profile mapping in latency gate" "${latency_script}" 'ESHU_MCP_QUERY_PROFILE="${ESHU_QUERY_PROFILE:-}"'
require_in "satellite mcp query profile mapping" "${script}" 'ESHU_MCP_QUERY_PROFILE="${ESHU_QUERY_PROFILE:-}"'

if rg --quiet -- 'answerguardrail|answernarration' "${repo_root}/scripts/lib/golden/corpus-pipeline-cases.sh"; then
	fail "golden-corpus-pipeline-cases.sh still references retired answerguardrail/answernarration"
fi

satellite_cases_completed=1
