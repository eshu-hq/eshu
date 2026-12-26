# First-Run Evidence, Bundles, and Citation Handles

This page covers Eshu's three share-safe evidence surfaces: the **first-run evidence report** (one onboarding run), the **portable evidence bundle** (`evidence_bundle.v1`, stack-wide support snapshot), and **evidence citation handles** (bounded pointers hydrated on demand). None of these is a canonical graph export, database backup, or raw source archive.

## First-Run Evidence Report

The first-run evidence report is a compact, human-readable onboarding artifact and support/debug packet built as a presentation layer over a single `eshu first-run` result (it never re-runs indexing or queries):

```bash
eshu first-run --report
eshu first-run --report --report-out first-run-evidence.md
eshu first-run --report-out first-run-evidence.json --report-format json

# Re-render offline from a saved --json envelope (or stdin)
eshu first-run --json > first-run.json
eshu first-run report --from first-run.json --format md
eshu first-run report --from first-run.json --format json --out evidence.json
```

### Indexing State and Contents

Indexing state is strictly `complete`, `partial`, `stale`, or `failed` (derived from readiness completeness, never process health; unknown/empty collapses to `failed`). Sections cover: `Outcome` (`succeeded` only when a bounded query returned; else `incomplete`), `Runtime shape` (`existing_api`, `local_binaries`, `docker_compose`, `unknown`), redacted endpoints, `Indexing state`, redacted target, `Readiness`, `First query` (summary + truth metadata), `Diagnosis`, `Missing evidence`, `Next commands` (Recommended follow-ups, including classified recovery steps), and `Docs`. Artifacts are written `0600`.

### First-Run Redaction Rules and Limits

Every URL, path, and free-text field (`readiness`, `query_summary`, `truth`, diagnosis, `next_commands`, `docs_links`) is scrubbed before entering the report:

- **URLs:** Strips `user:password@`, drops `#fragment` whole, and replaces values of credential-named query params (`token`, `api_key`, `access_token`, `authorization`, etc.) with `redacted` across `?`, `&`, `;`, and single-layer percent-encoded nested query strings (empty values like `?token=` stay untouched; unparseable endpoints are masked).
- **Paths and text:** Repository targets reduce to `.../<name>`. Free text between URLs strips `key=value` and `Header: value` (to end of line) credential shapes as `[redacted]`, including placeholders; read `next_commands` as descriptions, not copy-paste commands.
- **Not caught by structure rules:** Credentials in URL path segments (including `%23` literals), unrecognized param names (`?session=...`), bare secrets in prose without a key, credentials trailing after a URL on the same line as a header, or double-encoded separators (`%253F`).

## Portable Evidence Bundle (`evidence_bundle.v1`)

`evidence_bundle.v1` packages answer packet summaries, investigation packet summaries, capability/surface handles, readiness/freshness state, missing evidence, and bounded reproduce calls into one JSON snapshot.

```bash
# Offline deterministic fixture bundle
eshu evidence bundle export --scope repo:demo/service --out evidence-bundle.json

# Live stack-wide snapshot from status endpoints (no LLM/provider creds needed)
eshu evidence bundle export --live --out evidence-bundle.json

# Validate before sharing or after receiving
eshu evidence bundle validate --from evidence-bundle.json
```

- **HTTP API and Console:** `GET /api/v0/evidence/bundle` and Console `Admin -> Evidence bundle` emit the exact same live artifact as `--live` ([Live Evidence Bundle](http-api/evidence-and-supply-chain.md#live-evidence-bundle)). Because the bundle is stack-wide, it rejects scoped-bearer tokens and non-owner browser sessions (including hosted multi-tenant admin sessions).
- **Missing evidence:** Per-kind fact counts are not exposed by status endpoints, so live bundles record a `fact_counts` entry under `missing_evidence`.
- **Top-level fields:** `schema_version` (`evidence_bundle.v1`), `bundle_id` (content hash, not a tamper seal), `identity`, `source`, `redaction`, `contents` (plus live-only `contents.pipeline_state` and separate `contents.semantic_provider_state`), `missing_evidence`, `reproduce`, `bounds`, and `validation`.
- **Redaction screening:** Rejects private endpoints, credentials/keys, raw prompts/transcripts, local absolute paths, bare `host:port` endpoints (including `.cluster.local` and private hosts straight after a colon such as `repo:db.internal:5432`), and hosted-governance redaction canaries. Deliberate exception: unique-local IPv6 directly after a colon (`peer:fd00::1`) is not screened to avoid false positives on public IPv6 hextets (it is screened after a space, bracket, or value start). Screening is pattern-based (`screened_*`), not a formal guarantee; always re-run `eshu evidence bundle validate` on received files instead of trusting `"status": "passed"` in the body.

## Evidence Citation Handle Contract

Evidence citation handles are stable, bounded pointers passed to `POST /api/v0/evidence/citations` or MCP `build_evidence_citation_packet`. Hydration reads only what the current query profile and backing store allow; handles never authorize new scope, call providers, or carry raw payloads.

### Compatibility and Bounds

- Existing `file` (`{kind, repo_id, relative_path, start_line, end_line, evidence_family, reason}`) and `entity` (`{kind, entity_id, repo_id, evidence_family, reason}`) wire shapes remain backward-compatible; new fields are additive and optional.
- Bounds: at most `500` requested handles and `50` hydrated citations per packet. Deterministic ordering: normalize, deduplicate by full identity, preserve caller order, and report truncation before validating past the page probe.
- `AnswerPacket` and `VisualizationPacket` may carry handles only when the source response already provided the required fields; builders never query stores, invent IDs, or copy citation excerpts into visualization nodes.

### Handle Kinds

The current runtime hydrates `file` and `entity`; the remaining kinds define the additive expansion path (reserved fields: `fact_id`, `resolved_id`, `finding_id`, `packet_id`, `provider`, `provider_incident_id`, `slot`, `scope_id`, `service_id`, `cve_id`, `advisory_id`, `package_id`, `repository_id`, `subject_digest`):

| Kind | Required fields | Source store | Redaction and permission rules |
| --- | --- | --- | --- |
| `file` | `repo_id`, `relative_path` | `content_files` | Preserve file auth; cap excerpts and respect line bounds. |
| `entity` | `entity_id` | `content_entities` | Preserve entity auth; never synthesize missing line ranges. |
| `fact` | `fact_id` | `fact_records` | Reducer-approved summary only; never raw payload; hide denied doc facts/secrets. |
| `relationship` | `resolved_id` | `resolved_relationships` | Reuse relationship drilldown auth; no graph re-queries. |
| `documentation_finding` | `finding_id` | Doc finding read model | Reuse doc permission predicates; denied rows hidden without counts. |
| `documentation_packet` | `packet_id` | Doc packet read model | Reuse freshness/permission checks; omit document bodies and proposed edits. |
| `incident_slot` | `provider`, `provider_incident_id`, `slot` | Incident read model | No provider API calls; scope required on ambiguity; strip raw payloads. |
| `supply_chain_finding` | `finding_id` | Supply-chain impact read model | Reuse suppression visibility and scoped filters. |

### Missing Handles and Implementation Gates

- Known kind missing required fields -> bad request. Unavailable, denied, stale, or out-of-profile rows -> `missing_handles` (retaining identity + reason; never an empty citation). Unknown kind -> `missing_handles` with unsupported reason once expanded normalization lands.
- Recommended next calls stay bounded (e.g., `GET /api/v0/evidence/relationships/{resolved_id}`, `get_incident_context`, `GET /api/v0/supply-chain/impact/findings`).
- New handle kinds require unit tests (normalization, dedupe, bounds, missing/unsupported), bounded store/redaction tests, HTTP/MCP parity tests, packet pass-through tests, span observability evidence, and performance proof at 500/50 caps.

## Related Docs

- [CLI Reference](cli-reference.md)
- [Answer Packet Contract](answer-packets.md)
- [Investigation Evidence Packet Contract](investigation-evidence-packet.md)
- [Operator Digest Contract](operator-digest.md)
- [First Successful Run](../getting-started/first-successful-run.md)
