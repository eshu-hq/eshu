# Answer and Visualization Packet Contracts

Answer packets and visualization packets are first-class composition layers built over existing canonical query responses (`ResponseEnvelope`, `TruthEnvelope`, `ErrorEnvelope`). Neither replaces the canonical envelope, re-queries the graph, widens authorization scope, or introduces a new truth taxonomy. Read [Truth Label Protocol](truth-label-protocol.md) and [First-Run Evidence, Bundles, and Citation Handles](first-run-evidence.md) first.

## Answer Packet (`AnswerPacket`)

An `AnswerPacket` (served by the extracted `eshu-api` satellite over the canonical `ResponseEnvelope`) turns query truth into a prompt-ready response plan while keeping the canonical envelope addressable (`result_ref` / optional `result`) and evidence handles intact.

### Field Contract

| Field | Contract |
| --- | --- |
| `prompt_family` | Canonical prompt-family / capability identifier aligned with the conformance matrix. |
| `question` | Normalized canonical question. |
| `primary_tool` / `primary_route` | Optional MCP tool or HTTP route that produced the result. |
| `truth_class` | Derived classification (`deterministic`, `derived`, `fallback`, `semantic_observation`, `code_hint`, `unsupported`). |
| `summary` | Human-readable answer. **Must be empty or non-confident** whenever `supported` is `false`. |
| `supported` | `false` when required evidence is unavailable (`unsupported_capability`, `index_building`, `ambiguous`, `scope_not_found`, or no evidence). |
| `partial` | `true` when usable but incomplete (truncated, stale, or missing evidence). |
| `result_ref` / `result` | Reference (`eshu://tool-result/envelope`) and optional compact copy of canonical envelope `data`. |
| `truth` | Copy of `TruthEnvelope` (absent only for unsupported error-built packets). |
| `limitations`, `truncated`, `missing_evidence` | Bounded caveats, result truncation, and unresolved evidence handles. |
| `evidence_handles`, `citation_ref` | Addressable handles in the [citation handle](first-run-evidence.md#evidence-citation-handle-contract) shape and optional citation packet URI. |
| `recommended_next_calls` | Bounded follow-up calls (`tool`, `route`, `playbook`, `reason`, non-sensitive `arguments`/`params`). |
| `unsupported_reasons` | Non-empty whenever `supported` is `false` or `partial` is `true`. |

### Truth Classes (`TruthLevel` × `TruthBasis`)

Evaluated in strict order:
1. No `TruthEnvelope` -> `unsupported`
2. `basis == semantic_facts` and `level == exact` -> `semantic_observation`
3. `basis == authoritative_graph` and `level == exact` -> `deterministic`
4. `basis == no_backend_read` -> `fallback`
5. `basis == content_index` and `level != exact` -> `code_hint`
6. `level == fallback` -> `fallback`
7. Otherwise -> `derived`

### Supported, Partial, Unsupported, and Freshness Causality

- **Supported path:** Built from a successful `ResponseEnvelope`; copies `truth`, classifies `truth_class`, and sets `partial = true` on truncation, staleness, or missing evidence. An empty evidence set on an evidence-centric capability (`NoEvidence`) marks the packet `partial`, never a confident "no".
- **Unsupported path:** Built from an `ErrorEnvelope`; sets `supported = false`, `truth_class = unsupported`, leaves `summary` empty, populates `unsupported_reasons`, and may include `recommended_next_calls`.
- **Freshness causality:** When `truth.freshness` carries a proven `cause` ([Truth Label Protocol](truth-label-protocol.md#freshness-causality-stale-is-not-wrong)), it is folded into the partial reason (e.g., `underlying data is stale (cause: reducer_backlog)`) and `next_check` is added to `recommended_next_calls`. No cause is ever invented.
- **Caching:** Vary caches on request payload, `truth.level`, and `truth.freshness.state`.

### Additive `answer_metadata` and `data.answer_packet`

Story and investigation routes attach additive `answer_metadata` (`schema_version: "answer_metadata.v1"`) with `evidence_handles`, `missing_evidence`, `limitations`, `truncated` (including `coverage.candidate_pool_truncated` and `deadline_truncated`), `coverage`, `partial_reasons` (carrying `result_truncated` on pool-stop or deadline-partial pages), and `recommended_next_calls`:
- `GET /api/v0/services/{service_name}/story` (also emits `data.answer_packet`, `service.story`)
- `GET /api/v0/repositories/{repo_id}/story`
- `POST /api/v0/code/topics/investigate` (also emits `data.answer_packet`, `code.topic`)
- `POST /api/v0/impact/change-surface/investigate`
- `GET /api/v0/incidents/{incident_id}/context` (also emits `data.answer_packet`, `incident.context`)
- `POST /api/v0/compare/environments`

MCP resource blocks carry the canonical envelope byte-for-byte; `data.answer_packet` lives inside that envelope data for API/MCP parity.

## Visualization Packet (`VisualizationPacket`)

Implemented in `eshu-api` (visualization packet, story, and evidence shaping). A `VisualizationPacket` transforms an already-authorized `service_story`, `evidence_citation`, or `incident_context` response into a bounded, explainable subgraph without running Cypher or querying stores.

### Privacy, Stable IDs, and Payload Limits

- **Privacy and auth invariant:** Pure transformation of the caller's existing response; never opens content, widens scope, fabricates labels, or embeds citation excerpts into nodes.
- **Deterministic IDs:** Node IDs (`viznode:...`) hash canonical entity/handle identity, never iteration order (`service_id`/`service_name`; privacy-safe `canonical_key` else repo observation `id`; `entity_id` else `repo_id` + `relative_path`; `provider` + `provider_incident_id` [+ slot]). Edge IDs (`vizedge:...`) hash `(source, target, relationship)`.
- **Bounds (`stable_id` ordering):** `MaxNodes = 60`, `MaxEdges = 120`. Dropped nodes populate `truncation.dropped_node_ids` and `dropped_node_count`; dangling edges and excess edges are dropped and counted in `dropped_edge_count`. Already-truncated source responses propagate `truncation.truncated = true` with a limitation.

### Field Contract and Views

| Field | Contract |
| --- | --- |
| `view` | `service_story`, `evidence_citation`, `incident_context`, or `unsupported`. |
| `title`, `supported` | Optional subject; `supported: false` returns `view: "unsupported"` with `limitations` and `recommended_next_calls` (never errors opaquely). |
| `nodes` | `id`, `type`, `label`, optional `category`, primary `role` + `roles[]`, privacy-safe `canonical_key`, `scope_key`/`scope_keys[]`, `truth_label`, compatibility `evidence_handle` + `evidence_handles[]`. |
| `edges` | `id`, `source`, `target`, `relationship`, strongest deterministic `truth_label`, compatibility `evidence_handle` + `evidence_handles[]`. |
| `truth`, `limits`, `truncation`, `limitations`, `recommended_next_calls` | Copied `TruthEnvelope`, bounds (`max_nodes`, `max_edges`, `ordering`, `node_count`, `edge_count`), drop counts, caveats, and bounded follow-ups. |

View derivation rules:
- **`service_story`:** Workload is the single service anchor (`service_identity`); repository nodes/edges come from `evidence_graph`, `upstream_dependencies`, and `downstream_consumers`. Repositories reconcile only on matching privacy-safe `canonical_key` (never by label), preserving all source-proven `roles`, `scope_keys`, and `evidence_handles`; collapsed duplicate edges keep the strongest supported `truth_label`.
- **`evidence_citation`:** One node per resolved citation with handle fields only (no synthetic edges, no excerpt body).
- **`incident_context`:** One anchor node plus `evidence_path` slot nodes connected by `EVIDENCE_PATH` edges carrying per-slot `truth_label`.

### API and MCP Usage

Derive a packet over an existing response via HTTP `POST /api/v0/visualizations/derive` or MCP `derive_visualization_packet`, passing `{view, source_response, source_truth}` and receiving `{visualization_packet}` inside the canonical envelope (copying `source_truth` to both envelope and packet truth).
