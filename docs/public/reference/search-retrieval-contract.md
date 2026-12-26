# Search Retrieval Contract and Semantic Enrichment Posture

This page defines Eshu's bounded search retrieval contract (`go/internal/searchretrieval`) over curated `EshuSearchDocument` records and the optional, policy-gated **semantic enrichment posture**. Deterministic collection, parsing, reducer projection, graph reads, API responses, MCP tools, and documentation verification never require an LLM provider.

## Search Retrieval Contract

### Request, Candidate, and Runner Contracts

Every retrieval request (`Runner.Retrieve`) requires `query`, `scope` (narrowest anchor wins: service > workload > repository > environment), `mode` (`keyword`, `semantic`, or `hybrid`), `limit`, and `timeout_ns`. Requests missing any field are rejected before any backend runs.

Backends return only curated `EshuSearchDocument` records with stable `document.id`, >= 1 non-empty graph handle, and finite scores (never raw graph nodes, arbitrary properties, provider payloads, log lines, traces, or dashboard JSON). `BuildResponse` sorts by score descending and `document.id` ascending, counts any non-`derived` result as a false canonical claim, and records an internal `Observation` (no high-cardinality anchor IDs as metric labels). `Response.SearchbenchResults` feeds `go/internal/searchbench` recall/precision/nDCG scoring.

### Backends and Hybrid Re-Rankers

- **NornicDB hybrid prototype (`go/internal/searchnornicdb`):** Internal-only `SearchText` adapter requiring `hybrid` mode, `SemanticContext` label filter, `fallback_triggered=false`, post-checked scope, and `derived`/`read_model`/`fresh` labels. No whole-graph fallback.
- **Postgres keyword baseline (`go/internal/searchpostgres`):** Internal benchmark adapter (`keyword` only, repository scope required).
- **In-process hybrid (`go/internal/searchhybrid`):** Pure-Go BM25 (`keyword`), local cosine (`semantic`), and RRF (`hybrid`, degenerating to BM25 without embedder), caching embeddings by content hash and signaling overflow via `index_overflow` + `truncation`.
- **`find_code` and content hybrid re-rank (`CodeHybridRanker`, `ContentHybridRanker`):** Reorder already-retrieved, authorized lexical pages (up to 200 rows via `RankAll`, emitting `query.hybrid_rerank` span) for `find_code`, `search_entity_content`, and `search_file_content` using **only** the process-local deterministic `searchembed.HashEmbedder` (never a governed external provider embedder, preventing source-text egress). Tags reordered rows with `search_backend=hybrid` and `page_position`; falls back unchanged to lexical order on exact lookups (`exact=true`), `< 2` rows, non-single-repo scope, or disabled semantic search.
- **Cross-page relevance walk (`rank_cursor`):** Opt-in stateless cursor on `find_code` or `search_entity_content` walking the first 200 rows of one repo lane (`graph_name`, `hybrid` rounded to 8 sig digits + `entity_id`, or `lexical`). Re-runs auth per page; returns `409 basis_changed` or `409 order_changed` on drift (hybrid score bits are CPU-architecture-dependent), and `400` on positive offset, non-single-repo, file search, or missing ranker. See [Relevance Walk](http-api/code.md#relevance-walk).

### Persisted Postgres Search Index and Public Route

`EshuSearchIndexStore` serves `POST /api/v0/search/semantic` and MCP `search_semantic_context` from active-generation BM25 tables (`eshu_search_index_documents`, `eshu_search_index_terms`, `eshu_search_index_stats`) joined through `ingestion_scopes.active_generation_id`:

- **Embedder selection (shared by API, MCP, reducer):** `ESHU_SEMANTIC_SEARCH_LOCAL_EMBEDDER=hash|local_hash` forces deterministic no-network local vectors; `auto_hash` uses one governed `search_documents` provider profile when configured else local hash; unset auto-selects one governed profile (if multiple eligible profiles exist, `ESHU_SEMANTIC_SEARCH_PROVIDER_PROFILE_ID` must pick one or startup fails closed).
- **Vector sidecar & process-local LRU cache:** Reducer writes active-generation vectors to Postgres sidecar tables. API/MCP use them only when profile ID, source class, model ID, dimensions, content hash, active generation, and index version match (`VectorRetrievalAuto`: exact cosine below threshold, angular-LSH + exact rerank above; reports `semantic_active` or `hybrid_active`, otherwise explicit degraded/unavailable state). Process-local LRU cache (default 8, max 32 entries, single-flight coalescing, no TTL/negative caching, cold on restart) validates the durable Postgres tuple before every reuse and after every build.
- **Public surface:** Requires `repo_id`, `query`, `mode`, `limit` (capped at 100), and `timeout_ms`; optional service/workload/environment/`source_kinds` filters; scoped-token fail-closed before storage access (empty grants -> empty page, out-of-grant -> not found). Production embedder-backed retrieval also requires [Semantic Hybrid Search Admission](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/semantic-hybrid-search-admission.md).

## Semantic Enrichment Posture

### No-Provider Invariant

No provider is a fully supported default state. When unconfigured, `semantic_extraction` status reports `state=unavailable` and `reason=provider_not_configured`; deterministic collection, parsing, reducer truth, API/MCP reads, and docs verification stay healthy and unaffected.

### Provider Profiles and Source Policy Gate

- **Provider profiles (`ESHU_SEMANTIC_PROVIDER_PROFILES_JSON`):** Inventory metadata plus credential handle only (never raw keys or tokens). Supported `provider_kind`: `anthropic`, `openai_compatible`, `deepseek`, `gemini`, `bedrock`, `azure_openai`, `ollama`, `internal_gateway`. Supported `source_classes`: `documentation`, `diagrams_images`, `tickets_chat`, `code_hints` (plus `search_documents` for governed search embeddings, gated by [Hosted Search Embedder Gate](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/hosted-search-embedder-gate.md)). Credential source kinds: `environment_variable` (env var name), `kubernetes_secret`, `vault_secret_handle`, `cloud_workload_identity`, `local_dev_profile`. Raw key-like strings are rejected. Status renders profile ID/kind/model/endpoint profile/credential source kind and booleans only — never handles, keys, prompts, responses, or private URLs.
- **Source policy (`ESHU_SEMANTIC_EXTRACTION_POLICY_JSON`):** Profiles and policy intersect. Provider egress requires explicit `egress.mode` (`restricted` with provider/source-class allow rules, or explicit `broad` opt-in with no provider rules), matching `rules[]` (profile ID, source class, scopes, `source_allowlist`, chunk/token/cost limits, `redaction` mode/policy ref, `retention` posture such as `metadata_only`/`prompt: none`/`response: hash_only`), and allowed origin ACL state. Missing, empty, disabled, or denied policy fails closed.

### Observations and Code Hints vs. Canonical Truth

- **`semantic.documentation_observation`:** LLM-assisted provenance, never an admitted documentation finding by itself (may appear as bounded `related_facts` without incrementing finding counts). Explicit readback: `GET /api/v0/semantic/documentation-observations` / `list_semantic_documentation_observations` (no raw prompts/responses).
- **`semantic.code_hint`:** Non-canonical triage hint (`promotion_policy=requires_deterministic_evidence`); never creates or overwrites canonical graph entities or edges. Explicit readback: `GET /api/v0/semantic/code-hints` / `list_semantic_code_hints`.
- **Operator checks:** Inspect `/admin/status`, `/api/v0/status/semantic-extraction`, or MCP `get_semantic_capability_status` to confirm redacted profiles, separate `credential_configured` vs. `source_policy_configured` booleans, and aggregate-only queue/budget/audit readbacks.

## Verification

```bash
cd go && go test ./internal/searchretrieval ./internal/searchdocs ./internal/searchbench ./internal/searchnornicdb ./internal/searchpostgres ./internal/searchhybrid -count=1
```

## Related Docs

- [Truth Label Protocol](truth-label-protocol.md)
- [Health, Readiness, and Runtime Admin API](health-readiness.md)
- [Environment Variables and Configuration](environment-variables.md)
- [Search Benchmark Evidence](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/search-benchmark-evidence.md)
