# MCP Reference

The MCP server exposes read-only tools over Streamable HTTP (`POST /mcp` and
`DELETE /mcp`, with `GET /mcp` returning JSON-RPC `-32600` `SSE stream is not
offered`) in standalone `eshu-mcp` `v0.3.0` (`ghcr.io/eshu-hq/eshu-mcp:0.3.0`,
used by both Helm and the default `eshu-deploy` Compose stack
`compose/docker-compose.yaml`). When built from `eshu/Dockerfile` (for example
in source-build `compose/docker-compose.neo4j.yml`), the embedded `eshu-mcp`
`0.2.18` binary serves legacy HTTP+SSE (`GET /sse` and `POST /mcp/message`),
and `eshu mcp start` exposes local `stdio`. Health probes live on `GET /health`
and `GET /healthz`. Tool dispatch calls the standalone `eshu-api` HTTP
handlers, so MCP and HTTP share authorization passthrough, truth envelopes,
pagination, and backend behavior.

Core's verified contract catalog mirror under `go/internal/apicontract/toolcatalog`
defines **219** read-only tools. The embedded `eshu-mcp` `0.2.18` ships
**180** tools; standalone `eshu-mcp` `v0.3.0`
(`contracts/tool-registry/v1/tools.json`) expands the registry to **228**
read-only tools.

`tools/list` follows the server's query profile (`ESHU_QUERY_PROFILE` on the
API, and the MCP server's opt-in query-profile environment variable documented
in [eshu-mcp](https://github.com/eshu-hq/eshu-mcp)). On standalone `eshu-mcp`
`v0.3.0`, leaving the query profile unset (`""`, default) advertises all **228**
registered tools, while opting into `production` advertises **224** tools —
omitting the 4 experimental code-divergence tools (`compare_code_paths`,
`find_code_divergence`, `investigate_code_divergence`, and
`report_code_divergence`) that are unsupported on production instead of
advertising calls that cannot succeed. The per-tool profile limits live in
[MCP Tool Contract Matrix](mcp-tool-contract-matrix.md).

`tools/list` is paged, as the MCP specification allows. A page holds at most 50
tools and 64 KiB; while tools remain the result carries `nextCursor`, which the
client sends back as `params.cursor`. A cursor the server did not issue gets
JSON-RPC error `-32602`. The `full` surface spans several pages, so a client
that ignores `nextCursor` sees only the first page. `router` and `core_router`
fit in one.

Every tool carries the annotations `readOnlyHint: true`,
`destructiveHint: false`, `idempotentHint: true`, `openWorldHint: false`, and a
`title`. Tools do not declare `outputSchema`.

For per-tool bounds, required fields, envelopes, and prompt-readiness notes, use
[MCP Tool Contract Matrix](mcp-tool-contract-matrix.md). This page is the public
tool index, not a second copy of every schema.

## Tool Surface

`ESHU_MCP_TOOL_SURFACE` selects what `tools/list` advertises. It changes
advertisement only: a direct `tools/call` to a tool the surface hides still
dispatches, and tools the query profile hides stay hidden from `tools/list` in
every mode. The two differ on `tools/call`: a tool the profile hides still fails
closed there, while a tool only the surface hides still dispatches.

| Value | `tools/list` returns |
| --- | --- |
| `full` (default) | Every advertised tool (`180` in embedded `0.2.18`; `219` in core's verified catalog; `228` on standalone `eshu-mcp` `v0.3.0`, or `224` with the opt-in `production` query profile), across several pages |
| `router` | The 2 router tools (`find_tool` and `call_tool`) in embedded `0.2.18` and core's env registry; standalone `eshu-mcp` `v0.3.0` adds `batch_call_tools` as a 3rd router tool |
| `core_router` | 10 high-traffic core tools plus the router tools (`find_tool` and `call_tool`, plus `batch_call_tools` on standalone `eshu-mcp` `v0.3.0`) |

An unknown value makes the server refuse to start and log the allowed values.

A client can override the setting with a `surface` query parameter:

- An SSE client sends `GET /sse?surface=router`. The `endpoint` event then
  carries `surface=router`, so every POST the client follows to that URL uses
  it. A POST that names its own `surface` overrides the session's value.
- A stateless POST client sends `POST /mcp/message?surface=router` (or
  `POST /mcp?surface=router` on `eshu-mcp` `v0.3.0` Streamable HTTP). The value
  applies to that request alone, so send it on every request that needs it.

The value is trimmed and case-folded, like the environment variable, and a
whitespace-only value means no override. An unknown `surface` value gets a
`400` that lists the allowed values, on both routes. An override never changes
the process setting or another client's requests. In Helm, set
`mcpServer.env.ESHU_MCP_TOOL_SURFACE`.

`router` and `core_router` use the `find_tool` and `call_tool` handlers (plus
`batch_call_tools` on `eshu-mcp` `v0.3.0`) and a lexical `find_tool` ranker built
once at startup on every surface (the server refuses to start on `router` or
`core_router` if ranker construction fails). The default `full` mode advertises
the full registry while still building the ranker once at startup so direct
`find_tool` calls and per-request `?surface=router` overrides work without
cold-start latency. `core_router` advertises the router tools plus the 10 core
tools defined in `eshu-mcp` (`contracts/tool-registry/v1/tool_definitions.json`,
`core_router_names`).

At startup the server logs `mcp tool surface`
(`event_name=mcp.tool_surface.configured`) with `surface`, `tool_count`,
`tools_list_bytes`, and the `router_ranker_*` fields. Router tools
(`find_tool`, `call_tool`, and `batch_call_tools` in `eshu-mcp` `v0.3.0`) are
router-owned and are not counted in the read-only registry total.

## Call Rules

- Prefer canonical IDs at the tool boundary when the tool supports them.
- Use repository selectors only as compatibility aliases; portable file answers
  should use `repo_id + relative_path`.
- Use story, investigation, or search tools first, then hydrate exact evidence
  with content or citation tools.
- Treat `execute_cypher_query` as diagnostics-only. Prefer named tools for user
  prompts.
- Inspect the embedded `application/eshu.envelope+json` resource when a tool
  returns one; human text is only a summary.

## Tool Families

Core's verified catalog (`go/internal/apicontract/toolcatalog/tools.generated.json`)
holds 219 tools; embedded `eshu-mcp` `0.2.18` ships 180 and standalone
`v0.3.0` (`contracts/tool-registry/v1/tools.json`) registers 228. The public tool
families are:

| Family | Tools |
| --- | --- |
| Code search and analysis | `find_code`, `find_symbol`, `inspect_code_inventory`, `investigate_import_dependencies`, `inspect_call_graph_metrics`, `investigate_code_topic`, `investigate_hardcoded_secrets`, `get_code_relationship_story`, `analyze_code_relationships`, `find_dead_code`, `investigate_dead_code`, `find_cross_repo_dead_code`, `find_code_divergence`, `report_code_divergence`, `investigate_code_divergence`, `calculate_cyclomatic_complexity`, `find_most_complex_functions`, `inspect_code_quality`, `execute_language_query`, `find_function_call_chain`, `compare_code_paths` |
| IaC and cloud management | `find_dead_iac`, `find_unmanaged_resources`, `get_iac_management_status`, `explain_iac_management_status`, `propose_terraform_import_plan`, `compose_replatforming_plan`, `list_aws_runtime_drift_findings`, `list_cloud_runtime_drift_findings`, `get_replatforming_rollups`, `find_unmanaged_resource_owners` |
| Infrastructure and impact | `get_ecosystem_overview`, `trace_deployment_chain`, `investigate_deployment_config`, `find_blast_radius`, `find_infra_resources`, `list_cloud_resource_inventory`, `investigate_resource`, `analyze_infra_relationships`, `trace_resource_to_code`, `explain_dependency_path`, `find_change_surface`, `investigate_change_surface`, `analyze_pre_change_impact`, `plan_developer_change`, `compare_environments` |
| Repository and relationship drilldowns | `get_repo_summary`, `get_repo_context`, `get_repo_story`, `get_repository_coverage`, `count_repositories_by_language`, `list_repositories_by_language`, `get_repository_language_inventory`, `get_relationship_evidence`, `search_registry_bundles` |
| Context and stories | `resolve_entity`, `get_entity_context`, `get_workload_context`, `get_workload_story`, `get_service_context`, `get_service_story`, `investigate_service`, `get_incident_context`, `list_work_item_evidence` |
| Content and citations | `get_file_content`, `get_file_lines`, `get_entity_content`, `build_evidence_citation_packet`, `search_file_content`, `search_entity_content`, `search_php_configuration`, `list_deployment_config_inventory` |
| Visualization packets | `derive_visualization_packet` |
| Package registry | `list_package_registry_packages`, `list_package_registry_versions`, `list_package_registry_dependencies`, `list_package_registry_correlations` |
| CI/CD and supply chain | `list_ci_cd_run_correlations`, `list_advisory_evidence`, `list_supply_chain_impact_findings`, `explain_supply_chain_impact`, `get_vulnerability_scanner_read_contract`, `list_security_alert_reconciliations`, `list_sbom_attestation_attachments` |
| Secrets and IAM posture | `list_secrets_iam_secret_access_paths`, `list_secrets_iam_identity_trust_chains`, `list_secrets_iam_posture_gaps`, `list_secrets_iam_privilege_posture_observations`, `count_secrets_iam_posture` |
| Documentation truth | `list_documentation_findings`, `list_documentation_facts`, `get_documentation_evidence_packet`, `check_documentation_evidence_packet_freshness` |
| Guided investigation workflows | `list_investigation_workflows`, `resolve_investigation_workflow` |
| Semantic evidence and retrieval | `list_semantic_documentation_observations`, `list_semantic_code_hints`, `search_semantic_context` |
| Runtime status | `list_collectors`, `list_ingesters`, `get_ingester_status`, `get_index_status`, `get_semantic_capability_status`, `get_answer_narration_status`, `get_capability_catalog`, `list_component_extensions`, `get_component_extension_diagnostics` |
| Diagnostics | `execute_cypher_query`, `visualize_graph_query` |

`get_workload_context`, `get_service_context`, and `get_service_story` take an
`evidence_detail` argument, `full` or `handles`, and default to `handles` over
MCP. `handles` keeps every section, count, and top-level status, truth, and
freshness field, and names each reduced family, with its total, in
`truth.omissions`. On `get_service_story` the bulky evidence lists become
identity rows that keep their row-level truth labels; `result_limits` carries `downstream_entries` (the sum of the two downstream list lengths) and its deprecated alias `downstream_count`, plus `downstream_repository_count` (distinct repositories, each counted once) and an always-present `lower_bound` flag that is true when a read hit its bound; on a bound the text summary renders the count with a `+` suffix (`consumers 7+`) and `support_overview` on `get_service_story`/`get_service_context` names the paged `list_service_downstream_consumers` tool; a `code_to_runtime_trace`
preview also carries `truncated`, `evidence_shipped`, and `evidence_omitted`,
`evidence_graph` carries `nodes_truncated` and `nodes_omitted`, and a dropped
list is named by a `*_shipped_at` pointer or only in `truth.omissions`. On all three tools, deployment artifact rows keep
`id`, `relationship_type`, and `resolved_id`; `get_relationship_evidence` by
`resolved_id` returns the rest, including confidence, until retention removes that `resolved_id`'s relationship generation (then it answers not found, as for a `resolved_id` read from a graph edge). Pass `evidence_detail: full` for every
row. On a large service `full` can exceed the response budget and fail with
`mcp_response_over_budget`. The HTTP routes default to `full`. See
[Context Evidence Budget](http-api/context-evidence-budget.md).

`investigate_import_dependencies` takes `target_module_prefix`, which matches
`Module` names by prefix through the module-name index (for example
`@scope/` or `github.com/acme/`), and `external_only`, which drops relative
(`./x`, `../y`) and absolute (`/abs`) specifiers so the first page holds bare
package names. The prefix counts as a scope filter, is mutually exclusive
with `target_module`, and is rejected when empty. Both apply only to the
module-matching reads (`imports_by_file`, `importers`,
`module_dependencies`, `package_imports`), not to file-import cycles or
cross-module calls.

## Content And Repository Identity

Repository-bearing results may include `repo_access` metadata. Remote runtimes
should treat repository identity as remote-first: use `repo_id`, `repo_slug`,
and repo-relative paths before assuming a server-local `local_path` is useful
to the caller.

Content tools use these portable handles:

- file lookup: `repo_id + relative_path`
- entity lookup: `entity_id`
- evidence hydration: file or entity handles returned by story, investigation,
  search, or drilldown tools

Repository context and relationship-evidence tools preserve HTTP correlation
confidence metadata in `structuredContent`. Relationship rows may include
`confidence_basis` (`evidence_constant`, `evidence_aggregate`, or
`assertion_override`) with `resolution_source`, `evidence_type`, and
`evidence_kinds`; code relationship tools still use `resolution_method`. The
relationship-story tools preserve the HTTP row-level `provenance` block in
`structuredContent`, including confidence state, method/source family, reason,
truth state, and derived/heuristic/unsupported flags for every returned
relationship row.
Relationship tools reserve snake_case `min_confidence` for the HTTP/MCP
confidence-floor contract. Tool schemas must advertise support before callers
depend on it. Omitted means no floor; values are numbers from `0` through `1`
and filter returned rows only, without changing canonical graph truth or
evidence drilldowns.

Deployed MCP/API runtimes use the PostgreSQL content store for content reads and
search. Local helper flows may report workspace or graph-cache fallbacks when
those are the answering backend.

## MCP Result Shape

A `tools/call` result comes in one of two shapes. A connection picks one, and
`dual` is the default.

- **`dual`**: a short text summary for humans, a resource content block with
  the complete result, and `structuredContent` with the same data. A tool
  result's payload is on the wire twice.
- **`structured`**: one text summary and `structuredContent`. There is no
  embedded resource, so a tool result's payload is on the wire once. Error
  results follow the same rule: a text item and `structuredContent`, with no
  `eshu://tool-error/dispatch` resource.

"Once" applies to tool results. `find_tool` results and the router's own error
results (a `call_tool` that cannot route) are built by the router, not by tool
dispatch. They carry the payload as compact JSON text and again as
`structuredContent` in both shapes, and the shape does not change them.

Canonical envelopes and plain JSON objects keep the same `structuredContent`
in both shapes. In `structured`, a successful non-object JSON value (including
`null`, arrays, numbers, booleans, and strings) becomes `{"value": <original>}`.
Non-JSON UTF-8 text becomes `{"value": "<text>"}`. Result-level `_meta` sets
`eshu/nonObjectEncoding` to `json` or `text` respectively. Its one text item
points to `structuredContent.value`; no resource is sent. The JSON value keeps
its numeric precision. A plain object with a `value` key stays unwrapped and
unmarked. `dual` keeps its previous bytes, including omitted `structuredContent`
for JSON `null`. Generic dispatch failures under `structured` that fit the response budget carry
a canonical `{data:null,truth:null,error}` envelope with
`error.code=mcp_dispatch_error`; the full diagnostic is in `error.message`, and
the bounded text points to it. Oversized failures use the existing
`mcp_response_over_budget` envelope.
`dual` keeps these failures as text only. Timeouts and cancellations keep their
existing structured detail. Under `dual`, a client reads the resource's JSON
`text` when the
[response budget](telemetry/mcp-response-budget.md) drops `structuredContent`.

When the underlying HTTP route returns the canonical Eshu envelope, the
machine-readable copies contain that envelope. The `dual` shape looks like
this:

```json
{
  "structuredContent": {
    "data": {},
    "truth": {},
    "error": null
  },
  "content": [
    {
      "type": "text",
      "text": "Eshu query completed."
    },
    {
      "type": "resource",
      "resource": {
        "uri": "eshu://tool-result/envelope",
        "mimeType": "application/eshu.envelope+json",
        "text": "{\"data\":{},\"truth\":{},\"error\":null}"
      }
    }
  ]
}
```

The `structured` shape drops the resource:

```json
{
  "structuredContent": {
    "data": {},
    "truth": {},
    "error": null
  },
  "content": [
    {
      "type": "text",
      "text": "Eshu query completed."
    }
  ]
}
```

### Choosing the shape

Pass `?shape=dual` or `?shape=structured` on `GET /sse` (the whole SSE session;
the `endpoint` event carries it into every POST), on `POST /mcp/message` (that
request), or on `POST /mcp` on `eshu-mcp` `v0.3.0` Streamable HTTP. Surrounding
whitespace is trimmed and the value is case-insensitive; an unknown value gets
a `400` that names the allowed values. A request parameter beats its session's
parameter, which beats the process default. `ESHU_MCP_RESULT_SHAPE` sets the
process default, stdio included, and defaults to `dual`; an unknown value
refuses to start. Switch the connection or the process default back to `dual` to
roll back.

`eshu mcp setup --platform claude` and `--platform codex` emit the
`structured` choice (`?shape=structured` on a hosted URL, an
`ESHU_MCP_RESULT_SHAPE` environment entry for a stdio server). `cursor`,
`vscode`, and `generic` stay on `dual`. The `initialize` reply does not change
with the shape, and a client cannot ask for one through `initialize`. See
[Protocol version](#protocol-version) for what `initialize` does answer.

The `structured` shape is opt-in. Its purpose is to stop sending the same
payload twice to clients that put both copies in the model's context. That
saving was measured only on the `dual` doubling (#8796); the re-measurement on
the `structured` shape is pending, so this page claims no token figure for it.

The default does not flip to `structured` until these are done, each recorded
where it ran:

- The two-client token re-measurement at three sizes, within 1.1 times the
  one-copy rate, and a scoring run on the same prompts that is not worse, both
  named in the design record
  #7206.
- A manual run on the other documented clients.
- One week with no over-budget increase on a hosted deployment.
- The structured result-contract proof (#8800)
  at `9a43126e3f56aeb2c53814b9e6da913374619b5c` passed 629 checks with zero
  required failures and two advisory timing warnings. Its evidence note records
  the exact code, substrate and remaining limits.
- The four proof-script readers now prefer `structuredContent` and retain the
  absent-only resource fallback ([#9158](https://github.com/eshu-hq/eshu/pull/9158)).
  Their parser fixtures cover both shapes and invalid responses.

When an HTTP route returns a plain JSON object instead of the canonical
envelope, MCP preserves that object in `structuredContent`; `dual` also sends an
`application/json` resource:

```json
{
  "structuredContent": {
    "count": 1,
    "results": []
  },
  "content": [
    {
      "type": "text",
      "text": "Returned 1 result(s)."
    },
    {
      "type": "resource",
      "resource": {
        "uri": "eshu://tool-result/payload",
        "mimeType": "application/json",
        "text": "{\"count\":1,\"results\":[]}"
      }
    }
  ]
}
```

A tool call returns `isError: true` for any handler status outside 2xx, redirects
included. A call that leaves a required path id empty, for example
`get_workload_context` with `{}`, returns a text error such as
`workload_id is required` and does not reach the handler.

### Response budget

The serialized MCP result object has a 64 KiB budget (about 16k tokens) in both
shapes; the enclosing JSON-RPC wrapper and transport newline are outside that
count, and the count is the result as sent in the connection's shape. Set
`ESHU_MCP_RESPONSE_BYTE_BUDGET` to change it for a server; in-process Ask Eshu
tool calls read the same variable. Every `tools/call`
reply is bounded by it, including `find_tool` and `call_tool` rejections. Under
`structured` there is one copy, so any result within the budget passes
untouched, including the results of more than half the budget that `dual` would
rewrite to a resource. One over the budget goes straight to a page or the
`mcp_response_over_budget` error described below.

Under `dual`, if the two-copy result exceeds that budget but the complete
embedded resource fits, MCP omits `structuredContent` and returns the resource
with `isError: false`. The resource still contains the full canonical envelope
(or full plain JSON payload), with no rows removed. For example, a large
canonical result has this shape:

```json
{
  "content": [
    {"type": "text", "text": "Eshu query completed."},
    {
      "type": "resource",
      "resource": {
        "uri": "eshu://tool-result/envelope",
        "mimeType": "application/eshu.envelope+json",
        "text": "{\"data\":{},\"truth\":{},\"error\":null}"
      }
    }
  ]
}
```

If even the resource-only result (`dual`) or the single-copy result
(`structured`) exceeds the budget, an offset-paged list returns a page instead:
the first whole rows that fit the budget, never a split row. A tool qualifies
when its schema declares `offset`, its route forwards that offset for the
call's arguments, the response is offset-paged (`pagination.mode` `offset`, or
numeric `offset` and `limit`), and one list of rows matches the page's count. A
response with a cursor is never cut by offset. The page sets
`data.truncated=true`,
`data.next_offset` (pass it back as `offset` to read the remainder),
`data.budget_page` (`reason=response_byte_budget`, `budget_bytes`,
`rows_returned`, `rows_available`), `data.response_hints`, `truth.truncated=true`,
and a `truth.omissions` entry for the cut list. `data.count` and the clipped-row
counts describe the rows returned. Totals or summaries the route computed over
its whole page are not recomputed. A `find_code` request at the advertised
`limit` maximum of 200 can therefore
return fewer than 200 rows; size `limit` down (rows that carry source text run
a few KiB each) or follow `next_offset`. `find_code` accepts `offset` and pages
inside its first 200 ranked matches (`offset` below 200; the effective `limit`
shrinks so `offset + limit` stays within 200). `offset` is a position in the
lexical (offset) order. When the hybrid re-rank reorders a page, it reorders
only that page's rows, and each such row carries `page_position`, its place in
the offset order; a budget page keeps the rows with the smallest
`page_position`, so `next_offset` always resumes at the first row it dropped
and a walk by `next_offset` reads every row exactly once. `search_entity_content`
leaves `next_offset` out when it would pass its 10,000 offset cap. A
`search_entity_content` call with no `repo_ids` can end partial and be cut by
the cap at once: the reply then carries `partial` and `next_offset` together.
Page with `next_offset` first, keeping the same `cursor`, and follow
`partial.cursor` only from a reply without `budget_page`;
`partial.rows_matched` counts the trimmed rows, so the other order skips them.
A trimmed reply past the offset cap has `budget_page` and no `next_offset`:
repeat the call with a `limit` no larger than `budget_page.rows_returned`
([Unscoped entity search](http-api/unscoped-entity-search.md)). A
`rank_cursor` walk page is cut to the first rows of its walk order instead:
the reply sets `budget_page` and a new `rank_walk.next_cursor` that
resumes at the first dropped row, and never `next_offset`
([Relevance walk](http-api/rank-walk.md)). Every other
response, and a request whose first row alone exceeds the budget, returns the
`mcp_response_over_budget` error envelope with narrowing guidance. Retry with
`fields` or a smaller `limit`. Programmatic
clients should read `structuredContent` when present, then, under `dual`, fall
back to the embedded resource's JSON `text`. The human text block is only a summary and
should not be treated as the evidence-bearing response.

### Narrow a response with `fields`

Every tool accepts an optional `fields` array of dot paths, for example
`["name","metadata.kind"]`. At most 64 paths, each at most four segments of
letters, digits, `_`, or `-`. The dispatcher removes `fields` before it calls
the route, then keeps only those fields of each row, including rows inside a
`*_buckets` object, before the budget is measured. Pagination, truncation, and
cursor keys always stay, as does everything outside the rows. A response with
no rows is narrowed by its top-level keys, and is returned unchanged when
nothing matches. A path that matches nothing in a row is omitted. A malformed
value returns a tool error with `error.code=invalid_argument`.

A truncated response carries `data.response_hints` with `fields_hint` and, when
the route names one, `suggested_rollup_tool`. A page the budget cut also carries
`recommended_next_calls` when the arguments are small enough to echo.

### Text summaries are a convenience layer, not the canonical contract

For story, investigation, citation, and status/readiness tools, the text block
is a tool-aware, deterministic, bounded summary (for example: service identity
plus truth level, freshness, API-surface size, dependency and consumer counts,
and the top limitation for `get_service_story`; resolved-vs-requested coverage
for `build_evidence_citation_packet`; missing and ambiguous evidence counts for
`get_incident_context`; node and edge counts for `derive_visualization_packet`;
health state plus the leading reason for the status tools). These summaries
surface truth, freshness, and partial/error details so a rich or degraded result
never collapses into generic success text.

The text summary is still only a convenience for human readers. It is derived
from the same envelope, is length-capped, and is never the canonical contract.
The machine-readable copy or copies preserve the complete envelope the handler
produced; only the summary text is shortened. Clients MUST read
`structuredContent` when present or the resource block otherwise for evidence,
and MUST NOT parse the text summary.

Citation handles use the same
[Evidence Citation Handle Contract](evidence-citation-handles.md) across HTTP
and MCP. The current runtime hydrates file and entity handles; expanded handle
kinds must preserve API/MCP parity before they are advertised as hydrated.

## Protocol version

`initialize` follows the MCP lifecycle rule for version negotiation: when the
client requests a version the server supports, the reply carries that same
version; otherwise the reply carries the latest version the server supports. A
missing, malformed, or non-string `params.protocolVersion` counts as an
unsupported request, so the handshake is answered, not rejected. The rule
applies identically on HTTP+SSE (`POST /mcp/message` and `GET /sse`),
Streamable HTTP (`POST /mcp` on `eshu-mcp` `v0.3.0`), and local `stdio`.

The embedded `eshu-mcp` `0.2.18` image serves 2024-11-05 HTTP+SSE
(`GET /sse` plus `POST /mcp/message`). Standalone `eshu-mcp` `v0.3.0` adds
Streamable HTTP (`POST /mcp` for JSON-RPC requests and `DELETE /mcp` for
session teardown; `GET /mcp` returns JSON-RPC `-32600` because
server-initiated SSE streams are not offered on `/mcp`). Each POST decodes
one JSON-RPC object.

The `structuredContent` field Eshu returns on tool results is an additive field
that clients on older protocol revisions ignore. An `initialize` that requests
an unsupported version is logged once at info level (`mcp initialize requested
an unsupported protocol version, answering with the server version`, with
`requested_protocol_version` cut to 64 bytes and
`negotiated_protocol_version`). No metric records it, because the requested
value is client-chosen and would be an unbounded label.

## Related Docs

- [MCP Tool Contract Matrix](mcp-tool-contract-matrix.md)
- [MCP Guide](../guides/mcp-guide.md)
- [HTTP API Reference](http-api.md)
- [Truth Label Protocol](truth-label-protocol.md)
- [Vulnerability Scanner Read Contract](vulnerability-scanner-read-contract.md)
- [Hardcoded Secrets Investigation](hardcoded-secrets-investigation.md)
- [Supply-Chain Traceability](../supply-chain-traceability.md)
