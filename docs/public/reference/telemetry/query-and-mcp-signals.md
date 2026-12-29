# Query And MCP Signals

This page covers unscoped and scoped content-search telemetry, relevance walks (`rank_cursor`), MCP response budgets, MCP router signals, and MCP tool-call counts. No span attribute, metric label, or log line carries raw search patterns, cursor values, or caller query strings.

Ownership across binaries:

- **Standalone [`eshu-api`](https://github.com/eshu-hq/eshu-api/blob/main/docs/reference/telemetry.md)** emits the HTTP read-plane search and relevance-walk metrics (`eshu_dp_content_search_unscoped_*`, `eshu_dp_content_search_scoped_*`, `eshu_dp_query_rank_cursor_total`) as well as `eshu_api_requests_total` and `eshu_api_request_duration_seconds`; core `eshu` data-plane binaries retain the background index-finalizer metrics (`eshu_dp_content_search_index_finalize_*` in `eshu-reducer`).
- **Standalone [`eshu-mcp`](https://github.com/eshu-hq/eshu-mcp/blob/main/docs/reference/telemetry.md)** emits the MCP response-budget, router, and tool-call metrics (`eshu_dp_mcp_response_*`, `eshu_dp_mcp_router_*`, `eshu_dp_mcp_tool_calls_total`, with `eshu-api` also recording `eshu_dp_mcp_tool_calls_total` for Ask Eshu read-only tool invocations).

## Unscoped File Search

Unscoped file-content and entity-content substring searches run inside `ESHU_CONTENT_SEARCH_BUDGET_MS` (see [Unscoped file search](../http-api/iac-content-infra.md#unscoped-file-and-entity-search) and [Unscoped entity search](../http-api/iac-content-infra.md#unscoped-file-and-entity-search)). Every metric carries `table` (`content_files` or `content_entities`); always split by `table`:

| Metric | Type | Labels | Reading it |
| --- | --- | --- | --- |
| `eshu_dp_content_search_unscoped_total` | counter | `table`, `outcome` (`exact`, `exhausted`, `partial`) | Rising `partial` share means searches hit the budget; scope by `repo_id` or raise `ESHU_CONTENT_SEARCH_BUDGET_MS`. |
| `eshu_dp_content_search_tail_cancel_total` | counter | `table` | Trigram tails cancelled at statement timeout (rises with common tokens). |
| `eshu_dp_content_search_step_cancel_total` | counter | `table` | Key-ordered probe/continuation windows cancelled at timeout (large documents stopping walks). |
| `eshu_dp_content_search_no_progress_total` | counter | `table` | Partial results that failed to advance the cursor (dead ends). |
| `eshu_dp_content_search_unscoped_duration_seconds` | histogram | `table`, `outcome` | SQL wall time vs `ESHU_CONTENT_SEARCH_BUDGET_MS`. |
| `eshu_dp_content_search_unscoped_overrun_seconds` | histogram | `table` | Overshoot past statement timeout (TOAST decompression/lowercase scan; `> 0.1s` sets partial reason `budget_exceeded_on_large_document`). |

**Span & logs:** `postgres.query` (`db.operation`: `search_file_content_any_repo_page`, `search_file_content_grouped_any_repo`, `search_file_content_unordered_any_repo`, or `search_entity_content_any_repo_page`) carries `search.scope=unscoped`, `search.budget_ms`, `search.elapsed_ms`, `search.overrun_ms`, `search.outcome`, `search.cursor_present`, `search.progressed`, `search.want`, `search.documents_not_searched` (file routes), `search.probe_rows_visited`, `search.continuation_steps`, `search.continuation_rows`, `search.tail_ran`, `search.tail_cancelled`, `search.phase_one_cap_ms` (1100 file / 400 entity), `search.ended_in` (`probe`, `continuation`, `extension`, `tail`, `continuation_after_tail`, `budget`, `tail_skipped_no_trigram` -> `pattern_has_no_trigram`), and `search.steps_cancelled`. Partial results log INFO `content_search.unscoped_partial` / `content_search.unscoped_entity_partial`.

## Scoped Content Search

Scoped file/entity substring searches (`searchFileContentScoped`, `searchFilesGroupedScoped`, `searchEntityContentScoped`) run one SQL statement under the 30s dispatch deadline (no `statement_timeout` or work budget; legacy non-paged fallback is uncounted):

| Metric | Type | Labels | Reading it |
| --- | --- | --- | --- |
| `eshu_dp_content_search_scoped_total` | counter | `operation`, `scope_class`, `pattern_class`, `outcome` | `operation`: `search_file_content_page`, `search_file_content_in_repos`, `search_file_content_grouped_in_repos`, `search_entity_content_page`, `search_entity_content_in_repos`. `scope_class`: `single`/`multi`. `pattern_class`: `trigram`, `no_trigram`, `short` (<3 runes), `wildcard`. `outcome`: `ok`, `error`, `context_deadline`, `context_canceled`. |
| `eshu_dp_content_search_scoped_duration_seconds` | histogram | `operation`, `scope_class`, `pattern_class`, `outcome` | SQL wall time (10ms–30s). |

Span `postgres.query` carries `search.scope=scoped`, `search.pattern_class`, and `search.rows_returned` (plus `ObservePG` on file routes). Deadline outcomes log WARN `scoped_search_context_deadline` (`operation`, `pattern_class`, `elapsed_ms`, `limit`, `offset`). Investigation thresholds: 7-day `context_deadline` rate `>= 1%` at `>= 1,000` calls, or 7-day p95 `>= 10s` at `>= 100` calls; pair with satellite logs `{service_name="mcp-server"} |= "mcp tool dispatch ended" | json | outcome="timeout"` and `mcp tool dispatch context ended`, then run `EXPLAIN ANALYZE` rather than raising timeouts.

## Relevance Walk And Rank Cursor

`find_code` and `search_entity_content` requests with `rank_cursor` walk the first 200 rows of one lane (see [Relevance walk](../http-api/code.md#relevance-walk)). `eshu_dp_query_rank_cursor_total` carries closed labels: `tool` (`find_code`, `search_entity_content`, `search_file_content` refusals only), `outcome` (`served`, `window_end`, `basis_mismatch` 409, `invalid` 400, `unsupported` 400), and `reason` (`none`; 409: `basis_changed`, `order_changed`; 400: `malformed`, `tool_mismatch`, `invalid_limit`, `ranker_disabled`, `scope_not_single_repo`, `file_search`, `offset_conflict`, `cursor_conflict`).

Request spans carry `search.rank_cursor.outcome`, `.reason`, `.position`, `.lane` (`graph`|`content`), and `.order` (`graph_name`|`hybrid`|`lexical`); `hybrid` pages add child span `query.hybrid_rerank` (`search.rerank.rows`, ~19ms CPU per 200-row page on linux/arm64). Mixed CPU architectures (arm64/amd64) behind one load balancer trigger `order_changed` on hybrid walks (pin architecture or page with `offset`).

## MCP Response Budget

`applyResponseBudget` (in `eshu-mcp`) guards every `tools/call` reply against a 64 KiB budget (`ESHU_MCP_RESPONSE_BYTE_BUDGET` or `WithResponseByteBudget`; `<= 0` disables recording). Connections pick `shape` via `?shape=dual|structured` (default from `ESHU_MCP_RESULT_SHAPE`): `dual` sends `structuredContent` + embedded resource (dropping `structuredContent` on fallback if resource-only fits); `structured` sends `structuredContent` + text summary (no fallback copy; generic dispatch failures enter the guard). Offset-paged lists return whole rows with `truncated=true` and `next_offset` ([Response budget](../mcp-reference.md#response-budget)). Parser fingerprint keys (`body_fp_exact`, `body_fp_renamed`, `body_sketch`, `body_shingles`, `body_token_count`) are stripped from API/MCP entity `metadata`.

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `eshu_dp_mcp_response_bytes` | histogram (`By`) | `tool`, `shape` | Attempted serialized result size (1 KiB–1 MiB; `tool="unknown"` for unregistered; filter by `shape` rather than summing across shapes). |
| `eshu_dp_mcp_response_resource_fallback_total` | counter | `tool`, `shape` | `dual` responses omitting `structuredContent` (zero under `structured`; log `mcp tool response resource fallback`). |
| `eshu_dp_mcp_response_budget_page_total` | counter | `tool`, `shape` | Over-budget list responses answered as a page (`mcp tool response budget page`: `rows_returned`, `rows_available`). |
| `eshu_dp_mcp_response_over_budget_total` | counter | `tool`, `shape` | Responses replaced by `mcp_response_over_budget` (`mcp tool response over budget`: `response_bytes`, `budget_bytes`, `resource_bytes` under `dual`). |

## MCP Router

The opt-in MCP router (in `eshu-mcp`) intercepts `find_tool` and `call_tool` before `dispatchTool` (remembering the last `find_tool` result for up to 1,024 FIFO credential sessions; router errors bound names to 128 bytes, field errors to 20 with `field_errors_truncated`, and field paths to 256 bytes):

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `eshu_dp_mcp_router_find_total` | counter | `outcome` (`candidates`, `empty`, `error`) | `find_tool` outcomes (errors: `mcp_router_invalid_arguments`, `mcp_router_ranker_unavailable`, `mcp_router_rank_failed`; `empty` can be normal for scoped credentials). |
| `eshu_dp_mcp_router_call_total` | counter | `tool` (registered, `find_tool`, `call_tool`, `ask`, or `unregistered`), `outcome` (`dispatched`, `invalid_arguments`, `unknown_tool`, `refused`) | `call_tool` outcomes (`refused` for scoped credentials is policy, matching HTTP 403). |
| `eshu_dp_mcp_router_target_rank` | histogram | none | 1-based rank of dispatched target in session's last `find_tool` (`0` = not offered or evicted; buckets 0–10). |

Spans: `mcp.router.find` (`outcome`) and `mcp.router.call` (`mcp.router.target`, `outcome`; non-`candidates`/`empty`/`dispatched` mark error status).

## MCP Tool Calls

`eshu_dp_mcp_tool_calls_total` (`tool` = registered or `unknown`, `outcome` closed set) counts every dispatched `tools/call` in `dispatchToolWithOptions` (in `eshu-mcp`), including `call_tool` targets and Ask Eshu calls via `toolcatalog.RunReadOnlyTool` in both `eshu-api` and `eshu-mcp-server` (filter `service_name="mcp-server"` to drop API ask runs; unadvertised Ask tool calls are refused pre-dispatch with WARN `ask: refused unadvertised tool call before dispatch`, `reason=not_advertised`). Outcomes: `ok`, `error` (any non-2xx handler response including 400/404, not server faults alone), `over_budget`, `unknown_tool`, `invalid_request`, `timeout` (`mcp_dispatch_timeout`), `partial_timeout` (`deadline_truncated` on `investigate_code_topic`), `canceled` (`mcp_dispatch_canceled`), `panic`. Under `structured`, oversized generic dispatch errors keep their `error`/`unknown_tool` outcome here while `eshu_dp_mcp_response_over_budget_total` records the wire replacement; use `eshu_dp_mcp_tool_calls_total` for call/failure share and `eshu_dp_mcp_response_bytes` for size (see MCP core router tool set).

```promql
# 14d call share (core_router sizing)
sum by (tool) (increase(eshu_dp_mcp_tool_calls_total{service_name="mcp-server"}[14d]))

# 15m failure share per tool
sum by (tool) (rate(eshu_dp_mcp_tool_calls_total{service_name="mcp-server",outcome!="ok"}[15m]))
  / sum by (tool) (rate(eshu_dp_mcp_tool_calls_total{service_name="mcp-server"}[15m]))

# 15m success share (retains tools with zero ok calls)
(
    sum by (tool) (rate(eshu_dp_mcp_tool_calls_total{service_name="mcp-server",outcome="ok"}[15m]))
  or
    sum by (tool) (rate(eshu_dp_mcp_tool_calls_total{service_name="mcp-server"}[15m])) * 0
)
  / sum by (tool) (rate(eshu_dp_mcp_tool_calls_total{service_name="mcp-server"}[15m]))
```
