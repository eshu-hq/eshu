# Operator Digest and Service Intelligence Report Contracts

This page specifies two deterministic, non-LLM operator handoff artifacts: the **Operator Digest** (`operator_digest.v1` / `operator_digest_artifact.v1`) for first-five-minutes onboarding and incident handoff, and the **Service Intelligence Report** for one-service top-to-bottom investigation. Both read only bounded Eshu surfaces, never run raw Cypher, never write graph state or call external providers, and never promote hints into graph truth.

## Operator Digest (`operator_digest.v1`)

The digest answers what Eshu knows, what it does not know yet, and which questions are worth asking next.

### Inputs and CLI Usage

Required inputs: `scope` (`repo:owner/name`, `service:name`, `workload:name`, `environment:name`, or `project:name`; empty scopes, URLs, and absolute paths are rejected) and `profile`. Optional: `max_sections`, `per_section_limit` (default `10`, max `50`), `question_limit` (default `8`, max `25`), and `freshness_floor` (default includes stale/building entries marked clearly).

```bash
eshu report --scope repo:owner/name --profile local_authoritative --json
eshu report --scope repo:owner/name --artifact-out operator-digest.repository.owner-name.local_authoritative.json
```

`eshu report` runs offline, writes `0600` artifacts with `--artifact-out`, and keeps stdout unchanged.

### Output Shape

`TestJSONKeyOrderMatchesContractDoc` in `go/internal/cli/opdigest` holds `eshu report` to exactly these eight top-level keys in this order (no `generated_at` in byte-identical digests):

| Field | Meaning |
| --- | --- |
| `schema` | Always `operator_digest.v1`. |
| `scope` | Redacted scope label and stable scope type. |
| `profile` | Runtime profile used to derive the digest. |
| `truth` | The lowest-authority truth or freshness state present in the included sections. |
| `sections` | Ordered digest sections, each with entries, limitations, and source references. |
| `suggested_questions` | Deterministic follow-up questions derived from section signals. |
| `limitations` | Artifact-level omissions, truncation, or unsupported surfaces. |
| `source_refs` | Route, tool, playbook, and evidence-handle references used by the renderer. |

### Shareable Artifact (`operator_digest_artifact.v1`)

`TestJSONKeyOrderMatchesContractDoc`'s `artifact` subtest holds `--artifact-out` to exactly these seven keys in this order:

| Field | Meaning |
| --- | --- |
| `schema` | Always `operator_digest_artifact.v1`. |
| `digest` | The embedded `operator_digest.v1` model. |
| `artifact` | Save metadata: stable artifact ID, writer kind, format, and validation status. |
| `redaction` | Redaction profile, version, applied rules, and any fields replaced with share-safe placeholders. |
| `source_refs` | Deduplicated route, MCP tool, CLI command, playbook, and evidence-handle references used by the digest. |
| `validation` | Determinism, schema, redaction, and public-safety validation results. |
| `limitations` | Artifact-level omissions, unsupported sections, truncation, stale data, or export-time warnings. |

Recommended filename: `operator-digest.<scope_type>.<scope_slug>.<profile>.json` (falls back to `scope-redacted`). Artifact and entry IDs are deterministic (never wall-clock time, randomness, hostnames, or local paths).

### Sections, Ordering, Safety, and Validation

Sections render in fixed order, sorted by severity/impact then stable handle, route/tool, and reason code (`truncated: true` when capped):
1. **Hub Services:** `entity`, `signals`, `truth_class`, `freshness`, `next_calls`.
2. **Cross-Domain Connections:** source/target entity, relationship family, evidence handle, confidence/ambiguity, truth class, freshness (unmaterialized links stay candidates/limitations).
3. **Ambiguity Review Queue:** multi-candidate selectors, unadmitted evidence, stale/building freshness, missing evidence, partial/truncated results.
4. **Freshness and Drift:** generation/lifecycle ref, freshness state, stale/building/unavailable/failed reason, bounded recovery call.
5. **Unmanaged or Orphaned Resources:** observed resource handle, source family, missing owner/repo signal, evidence handle, suggested investigation (renders unsupported/partial/candidate-only until canonical orphan surface lands).
6. **Suggested Questions:** fixed-template prompts with `id`, `question`, `source_signal`, `why`, `reason`, `target` (playbook ID, MCP tool, or HTTP route), `arguments`, `truth_expectation`, `evidence_refs`. Ordered severity -> unsupported/stale recovery -> hub drilldowns -> cross-domain citations -> onboarding follow-ups.

- **Safety & redaction:** Allow route names, MCP tool names, opaque evidence handles, relative repo paths, and reason codes. Never allow credentials/tokens, private hostnames/paths/usernames, unapproved source excerpts, prompts/provider responses, or unredacted account/customer IDs. If redaction strips the only value, keep `redacted: true` + limitation rather than dropping silently.
- **Validation:** Aborts writing if schema/fields/ordering fail, any entry/question lacks a source ref or reason, any ref dangles outside `source_refs`, redaction did not run, or denied values remain. Unsupported/partial/unavailable sections stay first-class output rather than failing the whole digest.

## Service Intelligence Report

Composes existing truth-labeled evidence for one service into five fixed, deterministic sections (pure function; same evidence -> byte-identical output):

| Section | Kind | Source route / truth |
| --- | --- | --- |
| Service identity (truth anchor) | `identity` | `get_service_story` (unknown service -> `unsupported`) |
| Code-to-runtime trace | `code_to_runtime` | `get_service_story` |
| Deployment and config influence | `deployment_config` | `get_service_story` / `compare_environments` |
| Supply-chain evidence | `supply_chain` | `get_supply_chain_impact_inventory` (`supply_chain.impact_findings.aggregate`) |
| Incidents, support, runbooks | `incidents_support` | `get_incident_context` (`incident.context.read`; requires unique catalog service resolution) |

- **Live API/MCP:** `GET /api/v0/services/{service_name}/intelligence-report` / `get_service_intelligence_report` populates all five sections from live read models (missing data or load errors leave a section `unsupported` with fallback rather than fabricating "no findings"/"no incidents").
- **Offline CLI:** `eshu service-report --from service-story.json [--supply-chain-from supply-chain.json] [--json]` composes from captured envelopes (or stdin) with `incidents_support` marked `unsupported`.
- **Honesty & guided investigations:** Each section embeds an [Answer Packet](answer-packets.md) (`supported`, `partial`, or `unsupported`; empty/unsupported sections drop confident summaries and carry a limitation + bounded next call; any partial/unsupported section marks the report `partial`). Composition derives non-speculative suggested investigations from observable bases: `missing_evidence` -> `build_evidence_citation_packet`, `stale_freshness` -> freshness next check, `ambiguous_target` -> `resolve_entity`, `unsupported_lane` -> section fallback, `high_impact_relationship` -> `get_relationship_evidence`.
- **Dogfood scorecard:** Six criteria enforced in CI (`unsupported_claim_avoidance`, `citation_coverage`, `truth_class_preservation`, `limitation_visibility`, `truncation_signaling`, `next_call_executability`; see [Answer Quality Scorecard](https://github.com/eshu-hq/eshu/blob/main/docs/internal/testing/answer-quality-scorecard.md)).

## Related Docs

- [Investigation Evidence Packets and Reading Eshu Answers](investigation-evidence-packet.md)
- [Answer and Visualization Packet Contracts](answer-packets.md)
- [Query Playbooks](assistant-guidance.md#query-playbooks)
- [First-Run Evidence, Bundles, and Citation Handles](first-run-evidence.md)
- [Truth Label Protocol](truth-label-protocol.md)
