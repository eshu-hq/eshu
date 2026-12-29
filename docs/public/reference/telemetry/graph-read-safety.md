# Graph-Read Safety, Snapshots, Census, Divergence, And Wait Gates

This page covers bounded graph reads, the infra aggregate read model, background graph-gauge snapshots, Neo4j id-anchor census, code-divergence signals, advisory-group projection, security-alert reconciliation impact waits, and supply-chain impact attachment waits.

## Bounded Graph-Read Safety And Caller Responses

Eshu applies one 10-second budget to every logical Neo4j/NornicDB read through `Neo4jReader` (earlier caller deadline wins; one retryable connectivity retry stays inside the original budget; startup/backfill reads use the same bounded reader; route outer budgets such as 30s read-only Cypher still bound non-graph work). Driver sessions close under a separate 1-second cleanup context, logging sanitized WARN `query.graph_read.session_close_failed` (`pipeline_phase="query"`, `failure_class="session_close_error"`) on failure.

Every route in `boundedGraphReadRoutes` (enforced against OpenAPI by `TestOpenAPIDocumentsBoundedGraphReadFailuresOnEveryGuardedRoute` in `eshu-api`, including `POST /api/v0/code/visualize` and `POST /api/v0/code/language-query` under capability `symbol_graph.language_entities`, plus read-only Cypher / `execute_cypher_query`, repository context/story, code/impact/infra/supply-chain/secrets-IAM routes) maps bounded failures onto stable envelopes without exposing Bolt addresses, Cypher text, or raw driver errors:

| Condition | HTTP status | Error code | Message |
| --- | --- | --- | --- |
| Reader budget expired | `504` | `backend_timeout` | `graph query exceeded its deadline` |
| Graph unavailable | `503` | `backend_unavailable` | `graph temporarily unavailable; retry after graph health is restored` |
| Postgres reader stale or dial/pool/identity timeout inside replay window | `503` | `backend_unavailable` | `database read temporarily unavailable; retry shortly` (non-timeout errors stay `500`; client disconnect answers `499`; see [HTTP API](../http-api.md#postgresql-reader-fence-failures) and [Traces](traces.md#failed-and-canceled-query-reads)) |

`Retry-After` is set only on transient verdicts (graph/reader `503`, checkpoint `503`, and auth identity-store `503` including `topology`), never on unconfigured-backend `503`s. Repository context and story map `503`/`504` for base lookup (`repositoryBaseCypher`) and headline counts/narrative/deployment pointers, bounding story narrative rows at 500 (`repositoryStoryStringRowLimit` -> `story_rows_truncated`, `answer_metadata.truncated=true`). Auxiliary panels (`infrastructure` bounded at 5,000 entities via `repositoryInfrastructureEntityLimit` -> `infrastructure_truncated`; plus `entry_points`, `languages`, `relationships`/`dependencies`, `relationship_overview`, `source_tool_breakdown`, `consumers`, `api_surface` with `detail_truncated`, and `queryRepoDeployableUnitRelationshipOverview`) degrade to `200` with `<read>_read_degraded` in `partial_reasons`/`limitations` and `failure_class` on `repository_query.stage_completed` / `service_query.stage_completed` (`artifacts.LoadDeploymentArtifactOverview` still discards errors silently). Unclassified backend errors return `ErrGraphQueryFailed` (`graph query failed`) while placing redacted driver detail on `neo4j.query` and `query.graph_read.error` (`ERROR`, or `WARN` for `Neo.ClientError.Statement.*`; fields `graph_read.error`, `graph_read.statement_fingerprint`, `graph_read.statement_head`, `graph_query_name`).

### Operator Signals, Redaction, And Shared Loops

- **Metric & spans:** `eshu_dp_neo4j_query_duration_seconds{operation="read"}` uses closed `outcome` (`success`, `slow`, `recovered`, `deadline`, `unavailable`, `caller_deadline`, `canceled`, `error`). `neo4j.query` carries `outcome`, `eshu.graph_read.attempts`, `eshu.graph_read.configured_deadline_ms`, `eshu.graph_read.query_name` (`querycontract.WithGraphQueryName`, default `unnamed`), and `eshu.graph_read.statement_fingerprint` (first 12 hex chars of sha256 of the redacted shape). Slow/deadline/unavailable reads emit `query.graph_read.warning` (`pipeline_phase="query"`, `failure_class`, `duration_seconds`, `graph_query_name`, `graph_read.statement_fingerprint`, `graph_read.statement_head` capped at 300 chars + `...[truncated]`).
- **Slow threshold:** Defaults to `1s`, configured via `ESHU_GRAPH_READ_SLOW_THRESHOLD` (invalid/non-positive logs `query.graph_read.invalid_slow_threshold` and falls back to `1s`).
- **Statement redaction (`go/internal/query/graph/statement`):** Replaces numeric literals (int, float, exponent, hex `0x..`, octal `0o..`, `_` separators, touching `-`, variable-length `*1..5` bounds) and single/double-quoted strings with `<REDACTED>`, strips `//` and `/* */` comments, collapses Unicode/ASCII whitespace, keeps keywords/labels/identifiers/`$parameters`, and fails closed on unterminated tokens. (Legacy NornicDB slow-query logs at `NORNICDB_SLOW_QUERY_THRESHOLD` / `NORNICDB_PPROF_ENABLED` on `NORNICDB_PPROF_LISTEN` omit single-quote redaction and per-database Bolt slow logs; collapse whitespace and redact single quotes to match `graph_read.statement_head`, or capture `/debug/pprof/profile`.)
- **Shared bounded-read loops:** Multi-label fallback loops (`POST /api/v0/infra/relationships`, NornicDB `GET /api/v0/entities/{entity_id}/context`) derive one shared 10s deadline via `querycontract.WithBoundedGraphReadDeadline(For)` (`context.WithTimeoutCause` distinguishes policy `deadline` from outer `caller_deadline`). Entity-context repo hydration gets its own separate bounded read. Spans record `eshu.entity_anchor_labels_tried`, `eshu.infra_scope_dialect` (`unscoped`, `shape_a`, `neo4j_list_exists`), `eshu.entity_anchor_probes`, and `eshu.entity_anchor_scoped_reads`; entity context logs `labels_tried`/`labels_total` (`1` on Neo4j indexed anchor) on handler-level errors.

## Infra Resource Aggregate Read Model

`GET /api/v0/infra/resources/count` and `/inventory` read content-derived infra nodes from Postgres `infra_resource_entities` (migration 109) when no rolling-upgrade fence mark is open (CloudResource, TerraformStateResource, TerraformModule, TerraformOutput, `category=cloud`, and scoped-token reads stay on `graph`):

| Metric | Labels | Meaning |
| --- | --- | --- |
| `eshu_dp_infra_inventory_reads_total` | `route` (`count`, `inventory`), `source` (`read_model`, `graph`) | Serving store per read. High unscoped `graph` outside `category=cloud` means migration 109 is missing or `dirty_repos > 0` (check `/admin/status` `infra_inventory`). |
| `eshu_dp_infra_inventory_derives_total` | `outcome` (`ok`, `skipped_not_installed`, `ok_unfenced_session`, `error`) | Content-writer derives (`derive_infra_inventory` stage log). `ok_unfenced_session` logs `infra_inventory.derive.unfenced_session` / startup `postgres.session_unfenced` when a pooler strips `eshu.infra_inventory_writer`. |
| `eshu_dp_infra_inventory_reconcile_total`, `eshu_dp_infra_inventory_reconcile_duration_seconds` | `outcome` (`match`, `suspect`, `repaired`, `fenced`, `error`) | Reducer reconcile (`reducer.infra_inventory_reconcile`, interval `ESHU_INFRA_INVENTORY_RECONCILE_INTERVAL`, enabled via `ESHU_INFRA_INVENTORY_RECONCILE_ENABLED`). `repaired` logs `infra_inventory.reconcile.drift`; `fenced` logs `infra_inventory.reconcile.fenced` (`eshu.infra_inventory.repos_fenced`). |
| `eshu_dp_infra_inventory_dirty_repos`, `eshu_dp_infra_inventory_dirty_oldest_age_seconds` | none | Open rolling-upgrade fence marks and oldest mark age. |

## Graph Gauge Snapshots

`eshu_dp_edges_by_source_tool`, `eshu_dp_files_by_language`, and `eshu_dp_graph_orphan_nodes` serve from background snapshots so slow graph reads never stall `/metrics` scrapes. Each gauge refreshes sequentially under `ESHU_GRAPH_GAUGE_REFRESH_TIMEOUT` (default `30s`) every `ESHU_GRAPH_GAUGE_REFRESH_INTERVAL` (default `5m`). A gauge emits nothing until its first success and expires its cached snapshot after `max(3 * interval, interval + timeout)` so downstream alerts (`EshuGraphOrphanNodesHigh`) never freeze on stale data, while `eshu_dp_gauge_snapshot_age_seconds` keeps reporting.

| Metric | Type | Labels | Use |
| --- | --- | --- | --- |
| `eshu_dp_gauge_snapshot_refreshes_total` | counter | `gauge` (`edges_by_source_tool`, `files_by_language`, `graph_orphan_nodes`, plus `reducer_*`/`ingester_*` Postgres families), `outcome` (`success`, `error`, `timeout`) | Refresh outcomes; failed refreshes log WARN (`failure_class=gauge_snapshot_refresh_error` / `gauge_snapshot_refresh_timeout`). |
| `eshu_dp_gauge_snapshot_refresh_duration_seconds` | histogram | `gauge`, `outcome` | Refresh wall time. |
| `eshu_dp_gauge_snapshot_age_seconds` | observable gauge | `gauge` | Current snapshot age (absent until first success). |

Alerts `EshuGraphGaugeSnapshotStale` and `EshuIngesterGaugeSnapshotStale` (`$ESHU_DEPLOY_CHECKOUT/observability/alerts.yaml`, `graph-orphan-prometheus-rule.yaml`) fire after 15m stale for 5m or 30m of failed refreshes with zero successes (update thresholds if changing `ESHU_GRAPH_GAUGE_REFRESH_INTERVAL` or `ESHU_POSTGRES_GAUGE_REFRESH_INTERVAL`).

## Id-Anchor Census

On Neo4j, `GET /api/v0/entities/{entity_id}/context` and MCP `get_entity_context` use only the schema-closed labeled anchor (no unlabeled fallback). The reducer runs one read-only `AllNodesScan` at startup and every `ESHU_ID_ANCHOR_CENSUS_POLL_INTERVAL` (default `1h`) under `ESHU_ID_ANCHOR_CENSUS_TIMEOUT` (default `2m`; disable with `ESHU_ID_ANCHOR_CENSUS_ENABLED=false`). Healthy reading: `eshu_dp_graph_id_anchor_unreachable_nodes == 0 and eshu_dp_graph_id_anchor_id_bearing_nodes > 0`.

| Metric | Type | Use |
| --- | --- | --- |
| `eshu_dp_graph_id_anchor_unreachable_nodes`, `eshu_dp_graph_id_anchor_id_bearing_nodes` | gauge | Unreachable id-bearing nodes (invariant `0`) and total id-bearing nodes from last successful pass (failed pass retains last good value). |
| `eshu_dp_graph_id_anchor_census_last_success_unixtime`, `eshu_dp_graph_id_anchor_census_passes_total`, `eshu_dp_graph_id_anchor_census_duration_seconds` | gauge / counter / histogram | Last success unix time, pass counts, and wall time by `outcome` (`ok`, `failed`; logs `id anchor census` WARN when nonzero, ERROR `id anchor census pass failed` with `failure_class=id_anchor_census_error`). |

Alerts (`observability/alerts.yaml`, `id-anchor-census-prometheus-rule.yaml`): `EshuGraphIDAnchorUnreachableNodes` (`max(unreachable) > 0 and max(id_bearing) > 0` for `2h`) and `EshuGraphIDAnchorCensusStale` (`time() - max(last_success) > 10800` or failed passes with zero `ok` in 3h, for `15m`). On nonzero unreachable nodes: check WARN `id anchor census`, run `ResidualByLabelsCypher` (`go/internal/graph/anchor`), locate the writer (via `go/tools/cmd/golden-corpus-gate -phase=writer-coverage`), and enforce `id == uid` or add a uniqueness constraint (`go/internal/query/entity/README.md`).

## Code Divergence

- **Fingerprint stage (`go/internal/parser/fingerprint`):** `eshu_dp_code_fingerprint_entities_total` (`language`, `outcome`: `fingerprinted`|`skipped`, `reason`: `below_floor`|`has_error`|`no_body`; absent keys mean "not fingerprinted", never "unique") and `eshu_dp_code_fingerprint_duration_seconds` (`language`). A `has_error` or p99 duration spike is a parser regression; `below_floor` is corpus shape.
- **Drifted-pair reducer (`go/internal/reducer/codedivergence`, `pack="code_drifted"`):** publishes `reducer_code_drifted_finding` facts, emitting `eshu_dp_correlation_rule_matches_total` (`admit_drifted`, `similarity_below_threshold`, `candidate_budget_exhausted`) and `eshu_dp_correlation_drift_detected_total` (`rule="admit_drifted"`, `drift_kind="drifted"`). Matches without detects means verification threshold rejected candidates; neither means candidate pipeline stalled (check `no_shingles` / `equality_duplicate`).

## Advisory Group Projection

`advisory_group_projection` projects qualifying canonical winners into thin `AdvisoryGroup` anchor nodes and existence-only `Repository -> AFFECTED_BY -> AdvisoryGroup` edges (empty winner sets delete the anchor). Before reconciling, the handler waits for the winners watermark to pass the intent's repair-cycle bound under non-counting `advisory_group_winners_watermark_not_ready`, escalating after 30m post-claim deferral to counting `advisory_group_winners_watermark_stale` (10m backstop, woken in-tx by resweep commit). During a bounded full sweep (`supply_chain_impact_winners_full_sweep`), staleness anchors on `max(deferralStart, sweep.updated_at)` (or `last_full_completed_at` post-sweep). No label carries a group, CVE, advisory, repo, or package ID.

| Metric | Labels | Meaning |
| --- | --- | --- |
| `eshu_dp_advisory_group_projection_groups_total` | `domain`, `outcome` | `projected`, `deleted`, `edgeless_with_winners` (anchor deleted), `failed`. |
| `eshu_dp_advisory_group_projection_edges_upserted_total`, `eshu_dp_advisory_group_projection_edges_retracted_total`, `eshu_dp_advisory_group_projection_nodes_deleted_total` | `domain` | `AFFECTED_BY` edges created/retracted and `AdvisoryGroup` nodes deleted. |
| `eshu_dp_advisory_group_projection_member_union_oversized_total`, `eshu_dp_advisory_group_projection_enqueue_failures_total` | `domain` | Member unions >32 IDs (still projected) and post-commit enqueue failures from `supply_chain_impact`. |
| `eshu_dp_advisory_group_projection_reconcile_duration_seconds`, `eshu_dp_advisory_group_projection_lag_seconds` | `domain` | Per-group reconcile wall time and enqueue-to-completion lag. |
| `eshu_dp_advisory_group_projection_first_claim_lag_seconds`, `eshu_dp_advisory_group_projection_post_claim_deferral_seconds`, `eshu_dp_advisory_group_projection_watermark_age_seconds`, `eshu_dp_advisory_group_projection_watermark_gap_seconds` | `domain` | Pre-claim lag (`ClaimedAt` = `last_attempt_at`), post-claim deferral time, watermark age, and bound-minus-watermark gap at wait verdicts. |
| `eshu_dp_advisory_group_projection_watermark_waits_total` | `domain`, `failure_class`, `attempt` (`1`, `2`, `3plus`), `origin` (`nvd`, `ghsa`, `other`) | Wait verdicts (payload `first_underlying_data_at` >30m reads stale immediately). |
| `eshu_dp_advisory_group_projection_watermark_deferral_marker_missing_total` | `domain`, `failure_class`, `reason` (`missing`, `unparsable`, `future_dated`) | Lost same-cycle first-deferral markers delaying stale detection by one 30m window. |
| `eshu_dp_advisory_group_projection_watermark_sweep_holds_total` | `domain`, `hold_state` (`active_sweep`, `stalled_sweep`, `post_sweep_drain`) | Wait verdicts evaluated under a bounded full winners resweep (INFO for active/post-sweep, WARN for `stalled_sweep` with `full_id`, `batches_done`, `deferral_anchor`, `stale`, `sweep_updated_at`, `last_full_completed_at`). |

Completion INFO log `advisory group projection completed` carries `scope_id`, `generation_id`, `group_count`, `winner_row_count`, `edges_created`, `edges_deleted`, `nodes_deleted`, `oversized_member_union_count`.

## Security Alert Reconciliation Impact Wait

`security_alert_reconciliation` probes same-generation `supply_chain_impact` settlement before loading evidence and emits `eshu_dp_security_alert_reconciliation_impact_wait_total{domain="security_alert_reconciliation",outcome}`:

| `outcome` | Meaning |
| --- | --- |
| `deferred_in_flight` | Same-generation `supply_chain_impact` is pending/retrying/claimed/running with life <30m old; defers non-counting (`failure_class=security_alert_reconciliation_impact_not_ready`, INFO `security alert reconciliation deferred: supply chain impact in flight for the same scope generation`). |
| `gave_up_unmatched` | Hit 3-attempt cap with no in-flight impact and not all succeeded; writes `unmatched` marked `impact_wait_outcome=gave_up_unmatched` (`sub_signal_impact_wait_gave_up=1`, WARN `security alert reconciliation gave up waiting for impact evidence and wrote unmatched decisions`). |
| `gave_up_bound_exceeded` | Hit cap while in-flight impact showed no life for 30m; writes `unmatched` marked `impact_wait_outcome=gave_up_bound_exceeded`. |
| `producer_settled` | All same-generation impact work succeeded with no match; writes untagged `unmatched` immediately (INFO `security alert reconciliation wrote unmatched decisions after supply chain impact settled with no matching finding`). |

Give-up rows expose `impact_wait_outcome` via `/api/v0/supply-chain/security-alerts/reconciliations` and MCP `list_security_alert_reconciliations` (see [3 AM Operator Runbook](../../operate/3am-operator-runbook.md)).

## Supply-Chain Impact Attachment Wait

Before issuing a fencing token or loading evidence, `supply_chain_impact` probes same-generation `sbom_attestation_attachment` work and emits `eshu_dp_supply_chain_impact_attachment_wait_total{domain="supply_chain_impact",outcome}` (silent when no attachment work exists or all succeeded/superseded; probe errors fail counting):

| `outcome` | Meaning |
| --- | --- |
| `deferred_in_flight` | Same-generation attachment work is active with life <30m old; defers non-counting (`failure_class=supply_chain_impact_sbom_attachment_not_ready`), parks a same-scope-generation `producer_domain_terminal` wait (`producer_domain=sbom_attestation_attachment`, woken by terminal Ack or 10m backstop), and logs INFO `supply chain impact deferred: sbom attestation attachment in flight for the same scope generation`. |
| `producer_failed` | Attachment dead-lettered/failed; impact ran without it (WARN `supply chain impact ran without a dead-lettered or failed sbom attestation attachment`). |
| `bound_exceeded` | In-flight attachment showed no life for 30m; impact ran without it (WARN `supply chain impact stopped waiting for an sbom attestation attachment past the bound and ran without it`). |

If `deferred_in_flight` climbs, inspect the INFO logs for `scope_id`/`generation_id` and `eshu_runtime_domain_oldest_age_seconds{domain="sbom_attestation_attachment"}`. After replaying a dead-lettered attachment (`producer_failed`/`bound_exceeded`), also replay that scope's `supply_chain_impact` item so attachment-backed findings appear without waiting for the next generation.
