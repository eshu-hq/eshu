# Investigation Evidence Packets and Reading Eshu Answers

This page covers how to read Eshu's truth signals across API, MCP, and CLI answers, and specifies the portable `investigation_evidence_packet.v2` artifact for auditing and sharing multi-layer investigations. Read [Truth Label Protocol](truth-label-protocol.md) and [Answer and Visualization Packet Contracts](answer-packets.md) for the underlying envelope and view types.

## Reading Eshu Answers

Every Eshu answer carries truth labels, freshness, limitations, evidence handles, and recommended next calls across two layers:

- **`ResponseEnvelope` (`data`, `truth`, `error`)** — canonical machine-readable source of truth (opt in on HTTP with `Accept: application/eshu.envelope+json`).
- **`AnswerPacket` (`summary`, `truth_class`, `supported`, `partial`, handles, next calls)** — prompt-facing view built over the envelope (never replaces it).

Read any answer in order:
1. **`supported`** — `false` is an expected refusal when the active profile or evidence cannot answer honestly (never a confident sentence).
2. **`truth_class`** — folds `truth.level` (`exact`, `derived`, `partial`, `fallback`) and `truth.basis` (`authoritative_graph`, `semantic_facts`, `content_index`, `hybrid`, `runtime_state`, `no_backend_read`) into one label: `deterministic`, `semantic_observation`, `derived`, `code_hint`, `fallback`, or `unsupported`.
3. **`summary`** — empty/non-confident when `supported` is `false`.
4. **`partial`, `truncated`, `limitations`, `missing_evidence`, `unsupported_reasons`** — empty evidence on an evidence-centric capability is `partial`, never a confident "no".
5. **`truth.freshness.state`** — `fresh`, `stale` (usable, revalidate), `building` (still materializing, often with `index_building`), or `unavailable`. Caches must vary on payload, `truth.level`, and `truth.freshness.state`.
6. **`evidence_handles` / `citation_ref` and `recommended_next_calls`** — hydrate handles via `POST /api/v0/evidence/citations` or MCP `build_evidence_citation_packet` (max 500 input handles / 50 citations, Postgres content store only); follow read-only first-class tools (never raw Cypher).

### MCP Envelope vs. Text Summary

MCP `tools/call` responses include a bounded text summary (convenience only), an `application/eshu.envelope+json` resource block, and normally `structuredContent`. When duplicating the envelope into `structuredContent` would exceed the 64 KiB byte budget, MCP keeps the full envelope in the resource block with `isError: false`; if even the resource exceeds the budget, it returns `mcp_response_over_budget`. Programmatic clients must read `structuredContent` or the resource JSON, never parse the text summary.

### Expected Refusal and Error Codes

| Error code | Meaning |
| --- | --- |
| `unsupported_capability` | Active profile cannot answer honestly (names current and required profiles). High-authority queries never silently downgrade to `fallback`. |
| `index_building` | Index still materializing; retry once settled. |
| `ambiguous` | Multiple candidates matched; disambiguate with the recommended call. |
| `scope_not_found` / `not_found` | Requested scope or entity is not indexed. |
| `capability_degraded` | Answered at reduced authority; inspect `truth.level` and `freshness`. |
| `backend_unavailable` / `overloaded` | Graph backend unavailable or shedding load; retry with backoff. |

### Worked Examples (HTTP and CLI)

```bash
# Local CLI human output (appends truth summary when not exact)
eshu find name AdmitWorkload

# Local HTTP canonical envelope
curl -s http://localhost:8080/api/v0/services/payments-service/story \
  -H 'Accept: application/eshu.envelope+json'

# Hosted HTTP canonical envelope (same contract, bearer auth)
curl -s "https://eshu.example.com/api/v0/services/payments-service/story" \
  -H 'Accept: application/eshu.envelope+json' \
  -H "Authorization: Bearer ${ESHU_API_KEY}"
```

## Investigation Evidence Packet Contract (`investigation_evidence_packet.v2`)

Implemented in `go/internal/apicontract/packet/{envelope,build,validate}.go`. Where `AnswerPacket` is a view over one response, `investigation_evidence_packet.v2` is a portable, source-backed, instant local artifact separating what was observed (`source_facts`), what the reducer decided (`reducer_decisions`), and graph answers (`graph_answers`), with `reproduce` naming the exact route/tool/command to regenerate the evidence.

### Evidence Layers and Referential Integrity

Every top-level layer is always present (empty arrays preserved):

| Layer | Field | Meaning |
| --- | --- | --- |
| Identity & Truth | `identity`, `truth`, `freshness` | Family, sorted canonical scope keys, question, generation, profile, backend, basis, plus copied `TruthEnvelope` and freshness label. |
| Answer | `answer` | `truth_class`, `summary`, `supported`, `partial`, `unsupported_reasons`. |
| Raw evidence | `source_facts` | Observed facts before reducer decisions (identity, family, collector, generation, bounded summary, optional citation handle). |
| Reducer decisions | `reducer_decisions` | Admission/correlation/drift verdicts (`admitted`, `rejected`, `ambiguous`, `stale`, `missing_evidence`) with `source_fact_ids`. |
| Graph truth | `graph_answers` | Materialized edges/hops (`present`, `truth_class`, backing `source_fact_ids`). |
| Citations & Gaps | `citations`, `missing_evidence` | Addressable [citation handles](first-run-evidence.md#evidence-citation-handle-contract) (never raw payloads) and unresolved hops with bounded drilldowns. |
| Semantic (opt-in) | `semantic_observations` | Policy-gated provider observations (`AllowSemantic` required; `basis` becomes `semantic_augmented`; never alters deterministic layers or carries truth labels). |
| Governance | `reproduce`, `bounds`, `redaction`, `validation` | Bounded reproduce calls, per-layer caps/truncation, `share_safe_v2` redaction posture, and contract-gate checks. |

- **Referential integrity:** Every `source_fact_ids` reference in `reducer_decisions` or `semantic_observations` must resolve to a `fact_id` or `stable_key` in `source_facts`, or packet construction fails.
- **Determinism:** `packet_id` (`investigation-evidence-packet:<sha256>`) hashes identity plus evidence content; the packet core never reads the wall clock.

### Supported Families, CLI, HTTP, and MCP Parity

All three surfaces share `NewInvestigationEvidencePacket` (same truth labels, missing-evidence behavior, refusal mapping, and `share_safe_v2` redaction). MCP dispatch is transport-only over the HTTP routes. Every surface accepts `max_source_facts` as a lowering-only cap (attempts to raise caps above defaults clamp back to defaults: `200` source facts / reducer decisions / graph answers / missing-evidence hops, `50` semantic observations, `50` citations).

| Family | Status | HTTP route | MCP tool | Required scope |
| --- | --- | --- | --- | --- |
| `supply_chain_impact` | Implemented | `GET /api/v0/investigations/supply-chain/impact/packet` | `export_supply_chain_impact_packet` | Finding ID or bounded advisory/package/repository/image/workload/service selector (scoped tokens require an authorized repo selector). |
| `deployable_unit` | Implemented | `GET /api/v0/investigations/deployable-unit/packet` | `export_deployable_unit_packet` | `scope_id` and `generation_id`; optional `repository_id`/`repo_id` narrows to one repository anchor. |
| `drift` | Implemented | `GET /api/v0/investigations/drift/packet` | `export_cloud_runtime_drift_packet` | `scope_id` (or `account_id`/`project_id`/`subscription_id`); optional `provider`, `cloud_resource_uid`. |
| `service_context` | Planned | — | — | Service dossier (code, deployment, incidents). |

CLI export writes owner-only (`0600`) `json`, `md`, or `html` artifacts:

```bash
eshu investigation export \
  --family supply_chain_impact \
  --subject advisory_id=GHSA-xxxx-yyyy-zzzz \
  --subject package_id=pkg:golang/example.com/vuln \
  --format md --out impact.md

eshu investigation export \
  --family deployable_unit \
  --subject scope_id=<ingestion-scope> --subject generation_id=<generation-id> \
  --subject repository_id=<repository-id> --format md --out deployable-unit.md

eshu investigation export \
  --family drift --subject scope_id=<account-or-project> --subject provider=aws \
  --format md --out drift.md
```

- `deployable_unit` reads `GET /api/v0/evidence/admission-decisions` (`deployable_unit_correlation`), exposing `admitted`, `ambiguous`, `rejected`, and `stale` candidates explicitly; canonical writes appear as present graph edges.
- `drift` reads `POST /api/v0/cloud/runtime-drift/findings` (orphaned/unmanaged -> `rejected`, ambiguous -> `ambiguous`, unknown -> `missing_evidence`; matched Terraform addresses appear as `MANAGED_BY_TERRAFORM` edges).

### Refusal Packets and Redaction

Unanswerable requests return a valid refusal packet (`answer.supported = false`, empty confident summary, populated `unsupported_reasons`):

| Refusal state | API/MCP error code |
| --- | --- |
| `unknown_family` | `invalid_argument` |
| `scope_not_found` | `scope_not_found` |
| `profile_unsupported` | `unsupported_capability` |
| `backend_unavailable` | `backend_unavailable` |

Every packet declares `share_safe_v2` (`addressable_handles_only`, `reducer_approved_summaries`, `no_raw_fact_payloads`, `no_transport_metadata`), mirroring [Operator Digest Contract](operator-digest.md).

## Related Docs

- [Truth Label Protocol](truth-label-protocol.md)
- [Answer and Visualization Packet Contracts](answer-packets.md)
- [Query Playbooks](assistant-guidance.md#query-playbooks)
- [Operator Digest Contract](operator-digest.md)
- [MCP Tool Contract Matrix](mcp-tool-contract-matrix.md)
