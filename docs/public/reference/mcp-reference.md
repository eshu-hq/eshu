# MCP Reference and Cookbook

The MCP server exposes read-only tools over Streamable HTTP (`POST /mcp` and `DELETE /mcp`; `GET /mcp` returns JSON-RPC `-32600` `SSE stream is not offered`) in standalone `eshu-mcp` `v0.3.0` (used by Helm and default `eshu-deploy` Compose), legacy HTTP+SSE (`GET /sse` + `POST /mcp/message`) in embedded `eshu-mcp` `0.2.18`, and local `stdio` via `eshu mcp start`. Health probes live at `GET /health` and `GET /healthz`. Tool dispatch calls `eshu-api` HTTP handlers, preserving auth passthrough, truth envelopes, pagination, and backend behavior.

Core's verified catalog (`go/internal/apicontract/toolcatalog/tools.generated.json`) defines **219** tools; embedded `0.2.18` ships **180**; standalone `v0.3.0` (`contracts/tool-registry/v1/tools.json`) registers **228** (**224** under opt-in `production` profile, hiding the 4 experimental code-divergence tools). Every tool declares `readOnlyHint: true`, `destructiveHint: false`, `idempotentHint: true`, `openWorldHint: false`, and `title` (no `outputSchema`). `tools/list` pages at <= 50 tools / 64 KiB via `nextCursor` (unknown cursor returns `-32602`). For per-tool schemas and bounds, see [MCP Tool Contract Matrix](mcp-tool-contract-matrix.md).

## Tool Surface

`ESHU_MCP_TOOL_SURFACE` (Helm: `mcpServer.env.ESHU_MCP_TOOL_SURFACE`, per-request/SSE override `?surface=`, invalid value returns `400` or fails startup) controls `tools/list` advertisement only (direct `tools/call` still dispatches hidden tools, whereas query-profile restrictions still fail closed):

| Surface | `tools/list` advertises |
| --- | --- |
| `full` (default) | All profile-allowed tools across multiple pages (ranker still built at startup). |
| `router` | Router tools (`find_tool`, `call_tool`, plus `batch_call_tools` in `v0.3.0`) backed by lexical `find_tool` ranker. |
| `core_router` | 10 core tools (`core_router_names`) plus router tools. |

Router tools are not counted in the read-only registry total. Startup logs `mcp.tool_surface.configured`.

## Tool Families

| Family | Key tools |
| --- | --- |
| Code search & analysis | `find_code`, `find_symbol`, `inspect_code_inventory`, `investigate_import_dependencies` (`target_module_prefix`, `external_only`), `inspect_call_graph_metrics`, `investigate_code_topic`, `investigate_hardcoded_secrets`, `get_code_relationship_story`, `analyze_code_relationships`, `find_dead_code`, `investigate_dead_code`, `find_cross_repo_dead_code`, `find_code_divergence`, `report_code_divergence`, `investigate_code_divergence`, `calculate_cyclomatic_complexity`, `find_most_complex_functions`, `inspect_code_quality`, `execute_language_query`, `find_function_call_chain`, `compare_code_paths` |
| IaC & cloud management | `find_dead_iac`, `find_unmanaged_resources`, `get_iac_management_status`, `explain_iac_management_status`, `propose_terraform_import_plan`, `compose_replatforming_plan`, `list_aws_runtime_drift_findings`, `list_cloud_runtime_drift_findings`, `get_replatforming_rollups`, `find_unmanaged_resource_owners` |
| Infrastructure & impact | `get_ecosystem_overview`, `trace_deployment_chain`, `investigate_deployment_config`, `find_blast_radius`, `find_infra_resources`, `list_cloud_resource_inventory`, `investigate_resource`, `analyze_infra_relationships`, `trace_resource_to_code`, `explain_dependency_path`, `find_change_surface`, `investigate_change_surface`, `analyze_pre_change_impact`, `plan_developer_change`, `compare_environments` |
| Repo & relationship drilldowns | `get_repo_summary`, `get_repo_context`, `get_repo_story`, `get_repository_coverage`, `count_repositories_by_language`, `list_repositories_by_language`, `get_repository_language_inventory`, `get_relationship_evidence`, `search_registry_bundles` |
| Context & stories | `resolve_entity`, `get_entity_context`, `get_workload_context`, `get_workload_story`, `get_service_context`, `get_service_story`, `investigate_service`, `get_incident_context`, `list_work_item_evidence`, `derive_visualization_packet` |
| Content & citations | `get_file_content`, `get_file_lines`, `get_entity_content`, `build_evidence_citation_packet`, `search_file_content`, `search_entity_content`, `search_php_configuration`, `list_deployment_config_inventory` |
| Supply chain, secrets, docs, workflows | `list_package_registry_*`, `list_ci_cd_run_correlations`, `list_advisory_evidence`, `list_supply_chain_impact_findings`, `explain_supply_chain_impact`, `get_vulnerability_scanner_read_contract`, `list_security_alert_reconciliations`, `list_sbom_attestation_attachments`, `list_secrets_iam_*`, `count_secrets_iam_posture`, `list_documentation_*`, `get_documentation_evidence_packet`, `check_documentation_evidence_packet_freshness`, `list_investigation_workflows`, `resolve_investigation_workflow`, `list_semantic_*`, `search_semantic_context` |
| Runtime status & diagnostics | `list_collectors`, `list_ingesters`, `get_ingester_status`, `get_index_status`, `get_semantic_capability_status`, `get_answer_narration_status`, `get_capability_catalog`, `list_component_extensions`, `get_component_extension_diagnostics`; diagnostics-only: `execute_cypher_query`, `visualize_graph_query` |

`get_workload_context`, `get_service_context`, and `get_service_story` default to `evidence_detail: "handles"` over MCP (HTTP defaults to `full`), reporting reduced families in `truth.omissions`, `result_limits` (`downstream_entries`, `downstream_repository_count`, `lower_bound`), and pointing to `list_service_downstream_consumers` or `get_relationship_evidence` by `resolved_id` ([Context Evidence Budget](http-api/repositories-ingesters-bundles.md#context-evidence-budget)). Relationship tools preserve `confidence_basis`/`resolution_method`, `provenance`, and reserve `min_confidence` (`0..1`). Remote file lookups should use `repo_id + relative_path` or `entity_id`.

## MCP Result Shape

Select via `ESHU_MCP_RESULT_SHAPE` or `?shape=dual|structured` (request beats session beats process default; `eshu mcp setup` emits `structured` for `claude`/`codex`, `dual` for `cursor`/`vscode`/`generic`):

- **`dual` (default):** Bounded text summary + embedded resource (`eshu://tool-result/envelope` `application/eshu.envelope+json` or `application/json`) + `structuredContent` (payload appears twice unless dropped by budget).
- **`structured` (opt-in):** Bounded text summary + `structuredContent` only (no embedded resource; non-object JSON/text wraps as `{"value": ...}` with `_meta["eshu/nonObjectEncoding"]`; generic dispatch failures emit canonical `mcp_dispatch_error` envelope).

### Response Budget

Default `65536` bytes (`ESHU_MCP_RESPONSE_BYTE_BUDGET`, shared with Ask Eshu; excludes JSON-RPC wrapper):
- Under `dual`, if two copies exceed budget but the resource fits, MCP omits `structuredContent` and returns the full resource (`isError: false`).
- If even one copy exceeds budget on an offset-paged list (without a cursor), MCP returns whole rows that fit with `data.truncated=true`, `data.next_offset` (or `rank_walk.next_cursor` on `rank_cursor` walks; `search_entity_content` omits `next_offset` past its 10,000 cap), `data.budget_page`, `data.response_hints`, `truth.truncated=true`, and `truth.omissions`. On hybrid-reranked pages, budget trimming keeps smallest `page_position` so `next_offset` walks every row once. On partial unscoped `search_entity_content` ([Unscoped Entity Search](http-api/iac-content-infra.md#unscoped-file-and-entity-search)), page `next_offset` before `partial.cursor`.
- Any other oversized response returns `mcp_response_over_budget`; retry with smaller `limit` or `fields` (dot-path array, <= 64 paths, <= 4 segments, applied to rows and `*_buckets` before budget measurement; invalid values return `invalid_argument`).

### Text Summaries Are a Convenience Layer, Not the Canonical Contract

Story, investigation, citation, and status tools emit deterministic, length-capped text summaries surfacing truth, freshness, counts, and leading caveats. Clients **must** read `structuredContent` when present or the embedded resource JSON otherwise — never parse the text summary. Any non-2xx handler status sets `isError: true`.

## Protocol Version

`initialize` negotiates per MCP lifecycle rules (returns requested version if supported, else server's latest; missing/malformed `protocolVersion` receives server's latest rather than failing) across Streamable HTTP (`POST /mcp`), HTTP+SSE (`2024-11-05`), and `stdio`. Unsupported requests log once at INFO (never a metric label).

## Cookbook Workflows

Follow four rules: start with story/investigation tools, pass the narrowest canonical scope, set `limit`/`offset` and check `truncated`/`next_offset`/`next_cursor`, and reserve `execute_cypher_query` for diagnostics only (always pass `limit` at the tool level, not inside Cypher).

- **Explain a service:** Call `get_service_story` (`{"workload_id": "payments-api", "environment": "prod"}` or `{"service_name": "payments-api", "repository_id": "repository:r_payments", "environment": "prod"}`). On `ambiguous`, pass the returned `next_selector` as `service_id` (skip candidates with `legacy_id: true`). Follow up with `investigate_service` (`intent: "onboarding"`) and hydrate handles via `build_evidence_citation_packet`.
- **Answer a code question:** Start with `investigate_code_topic` (`{"topic": "...", "repo_id": "eshu", "intent": "implementation_map", "limit": 25}`), narrow with `find_symbol` (`match_mode: "exact"`), or drill in with `search_file_content` and `get_file_lines`.
- **Trace code relationships:** Call `get_code_relationship_story` (`target`/`entity_id`, `relationship_type: "CALLS"`, `direction: "incoming"`, optional `include_transitive: true` + `max_depth`, or multi-type `relationship_types: ["CALLS", "IMPORTS"]` + `token_budget`, which is incompatible with `include_transitive`/`class_hierarchy`/`overrides`). Read each row's `provenance` block. For paths/imports, use `find_function_call_chain` (or exact `start_entity_id`/`end_entity_id`) and `investigate_import_dependencies`.
- **Investigate deployment & pre-change impact:** Run `investigate_deployment_config`, `trace_deployment_chain` (defaults to `evidence_detail: "handles"`; drill into one family via `{"sections": ["delivery_paths"], "evidence_detail": "full"}`), `compare_environments`, `investigate_change_surface`, `analyze_pre_change_impact`, and `plan_developer_change`.
- **Safety & freshness checks:** `investigate_hardcoded_secrets` (redacted), `propose_terraform_import_plan` (read-only), `get_index_status` (`{}`), `list_ingesters`, and `get_ingester_status`.

## Related Docs

- [MCP Tool Contract Matrix](mcp-tool-contract-matrix.md)
- [MCP Guide](../mcp/index.md#read-the-response-envelope)
- [HTTP API Reference](http-api.md)
- [Truth Label Protocol](truth-label-protocol.md)
- [Standalone Vulnerability Scanner Boundary](standalone-vulnerability-scanner-boundary.md)
- [Secrets, IAM Posture, and Hardcoded Secrets Contract](secrets-iam-posture-collector-contract.md)
