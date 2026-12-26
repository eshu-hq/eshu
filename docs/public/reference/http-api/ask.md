# Ask Eshu — POST /api/v0/ask

Natural-language answer endpoint. **Default-off**: returns
`{"state":"unavailable","reason":"..."}` with HTTP `503` unless
`ESHU_ASK_ENABLED=true` and a valid `agent_reasoning` provider profile is
configured via `ESHU_SEMANTIC_PROVIDER_PROFILES_JSON`.

**Request body:**
```json
{"question": "string (required)", "format": "auto|markdown|mermaid|json|yaml|csv (optional)"}
```

**JSON response (`200`)** — default, no special `Accept` header required:
```json
{
  "answer_prose":     "string (LLM narration when available)",
  "artifacts":        [{"format":"string","content":"string","issues":["string"]}],
  "truth_class":      "deterministic|derived|fallback|semantic_observation|code_hint|unsupported",
  "result_ref":       "string (addressable canonical API result)",
  "result":           {"total": 123},
  "evidence_handles": [...],
  "citation_ref":     "string (citation packet that hydrates the evidence handles; coverage anchor for derived prose)",
  "applied_facets":   {
    "source_tool":      "string (canonical tool token, e.g. 'helm'; omitted when not detected)",
    "language":         "string (language name, e.g. 'go'; omitted when not detected)",
    "unknown_tool_note":"string (human note when question names a non-canonical tool; omitted when absent)"
  },
  "query_trace":      [{"tool":"string","args":{},"supported":bool,"truth_class":"string","err":"string"}],
  "partial":          false,
  "limitations":      ["string"]
}
```

Exact repository-count answers use the caller's authorized
`list_indexed_repositories.total` (filtered when `name` is present).
`applied_facets` is omitted when no tool or language scope is detected;
`source_tool` and `language` steer deterministic filters inside
`list_relationship_edges` and `search_semantic_context`, while an unrecognized
tool sets `unknown_tool_note` (also in `limitations`) and runs without a tool
filter.

The agent loop runs only tools it advertised and never offers `ask` itself. Any
unadvertised tool call is refused without running (`supported: false`,
`truth_class: "unsupported"`, `err: "refused: tool not advertised"`,
`limitations` entry `refused a tool call the engine did not advertise`).
Narrated prose and artifacts pass runtime guardrails shared with the
answer-quality scorecard; citation-coverage or publish-safety failures suppress
`answer_prose` and `artifacts`, set `partial: true`, and add a bounded
limitation such as
`runtime answer guardrail blocked publishable prose: publish_safety` without
echoing the rejected text.

**SSE variant (`Accept: text/event-stream`, `Cache-Control: no-cache`):**
streaming adapters emit live `trace` events and buffer narration deltas until
both final-answer and buffered-stream guardrails pass. Synchronous adapters
emit `trace`, `answer`, and `done` without `token` events.

| Event | Data payload |
| --- | --- |
| `token` | `{"delta":"string"}` — validated narration prose, emitted only when governed narration is available and guardrails pass (never raw deltas) |
| `trace` | `{"tool":"string","supported":bool,"truth_class":"string"}` — one per completed tool call |
| `answer` | Full JSON response identical to the `200` JSON path |
| `error` | `{"state":"unavailable","reason":"string"}` — on engine failure |
| `done` | `{}` — end-of-stream marker |

## Agent loop budget (tunable)

Read once at startup by `BuildAskHandler` and logged at startup
(`ask: engine budget resolved max_iterations=… max_tool_calls_per_turn=…`):

| Variable | Default | Ceiling | Meaning |
| --- | --- | --- | --- |
| `ESHU_ASK_MAX_ITERATIONS` | `6` | `32` | Maximum LLM completion / tool-call rounds before stopping and marking the answer partial. |
| `ESHU_ASK_MAX_TOOL_CALLS_PER_TURN` | `4` | `16` | Maximum tool calls dispatched per turn; extra calls are truncated. |

Unset, empty, non-numeric, zero, or negative values keep the default; values
above the ceiling clamp to the ceiling with a `WARN` log.

## Partial-answer narration

When an answer is partial (iteration budget hit, truncated result, or packet
limitations), the partial-aware narration prompt instructs the model to include
one sentence citing a `limitation` / `unsupported_reason` / `freshness`
provenance reference so valid narration passes the validator instead of being
dropped with `narration rejected by validator`.

Disabled endpoint (`h.Asker == nil`) and validation errors return plain JSON
before opening an SSE stream.

**Errors and auth:** `400` (empty/missing question or bad JSON), `401`
(unauthenticated), `503` (disabled or provider absent), and on SSE `500` before
stream open if the response writer cannot flush (see
[Ask SSE without a flusher](selector-and-read-failures.md#semantic-evidence-and-documentation-route-failures)).
Never echoes prompts, raw provider bodies, or credentials. Accepts shared
`ESHU_API_KEY` and scoped tokens: inner tool dispatches run through the
caller's scoped-route gate (`scopedHTTPRouteSupportsTenantFilter`), so
non-allowlisted whole-graph routes return `403` to the runner and surface as
unsupported tools.

## Answer-narration status seam — hot-path evidence

`StatusHandler.NarrationPosture` is an optional `func() status.AnswerNarrationStatus`
field that wires `GET /api/v0/status/answer-narration` to the in-memory
governance-resolved posture from the `POST /api/v0/ask` narration path.

## Semantic evidence routes

Optional LLM-assisted provenance exposed as bounded durable facts; never
promoted into deterministic documentation, code, service, deployment, or graph
truth.

| Route | Purpose |
| --- | --- |
| `GET /api/v0/semantic/documentation-observations` | Lists redacted semantic documentation observations from durable facts. |
| `GET /api/v0/semantic/code-hints` | Lists non-canonical opt-in semantic code hints from durable facts. |

- **Filters and paging:** require at least one anchor/filter (`scope_id`, `repo`,
  `provider_profile_id`, `source_id`, `fact_id`, `freshness_state`,
  `admission_state`, or `corroboration_state`). Ordered by
  `observed_at DESC, fact_id DESC`, `limit` `1..200`, returning `truncated` and
  `next_cursor`. Without `generation_id`, reads active generations only
  (`states` includes `no_active_generation` when absent); explicit `generation_id`
  reads that exact generation, including superseded rows. `generation_binding`
  names the mode/generation while `truth.freshness` labels historical, pending,
  or unavailable state. Offset cursors do not pin a generation across rollovers.
- **Provenance and redaction:** rows carry `truth_basis` (`semantic_observation`
  or `code_hint`), source/chunk/provider profile, prompt/redaction versions,
  policy/freshness/admission/corroboration states; never raw prompts,
  credentials, handles, or private provider bodies.
- **Source ACL enforcement:** optional `source_acl_state` (`allowed`, `denied`,
  `partial`, `missing`, `stale`; omitted when source asserted no claim) drives
  fail-closed `access_disposition`: `denied` sets `access_disposition: access_denied`,
  `permission_denied: true`, `content_withheld: true` (text/evidence refs
  stripped); `partial` sets `content_withheld: true`; `stale` and `missing`
  disclose state; `allowed` or no-claim stays `visible`. Truth labels
  (`freshness_state`, `admission_state`, `corroboration_state`,
  `missing_evidence`, `unsupported_reason`) are preserved on withheld rows.
- **Failures:** fixed messages (`500`/`499`), reader-fence `503` with
  `Retry-After`, and `501` when unconfigured or unsupported; see
  [Semantic evidence and documentation failures](selector-and-read-failures.md#semantic-evidence-and-documentation-route-failures).

## Semantic search route

`POST /api/v0/search/semantic` (MCP `search_semantic_context`) runs bounded
derived retrieval over persisted active-generation curated search documents for
one repository corpus.

| Field | Required | Meaning |
| --- | --- | --- |
| `repo_id` | Yes | Canonical repository id or ingestion scope id (`git-repository-scope:<repo_id>`, resolved and returned as canonical `repo_id`). |
| `query` | Yes | Search text. |
| `mode` | Yes | `keyword`, `semantic`, or `hybrid`. |
| `limit` | Yes | Explicit top-K limit, max `100`. |
| `timeout_ms` | Yes | Explicit server-side retrieval timeout. |
| `service_id`, `workload_id`, `environment` | No | Narrower anchors inside the repository; `anchor.id` picks the smallest supplied in order `service_id` > `workload_id` > `repo_id` > `environment`. |
| `source_kinds` | No | Filter over `code_entity`, `repository_file`, `runtime_summary`, `semantic_context`. |
| `languages` | No | Filter matching `language:<lang>` labels (empty array = unfiltered; unmatched language returns empty `200`). |
| `rerank` | No | Opt into graph-neighborhood reranking over retrieved results (default `false`). |

### Embedder selection and modes

API, MCP, and reducer share embedder selection:
`ESHU_SEMANTIC_SEARCH_LOCAL_EMBEDDER=hash` or `local_hash` forces the
deterministic no-network profile; `auto_hash` uses it when no governed
`search_documents` provider profile is configured; otherwise one eligible
governed profile (or `ESHU_SEMANTIC_SEARCH_PROVIDER_PROFILE_ID` when several
exist) supplies embeddings. Persisted vector sidecars are used only when
provider profile id, source class, model id, dimensions, content hash, and
vector index version match; incompatible/missing vectors report degraded state.

- `keyword`: BM25 over persisted postings (`retrieval_state=keyword_only`).
- `semantic`: requires active embedder (`503 backend_unavailable` without one);
  returns `search_method=vector`, `retrieval_state=semantic_active` when vectors
  are ready.
- `hybrid`: falls back to BM25 (`retrieval_state=hybrid_degraded`) without an
  embedder, or fuses BM25 + vectors with RRF (`search_method=rrf_hybrid`,
  `retrieval_state=hybrid_active`).

### Corpus state, facets, reranking, and authorization

Responses carry `rank`, `score`, `search_method`, `retrieval_state`,
`corpus_state`, `indexed_document_count`, `corpus_limit` (`0` = no request-time
cap), `corpus_may_be_truncated`, `facets.languages`, shaped search documents
with graph handles, `truth_scope`, `freshness`, and `failures`:

- **`corpus_state`:** `empty` (no documents in scope — `empty` wins over
  `truncated`; exact answer), `truncated` (bounded read may not cover corpus),
  or `populated` (`results: []` means searched with no matches). Persisted index
  reports pre-filter `indexed_document_count`; local-hybrid reports post-filter
  size.
- **`facets.languages`:** page-scoped counts of `language:<lang>` labels over
  the returned result set (not corpus-wide totals).
- **Graph-neighborhood reranking (`rerank: true`):** permutes retrieved results
  using graph handles already on each document (no extra graph read). Adds
  top-level `rerank` (`state`: `applied`, `inactive`, or `stale_skipped`;
  `applied` bool), per-result `ranking_basis` (`baseline_rank`, `baseline_score`,
  `final_rank`, `graph_boost`, `contributions` with `kind`, `handle`, `weight`),
  and `recommended_next_calls` (`get_service_story`, `trace_deployment_chain`,
  `get_incident_context`, `explain_supply_chain_impact`,
  `build_evidence_citation_packet`). Fails closed to baseline order when not
  requested, no signal fires, or graph context is stale.
- **Authorization and failures:** scoped tokens intersect grants before reading
  (grantless token = empty `200`, out-of-grant `repo_id` = `404`, multiple active
  scopes for one canonical id = `409`). See
  [Compare and semantic search failures](selector-and-read-failures.md#compare-and-semantic-search-failures),
  [Search Retrieval Contract](../search-retrieval-contract.md), and
  [MCP Tool Contract Matrix](../mcp-tool-contract-matrix.md).
