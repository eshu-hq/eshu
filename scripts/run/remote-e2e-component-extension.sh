#!/usr/bin/env bash
set -euo pipefail

# Capture + verify driver for the Scorecard component-extension remote Compose
# proof (#2126, #1923). It reads runtime truth from a running ce-proof stack
# (see compose/fragments/docker-compose.component-extension.yaml in the
# eshu-deploy checkout), shapes
# it into normalized proof artifacts the verifier consumes, then runs
# scripts/verify/remote-e2e-component-extension.sh against them.
#
# The artifacts are normalized on purpose: only the fields the proof asserts are
# emitted (component trust/enablement, workflow terminal state, bounded fact
# family counts). Raw fact payloads and source URIs are never dumped, so the
# verifier's redaction canary holds by construction.
#
# Usage (from repo root, after the stack is up and has reconciled):
#   scripts/run/remote-e2e-component-extension.sh [--artifacts <dir>]
#
# Environment overrides (defaults target the documented ce-proof stack):
#   CE_PROOF_PROJECT      docker compose project name        (default: ce-proof)
#   CE_PROOF_COLLECTOR    collector container name           (default: ${project}-component-extension-collector-1)
#   CE_PROOF_POSTGRES     postgres container name            (default: ${project}-postgres-1)
#   CE_PROOF_API          API container name                 (default: ${project}-eshu-1)
#   CE_PROOF_MCP          MCP container name                 (default: ${project}-mcp-server-1)
#   CE_PROOF_COMPONENT_HOME  component home in the collector  (default: /data/.eshu/components)

repo_root="$(git rev-parse --show-toplevel 2>/dev/null || (cd "$(dirname "$0")/../.." && pwd))"

project="${CE_PROOF_PROJECT:-ce-proof}"
collector="${CE_PROOF_COLLECTOR:-${project}-component-extension-collector-1}"
postgres="${CE_PROOF_POSTGRES:-${project}-postgres-1}"
api="${CE_PROOF_API:-${project}-eshu-1}"
mcp="${CE_PROOF_MCP:-${project}-mcp-server-1}"
component_home="${CE_PROOF_COMPONENT_HOME:-/data/.eshu/components}"
component_id="dev.eshu.examples.scorecard"
artifacts_dir=""

die() {
	printf 'run-remote-e2e-component-extension: %s\n' "$*" >&2
	exit 1
}

while [[ $# -gt 0 ]]; do
	case "$1" in
		--artifacts) artifacts_dir="${2:-}"; shift 2 ;;
		-h|--help) sed -n '3,30p' "$0"; exit 0 ;;
		*) die "unknown option: $1" ;;
	esac
done

command -v docker >/dev/null 2>&1 || die "docker is required"
command -v jq >/dev/null 2>&1 || die "jq is required"
command -v rg >/dev/null 2>&1 || die "rg is required"

if [[ -z "${artifacts_dir}" ]]; then
	artifacts_dir="$(mktemp -d "${TMPDIR:-/tmp}/ce-proof-artifacts.XXXXXX")"
fi
mkdir -p "${artifacts_dir}"

docker inspect "${collector}" >/dev/null 2>&1 || die "collector container not found: ${collector}"
docker inspect "${postgres}" >/dev/null 2>&1 || die "postgres container not found: ${postgres}"
docker inspect "${api}" >/dev/null 2>&1 || die "api container not found: ${api}"
docker inspect "${mcp}" >/dev/null 2>&1 || die "mcp container not found: ${mcp}"

capture_component_http() {
	local path="$1"
	local output="$2"
	docker exec --env CE_PROOF_PATH="${path}" "${api}" sh -c '
		token=""
		while IFS= read -r line; do
			case "$line" in
				ESHU_API_KEY=*) token="${line#ESHU_API_KEY=}" ;;
			esac
		done < /data/.eshu/.env
		[ -n "$token" ] || exit 2
		curl -fsS \
			-H "Authorization: Bearer ${token}" \
			-H "Accept: application/eshu.envelope+json" \
			"http://localhost:8080${CE_PROOF_PATH}"
	' >"${output}"
}

capture_component_mcp() {
	local tool_name="$1"
	local arguments_json="$2"
	local output="$3"
	local response
	local payload
	response="$(mktemp "${TMPDIR:-/tmp}/component-extension-mcp-response.XXXXXX")"
	payload="$(jq -nc --arg name "${tool_name}" --argjson arguments "${arguments_json}" \
		'{jsonrpc:"2.0", id:1, method:"tools/call", params:{name:$name, arguments:$arguments}}')"
	docker exec --env CE_PROOF_PAYLOAD="${payload}" "${mcp}" sh -c '
		token=""
		while IFS= read -r line; do
			case "$line" in
				ESHU_API_KEY=*) token="${line#ESHU_API_KEY=}" ;;
			esac
		done < /data/.eshu/.env
		[ -n "$token" ] || exit 2
		curl -fsS -X POST \
			-H "Authorization: Bearer ${token}" \
			-H "Content-Type: application/json" \
			--data "${CE_PROOF_PAYLOAD}" \
			http://localhost:8080/mcp/message
	' >"${response}"
	jq -e '.jsonrpc == "2.0" and .error == null and (.result | type == "object") and (.result.isError == null or .result.isError == false)' "${response}" >/dev/null \
		|| die "MCP tool failed: ${tool_name}"
	jq -e '
		(if (.result | has("structuredContent")) then .result.structuredContent
		 else first(.result.content[]? | select(.type == "resource" and .resource.uri == "eshu://tool-result/envelope") | .resource.text | fromjson)
		 end)
		| select(type == "object" and has("data") and has("truth") and has("error") and .error == null)
	' "${response}" >"${output}" || die "MCP tool response missing Eshu envelope: ${tool_name}"
	rm -f "${response}"
}

# 1. Inventory: trusted readback from the component CLI, normalized to the
#    installed/enabled/trusted booleans the proof asserts. Trust flags mirror the
#    allowlist policy the coordinator and collector run under.
cli_json="$(docker exec "${collector}" eshu component list \
	--component-home "${component_home}" \
	--trust-mode allowlist \
	--allow-id "${component_id}" \
	--allow-publisher eshu-hq \
	--json)"

state_block="$(printf '%s' "${cli_json}" | rg -U -o '"states"\s*:\s*\[[^]]*\]' || true)"
installed=false; enabled=false
printf '%s' "${state_block}" | rg --quiet '"installed"' && installed=true
printf '%s' "${state_block}" | rg --quiet '"enabled"' && enabled=true
trusted=false
printf '%s' "${cli_json}" | rg --quiet '"verified"\s*:\s*true' && trusted=true
digest="$(printf '%s' "${cli_json}" | rg -o '"manifest_digest"\s*:\s*"[^"]*"' | rg -o 'sha256:[A-Fa-f0-9]+' || echo "")"

cat >"${artifacts_dir}/inventory.json" <<JSON
{
  "component_id": "${component_id}",
  "installed": ${installed},
  "enabled": ${enabled},
  "trusted": ${trusted},
  "manifest_digest": "${digest}"
}
JSON

# 2. Deployed HTTP and MCP readbacks: exercise both public query surfaces
#    against their auth-gated running services. These captures close the proof
#    gap left by CLI-only registry inspection.
capture_component_http \
	"/api/v0/component-extensions?limit=100" \
	"${artifacts_dir}/api-inventory.json"
capture_component_http \
	"/api/v0/component-extensions/${component_id}/diagnostics" \
	"${artifacts_dir}/api-diagnostics.json"
capture_component_mcp \
	"list_component_extensions" \
	'{"limit":100}' \
	"${artifacts_dir}/mcp-inventory.json"
capture_component_mcp \
	"get_component_extension_diagnostics" \
	"{\"component_id\":\"${component_id}\"}" \
	"${artifacts_dir}/mcp-diagnostics.json"

# 3. Workflow items: terminal state per scorecard component work item. Postgres
#    'completed' maps to the proof's terminal-success state; any non-terminal or
#    failed status is preserved verbatim so the verifier can fail closed.
work_rows="$(docker exec "${postgres}" psql -U eshu -d eshu -tAF'|' -c \
	"SELECT work_item_id, status FROM workflow_work_items WHERE collector_kind='scorecard' ORDER BY work_item_id;")"
{
	printf '{\n  "items": [\n'
	first=true
	while IFS='|' read -r wid status; do
		[[ -n "${wid}" ]] || continue
		[[ "${first}" == true ]] && first=false || printf ',\n'
		printf '    {"work_item_id": "%s", "collector_kind": "scorecard", "state": "%s"}' "${wid}" "${status}"
	done <<<"${work_rows}"
	printf '\n  ]\n}\n'
} >"${artifacts_dir}/workflow-items.json"

# 4. Facts: committed dev.eshu.examples.scorecard.* family counts. Counts only,
#    never payloads, so no source material can leak into the proof surface.
fact_rows="$(docker exec "${postgres}" psql -U eshu -d eshu -tAF'|' -c \
	"SELECT fact_kind, count(*) FROM fact_records WHERE fact_kind LIKE '${component_id}.%' GROUP BY fact_kind ORDER BY fact_kind;")"
{
	printf '{\n'
	first=true
	while IFS='|' read -r kind count; do
		[[ -n "${kind}" ]] || continue
		[[ "${first}" == true ]] && first=false || printf ',\n'
		printf '  "%s": %s' "${kind}" "${count}"
	done <<<"${fact_rows}"
	printf '\n}\n'
} >"${artifacts_dir}/facts.json"

# 5. Provenance: the immutable facts that make this run reproducible and
#    auditable — Eshu commit, component digest, SDK/core versions, graph
#    backend, queue terminal state, and the telemetry handle. Only low-cardinality
#    identifiers, version strings, and port-only metric handles are recorded, so
#    no host path, hostname, IP, or credential can leak into the proof surface.
eshu_commit="$(git -C "${repo_root}" rev-parse --short HEAD 2>/dev/null || echo "unknown")"
core_version="$(docker exec "${collector}" eshu version 2>/dev/null | rg -o '[0-9A-Za-z._+-]+$' | head -1 || echo "unknown")"
sdk_version="$(printf '%s' "${cli_json}" | rg -o '"sdk_protocol"\s*:\s*"[^"]*"' | rg -o '[^":]+/[^"]+' | head -1 || echo "")"
[[ -n "${sdk_version}" ]] || sdk_version="collector-sdk"
backend="$(docker exec "${collector}" printenv ESHU_GRAPH_BACKEND 2>/dev/null || echo "nornicdb")"
# Queue terminal state: the distinct set of scorecard work-item statuses.
queue_state="$(docker exec "${postgres}" psql -U eshu -d eshu -tAc \
	"SELECT string_agg(DISTINCT status, ',' ORDER BY status) FROM workflow_work_items WHERE collector_kind='scorecard';" 2>/dev/null | tr -d '[:space:]')"
[[ -n "${queue_state}" ]] || queue_state="none"
cat >"${artifacts_dir}/provenance.json" <<JSON
{
  "eshu_commit": "${eshu_commit}",
  "component_id": "${component_id}",
  "component_digest": "${digest}",
  "core_version": "${core_version}",
  "sdk_version": "${sdk_version}",
  "backend": "${backend}",
  "queue_terminal_state": "${queue_state}",
  "metrics_handle": ":9464/metrics",
  "source_evidence_only": true
}
JSON

printf 'captured proof artifacts to %s\n' "${artifacts_dir}"
"${repo_root}/scripts/verify/remote-e2e-component-extension.sh" --artifacts "${artifacts_dir}"
