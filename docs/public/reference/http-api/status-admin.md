# HTTP Status And Admin Routes

Use these routes to answer three questions: is the process healthy enough to
serve, is the latest index checkpoint complete, and does an operator need to
replay, skip, refinalize, reopen, retire, or inspect durable work?

## Health And Readiness

- `GET /health` reports API process health after dependency initialization. It
  does not prove the latest index run finished.
- `GET /healthz`, `GET /readyz`, `GET /admin/status`, and `GET /metrics` are
  the mounted service-local admin surface (`docs/openapi/runtime-admin-v1.yaml`,
  separate from the public `/api/v0` schema).

`/admin/status` includes bounded runtime sections when mounted:

- `queue.provenance_edge_identity_upgrade_applied` and
  `queue.provenance_edge_identity_upgrade_required`: reports migration 096
  compatibility fence state and affected reducer work requiring a compatible
  writer (a nonzero count after apparent ACK identifies an incompatible old
  reducer being requeued).
- `registry_collectors`: aggregate OCI and package-registry collector status
  (never leaks registry hosts, repository paths, package names, tags, digests,
  account IDs, metadata URLs, or credentials). Package-registry rows include
  `metadata_targets` counts (`planned`, `completed`, `skipped`, `stale`,
  `failed`, `rate_limited`) with skipped reasons `unsupported_metadata_source`,
  `registry_not_found`, `metadata_too_large`, `malformed_metadata`, and
  `credentials_missing`.
- `aws_cloud_scans`: per-collector-instance, account, region, and service-kind
  scanner status (commit, API calls, throttles, warnings, budget/credential
  flags, failure-class counts; `aws_cloud_scans_truncated` and
  `aws_cloud_scan_limit` when capped; no raw resource IDs, ARNs, event IDs, or
  payloads).
- `domains`: per-domain queue backlog (`domain_backlogs_truncated` and
  `domain_backlogs_limit` when capped).
- `aws_freshness`: AWS Config/EventBridge freshness backlog (`oldest_queued_age`,
  `oldest_queued_age_seconds`, `deferred_count`; deferred future-`not_before`
  triggers count in `queued` and `deferred_count` but are excluded from
  `oldest_queued_age`).
- `semantic_extraction`: optional LLM-assisted semantic extraction status
  (`state=unavailable`, `reason=provider_not_configured` when off; deterministic
  paths unaffected). Configured `provider_profiles[]` report redacted profile
  metadata only; queue, budget, and audit readbacks are aggregate-only with no
  source/chunk IDs, prompts, responses, principals, or credentials.
- `collector_generation_dead_letters`: aggregate pre-projector collector
  generation commit failures (counts, replay-requested, replay attempts, oldest
  age; no payloads, paths, or credentials).

## Index Status

- `GET /api/v0/status/index` and legacy alias `GET /api/v0/index-status` share
  one handler returning the checkpoint summary.
- `GET /api/v0/status/hosted-readiness` (MCP `get_hosted_readiness`): fail-closed
  hosted operator report (JSON default, `?format=text` summary). Returns
  `state=ready` only when status snapshot, hosted collector instances, queue
  drain, collector completion, shared projection backlog, graph readback,
  non-zero repository readback, and leftover workload checks all pass;
  otherwise `state=not_ready` with stable `failure_classes[]` and redacted
  diagnostic pointers.
- `GET /api/v0/status/collector-readiness` (alias `GET /api/v0/collector-readiness`,
  MCP `get_collector_readiness`): per-collector-family promotion readiness
  (promotion state, reducer readback, evidence counts, last proof time,
  blockers, next action; scoped tokens see family-level readiness only;
  [terminal fetch failures](collector-terminal-failure.md) fail the instance).
- `GET /api/v0/status/governance` (MCP `get_hosted_governance_status`): redacted
  hosted governance readback from `ESHU_GOVERNANCE_*` and semantic aggregate
  status (`mode`, `state`, `source_kind`, `policy_revision_hash`, `identity`,
  `tenancy`, `egress`, `semantic`, `extensions`, `redaction`, `retention`,
  `audit`, `all_scope_route_policy`, counts, reason codes). Local development
  reports `local_no_policy` / `policy_not_configured`; hosted reports
  `disabled`, `partial`, `enforcing`, `stale`, or `invalid`. An unrecognized
  non-empty `ESHU_GOVERNANCE_MODE` reads back as `mode=unrecognized`, reason
  `governance_mode_unrecognized`, `all_scope_route_policy.grant_bound_routes=refused`
  without echoing the configured string. Never exposes raw policy JSON,
  tenant/workspace/repo/source IDs, endpoints, prompts, responses, or tokens.
  Private audit sink searches must bind event type, actor/scope class,
  decision, reason code, correlation ID, and a narrow time window.
- `GET /api/v0/status/semantic-extraction`: semantic capability status and
  truth envelope (fenced read selects semantic queue, budget, and audit only).
- `GET /api/v0/status/answer-narration`: optional presentation-status surface
  (default unavailable/disabled, `deterministic_fallback_available=true`,
  `canonical_truth_affected=false`; low-cardinality state/reason/policy hash/
  retention/validator metadata only; never calls providers or mutates packets).
- `GET /api/v0/repositories/{repo_id}/coverage`: durable repository coverage
  rows for one repository.

The full index status payload includes:

- `status`, `reasons`, `repository_count`, `repository_count_by_state`
  (`indexed` vs `stub`), `repository_retirements` (aggregate open-row counts,
  oldest pending age, last completion — no IDs), `queue`, `queue_blockages`,
  `coordinator`, `scope_activity`, `aws_materialization` (per-domain
  `pending`, `blocked`, `retrying`, `dead_letter`, `failed`, `in_flight`,
  `outstanding` counts using domain names only; `queue_blockages[]` keeps
  per-prerequisite rows such as `cloud_resource_uid:canonical_nodes_committed`),
  `semantic_extraction`, and `terraform_state` (`warning_summary[]` with
  `warning_kind`, `reason`, `scope_class` such as `s3`/`local`/`unknown`,
  `severity`, `actionability`, `count`; bounded `recent_warnings[]` with
  `source_handle`, `safe_locator_hash`; `state_missing`/`state_too_large` are
  blocking; only pipeline, index, runtime `/admin/status`, and `cmd/admin-status`
  read Terraform-state evidence so Terraform read failures do not affect other
  status routes).
- `active_work_source`, `terraform_state_source`, and `coordinator_source`
  objects (see [Active work source](#active-work-source)).

Run-scoped completeness routes such as `/api/v0/index-runs/{run_id}` are not
part of the shipped public contract.

### Scoped index status and blockage fence holder

A scoped-token caller on `GET /api/v0/status/index` or `/api/v0/index-status`
does not read the status snapshot and receives no `active_work_source` or
`terraform_state_source`. Its only read is the granted-repository count in the
graph (empty grant returns `0` without a graph query):

```json
{
  "version": "...",
  "scoped": true,
  "repository_count": 1,
  "completeness_state": "scoped_repository_count_only",
  "withheld_sections": ["status", "reasons", "queue", "queue_blockages",
    "coordinator", "scope_activity", "aws_materialization",
    "semantic_extraction", "terraform_state", "repository_count_by_state",
    "repository_retirements"]
}
```

For both unscoped and scoped callers, a graph outage on the repository count
answers retryable `503` with `Retry-After`, a graph deadline answers `504`, an
unconfigured graph answers `503` without `Retry-After`, and any other count
failure answers fixed `500` (`index status repository count failed` /
`scoped index status repository count failed`), never a silent `0`.

Each `queue_blockages[]` row carries `holder_domain`: the reducer domain of the
live claimed or running row holding that conflict fence (for example
`supply_chain_impact`), or `""` when no lease holds the fence (such as a
missing readiness requirement). Only the domain name is exposed (no work-item
or scope ID). The text report prints `holder_domain=<domain>` after
`conflict_key` when non-empty.

### Hosted readiness leftover workload nodes

`GET /api/v0/status/hosted-readiness` (and `get_hosted_readiness`) includes the
`workload_identity_leftovers` check, which fails with `legacy_workload_nodes`
while pre-repository-scoped name-only `Workload` nodes (`workload:<name>` with
no `generation_id`, no referencing `WorkloadInstance`, and a matching scoped
twin with `generation_id` defined by the same repository — comparing ASCII-trimmed
names and repo IDs) remain:

| Field | Value |
| --- | --- |
| `name` | `workload_identity_leftovers` |
| `state` | `fail` when any exist or detection read fails; `unknown` when no verdict; else `pass` |
| `failure_class` | `legacy_workload_nodes`, or `legacy_workload_detection_unavailable` on read failure |
| `detail` | `<N> name-only Workload nodes with a scoped twin (pre-#5385 leftovers)` or `no name-only Workload nodes with a scoped twin` |
| `next_diagnostic` | `POST /admin/retire-legacy-workloads {"dry_run":true}` on the reducer admin port and the retirement runbook |

The count is a lower bound (`N+`) if the read hit its 5,000-candidate cap
(dry runs examine at most 1,000 nodes and report only `eligible` ones). The
check runs after `query_readback` passes and fails closed on read errors (WARN
`hosted readiness legacy workload detection failed`, no error text in body).
Detection is validated on Neo4j only: on any other graph backend (including an
unset `ESHU_GRAPH_BACKEND`) or when 5,000 candidates yield zero leftovers, the
check reports `unknown` with no `failure_class`. Clear leftovers via the
[leftover retirement runbook](https://github.com/eshu-hq/eshu/blob/main/docs/internal/runbooks/legacy-workload-retirement-runbook.md).

## Pipeline, Collector, And Ingester Status

- `GET /api/v0/status/collectors` (legacy alias `GET /api/v0/collectors`)
- `GET /api/v0/status/pipeline`
- `GET /api/v0/status/ingesters`, `GET /api/v0/status/ingesters/{ingester}`
  (legacy aliases `GET /api/v0/ingesters`, `GET /api/v0/ingesters/{ingester}`; default `repository`;
  see [Ingester status routes](repositories-ingesters-bundles.md#ingester-status-routes))

`/api/v0/status/collectors` classifies each collector runtime using coordinator
registration, durable direct status, and active persisted `source_facts`,
`reducer_facts`, or `clean_scan` evidence (active non-`stream_dropped`
zero-fact generations report `health=observed`, `observation_count=0`, blocker
`"clean scan completed with zero facts"`), keeping real `source_systems` (e.g.
`collector_kind=documentation` with `source_systems=["confluence"]`; git facts
as `collector_kind=git`). Registration states: `coordinator_managed`,
`direct_mode`, `disabled`, `unregistered`, `profile_gated`. Central API status
cannot discover arbitrary Kubernetes pods lacking coordinator or durable direct
status rows.

### Source pacing

The `coordinator` section of pipeline, collector, ingester, and hosted-readiness
payloads carries `source_pacing[]` (`SourcePacing` in OpenAPI), with one row
per source system under per-source reducer backpressure (withheld from scoped
callers like other process-global aggregates):

| Field | Present | Meaning |
| --- | --- | --- |
| `source_system` | Always | Observed or slowed source system (e.g. `git`, `vuln-intel`). |
| `slowed` | Always | Shared latch truth: engages when >= `ESHU_SOURCE_BACKPRESSURE_DEPTH_FLOOR` claimable rows exceed engage age; releases when fewer exceed release age. |
| `reason` | When slowed | Why intake slowed (`source_behind`). |
| `oldest_claimable_age`, `oldest_claimable_age_seconds` | Always | Age of oldest claimable outstanding reducer row (rows waiting on canonical readiness phases excluded). |
| `claimable_depth` | Always | Count of claimable outstanding reducer rows across all ages. |
| `engaged_since` | When slowed | Timestamp when current engagement started. |
| `stuck` | When stuck | `true` when engagement outlasted `ESHU_SOURCE_BACKPRESSURE_MAX_ENGAGEMENT` with >= floor rows still older than release age; evaluated by processes holding `ESHU_SOURCE_BACKPRESSURE_*` thresholds (or served from stored summary), omitted otherwise. |

## Active work source

Status routes (`pipeline`, `index`/`index-status`, `ingesters`,
`hosted-readiness`, `operations`, `freshness-causality`,
`operator-control-plane`, `evidence/bundle`, and runtime `/admin/status` JSON;
absent for scoped `index`/`operations`) carry `active_work_source` reporting
whether queue, stage, backlog, blockage, and latest-failure data came from the
stored summary row or live SQL. Routes that render none of those sections
(`collectors`, `collector-readiness`, `governance`, `semantic-extraction`,
`answer-narration`) omit it.

| Field | Meaning |
| --- | --- |
| `source` | `model` (valid stored row), `live` (reader off), or `live_fallback` (stored row unservable; whole active-work fallback). |
| `reason` | `fresh`, `flag_off`, `missing`, `not_installed` (migration 161 absent), `version`, `row_count`, `stale`, or `decode`. |
| `as_of` | Timestamp when counts were true (stored `as_of` or live snapshot clock). |
| `age_seconds` | Database-clock age at read (`0` for live reads; negative skew clamped to `0`). |
| `stale` | Always `false` on HTTP routes (stale rows fall back to live with `reason: stale`); `true` only on runtime `/metrics` scrapes. |

- **`terraform_state_source`:** same five keys on `pipeline`, `index`/
  `index-status`, and `/admin/status` JSON (absent on routes skipping Terraform
  evidence and scoped `index`). Written independently by the reducer, so one
  report may mix `model` and `live` across markers. `observed_at` uses the
  collector clock and can exceed `as_of`; no ages are advanced at read.
- **`coordinator_source`:** same five keys on `pipeline`, `index`/`index-status`,
  `ingesters`, `hosted-readiness`, and `/admin/status` JSON, backed by the
  independent `coordinator_snapshot` row (bounded by collector instances and
  statuses, avoiding linear `workflow_work_items` scans). Oldest-pending,
  oldest-retry, and oldest-claim ages advance by row age at read, and
  next-retry delay decreases (clamped at `0`). Counts reflect retained rows
  (`ESHU_WORKFLOW_COORDINATOR_WORK_ITEM_RETENTION_AGE`, `0` disables pruning).
  Writer duration metric:
  `eshu_dp_status_summary_writer_pass_duration_seconds{model_key="coordinator_snapshot"}`.
- **Staleness and activation:** stored rows older than
  `ESHU_STATUS_SUMMARY_STALE_AFTER` (default `33s`, invalid fails startup) are
  never served on HTTP routes; concurrent HTTP fallbacks share one live query.
  Database errors abort and fail the status read instead of falling back. The
  reader (`ESHU_STATUS_SUMMARY_READ_ENABLED`) is off by default (`source: live`,
  `reason: flag_off`) and requires the reducer writer
  (`ESHU_STATUS_SUMMARY_WRITER_ENABLED`). Monitor
  `eshu_dp_status_summary_read_total{source,reason}`.
- **Runtime `/metrics` scrape:** with reader on, `/metrics` never runs the live
  statement (serves fresh row, or newest decodable stale row with ages advanced,
  or empty summary if undecodable); with reader off, serves a servable stored
  row or runs live (`reason: flag_off`). Gauges:
  `eshu_runtime_status_summary_stale{service_name,model_key}` (`0` fresh, `1`
  otherwise) and `eshu_runtime_status_summary_age_seconds{service_name,model_key}`
  (`NaN` for empty), for `model_key="active_work_summary"` and
  `model_key="coordinator_snapshot"`. DB errors set
  `eshu_runtime_status_snapshot_available 0`.

## Live Operations Board

`GET /api/v0/status/operations` returns the complete bounded board (exact truth)
for all-scopes operators. Scoped callers receive only live-activity rows for
granted repositories/scopes with repository and worker identities redacted,
omitting `health`, `collectors`, `stage_summaries`, `domain_backlogs`, and
`queue` (`completeness_state=scoped_live_activity_only`, named in
`withheld_sections`, derived truth).

## Operator Control-Plane Read Model

`GET /api/v0/status/operator-control-plane` (MCP `get_operator_control_plane`)
projects the `/api/v0/status/pipeline` snapshot in memory into one responder
read model with zero extra DB/graph cost:

- `queue`: depth (`total`, `outstanding`, `pending`, `in_flight`, `retrying`,
  `dead_letter`), `claim_latency` (`overdue_claims`, `oldest_outstanding_age`,
  `coordinator_oldest_pending`), and `stuck` (`oldest_outstanding_age`,
  `blocked_conflicts`). Fact work-item and shared-projection ages measure from
  `COALESCE(reopened_at, created_at)` (reopened/replayed/redriven items stamp
  `reopened_at`; expired-lease redrives keep their earlier age).
- `reducer_domains`: per-domain backlog rows, highest pressure first
  (`retrying`, `dead_letter`, `oldest_age`).
- `collector_families`: per-family promotion verdict (`promotion_state`,
  `health`, `claim_state`, `reducer_readback`, `last_observed_at`, `telemetry`).
- `dead_letters`: `queue_dead_letter`, `by_domain`, `collector_generation`, and
  `latest_failure` (`failure_class`, `domain`).
- `retry_policies`: active per-stage retry policy summary.

Correlation labels (`scope_id`, `generation_id`, `domain`, `collector_kind`,
`failure_class`) match [Telemetry](../telemetry/index.md). Scoped tokens get
`scoped: true` with `work_item_id`, `scope_id`, `generation_id`,
`display_name`, and `blockers` withheld while counts, ages, `failure_class`,
and `domain` stay visible.

## Component Extension Inventory

`GET /api/v0/component-extensions?limit=100` (MCP `list_component_extensions`,
CLI `eshu component inventory --limit <n> --json`) and
`GET /api/v0/component-extensions/{component_id}/diagnostics` (MCP
`get_component_extension_diagnostics`, CLI `eshu component diagnostics
<component-id> --json`) read `ESHU_COMPONENT_HOME` and component trust policy
on the server runtime. When unset or unreadable, they return `503`
`component_registry_unavailable`. List responses bound by `limit` (default
`100`, max `500`) with `count`, `total_count`, `truncated`, and safe metadata
(`config_handle`, activation/trust states; never manifest/config host paths,
credentials, or raw config). Community index membership is discovery only, not
trust.

## Collector Extraction Readiness

`GET /api/v0/collector-extraction-readiness?limit=100` and
`GET /api/v0/collector-extraction-readiness/{family}` (MCP
`list_collector_extraction_readiness` / `get_collector_extraction_readiness`,
CLI `eshu component extraction-readiness [family] --json --verbose`) return
static advisory classifications (`keep_in_tree`, `extraction_candidate`,
`blocked`, `external_ready`), criteria, and blockers with `limit` (default
`100`, max `500`), `count`, `total_count`, `truncated`, and `404 not_found` for
untracked families. Reads no runtime/graph/registry state.

## Fact Schema Versions

`GET /api/v0/fact-schema-versions?limit=200` and
`GET /api/v0/fact-schema-versions/{fact_kind}?candidate=2.0.0` (MCP `list_fact_schema_versions` /
`get_fact_schema_version`, CLI `eshu component schema-versions [--check
fact_kind=version] --json`) expose the static in-binary core schema registry
(`limit` default `200`, max `500`; `404 not_found` for unknown core kinds).
`candidate` classifies compatibility as `supported`, `unsupported_major`,
`unsupported_minor`, or `unknown_kind`. See
[Fact Schema Versioning](../fact-schema-versioning.md).

## Generation Lifecycle Drilldown

`GET /api/v0/freshness/generations` (capability `freshness.generation_lifecycle`,
MCP `get_generation_lifecycle`, CLI `eshu freshness generations`) returns
ordered (`observed_at DESC, generation_id ASC`) generation lifecycle rows.
Optional filters: `scope_id`, `repository` (canonical repo ID),
`collector_kind`, `source_system`, `generation_id`, `status` (`pending`,
`active`, `superseded`, `completed`, `failed`), `limit` (default `50`, max
`500`, `limit+1` probe for `truncated`). Each row carries scope identity,
`current_active_generation_id`, `is_active`, `trigger_kind`, `freshness_hint`,
timestamps, per-generation `queue_status`, and `latest_failure` (plus
`prior_failure` when superseded/reclaimed/noted rewrote an earlier failure,
never `details` text). Unmatched named selectors return `scope_not_found` or
`not_found`. Pending/in-flight generations set `freshness.state=building`.
Scoped tokens see granted scopes only (ungranted returns not-found); all-scope
tokens follow the `ESHU_GOVERNANCE_MODE` policy (`403` under
`hosted_multi_tenant` or unrecognized mode).

## Changed-Since Delta

`GET /api/v0/freshness/changed-since` (capability `freshness.changed_since`,
MCP `get_changed_since`, CLI `eshu freshness changed-since`) diffs a prior
generation against the current active generation keyed by `stable_fact_key`.
Requires exactly one of `scope_id` or `repository` (both = `400`) and one of
`since_generation_id` or `since_observed_at` (RFC 3339), plus optional
`sample_limit` (default `25`, max `200`). Categories (`files`,
`content_entities`, `facts`) report exact counts (`added`, `updated` by SHA-256
payload digest multiset ignoring `content_entity.indexed_at` and excluding
`reducer_*`, `unchanged`, `retired`, `superseded`) and bounded `samples` with
`truncated`. Returns `scope_not_found` / `not_found` on missing scope/baseline,
`unavailable=true` when no active generation exists,
`unavailable_reason=retention_expired` when pruned, or
`unavailable_reason=baseline_not_comparable` (with `since_is_delta` /
`current_is_delta`) if either generation is a delta. Scoped and all-scope
authorization match `/freshness/generations`.

### Service-scope changed-since

`GET /api/v0/freshness/services/changed-since` (capability
`freshness.service_changed_since`, MCP `get_service_changed_since`, CLI
`eshu freshness service-changed-since`) diffs a per-service materialization
lineage (`service_materialization_generations`, one active generation per
`(scope_id, service_id)`) over `service_evidence_snapshots` keyed by
generation-independent `service_evidence_key` across seven families:
`ownership`, `deployment`, `runtime`, `dependencies`, `docs`, `incidents`, and
`vulnerabilities` (payloads fingerprinted with stored MD5; retired and
superseded never collapse into `unchanged`).

- **Parameters:** required `service_id` (exact) and `since_generation_id`;
  optional `scope_id` and `sample_limit` (default `25`, max `200`). Response
  carries `service_id`, `scope_id`, `unattributed`, `since_generation_id`,
  `current_active_generation_id`, and `categories[]`.
- **Lineage selection and `409` ambiguity:** with `scope_id`, reads that scope
  (`service_not_found` if ungranted or empty). Without `scope_id`, serves the
  sole admitted lineage with an active generation; multiple admitted active
  lineages (or multiple attributed lineages when none is active) answer
  `409 ambiguous` with `error.details` (`status`, `service_id`, sorted
  `scope_ids` capped at 20, `truncated`) — never guesses. Legacy unattributed
  lineages are readable by unscoped callers only when no attributed active
  lineage exists (`unattributed=true`, empty `scope_id`). Unknown `service_id`
  returns `service_not_found`; unknown/cross-lineage `since_generation_id`
  returns `not_found`; absent active generation returns `unavailable=true`.
- **Authorization:** scoped tokens/sessions bind grants in SQL (ungranted
  `service_id` returns `service_not_found`); all-scope callers follow
  `ESHU_GOVERNANCE_MODE` (`403` under `hosted_multi_tenant`/unrecognized).
  Production loaders for `incidents` and `vulnerabilities` await durable
  provider-to-catalog joins; emitter, category, delta, and nil-tolerant loader
  seams are live.

## Historical Metrics

`GET /api/v0/metrics/timeseries?metric={name}&window={24h}&step={30m}` returns
an ordered `points: [{ t, v }]` series for `ingest_rate`, `queue_depth`,
`dead_letters`, `graph_nodes`, `graph_edges`, `query_p50`, `query_p95`, or
`query_p99` (`400` if missing/unsupported). `window` defaults to `24h` (max
`30d`); `step` defaults to `30m` (min `10s`; `window / step <= 2,000`).

The API queries Prometheus `query_range` using the enabled `prometheus_mimir`
instance in `ESHU_COLLECTOR_INSTANCES_JSON` (disambiguated by
`ESHU_PROMETHEUS_MIMIR_COLLECTOR_INSTANCE_ID`) for Eshu's own data-plane
self-metrics (`eshu_dp_facts_committed_total`, `eshu_dp_queue_depth`,
`eshu_dp_canonical_nodes_written_total`, `eshu_dp_canonical_edges_written_total`,
`eshu_http_request_duration_seconds_bucket`). The target Prometheus/Mimir must
scrape Eshu's `/metrics` endpoints (default port `9464`, gated by
`ESHU_PROMETHEUS_METRICS_ENABLED`); otherwise queries succeed with zero points.

| `truth.freshness.state` | Meaning | `truth.level` |
| --- | --- | --- |
| `unavailable` | No metrics source is configured. | `fallback` |
| `building` | Source configured and query succeeded, but no samples matched yet. | `derived` |
| `fresh` | Query returned one or more points. | `derived` |

## Durable Admin Controls

Failed steps answer fixed messages, never backend error text: see
[Admin route failures](selector-and-read-failures.md#admin-route-failures).
Backfill, dead-letter, skip, and reindex accept an optional
[Idempotency-Key header](#admin-idempotency-key-header).

- `POST /api/v0/admin/refinalize`: re-enqueues scope generations for projection
  and reports `skipped_scopes`, `delta_active_scopes`, and
  `reindex_requests_written` (`409 blocked/claim_fence_busy` if fence busy).
- `POST /api/v0/admin/reindex`: records a fleet or per-repository reindex
  watermark for git ingesters ([Reindex requests](../reconciliation-sweep.md#reindex-requests)).
- `GET /api/v0/admin/reindex/progress?scope_id=...`: read-only watermark
  progress check (see [Reindex progress](#reindex-progress)).
- `POST /api/v0/admin/recover-generations`: re-drives wedged `active` scopes
  over existing facts (no re-clone) via `scope_ids` or `{"all_scopes": true}`
  (mutually exclusive; one idempotency key cannot cover both; see
  [Rebuild the graph from facts](../../operate/graph-rebuild-from-facts.md)).
  Reports `status`, `enqueued`, `scope_ids`, five reset counters
  (`reducer_work_deleted`, `shared_intents_reopened`,
  `readiness_phases_cleared`, `generations_retired`,
  `shared_projection_acceptance_cleared`), and three reports (`skipped_scopes`,
  `delta_active_scopes` recording per-repo reindex watermarks for git
  default-branch delta scopes, and `reindex_requests_written` with up to 10
  `scope_ids`). A `duplicate: true` retry omits the counters and reports.
- `GET /api/v0/admin/shared-projection/tuning-report`: shared-projection
  backlog tuning report.
- `POST /api/v0/admin/replay`, `POST /api/v0/admin/dead-letter`,
  `POST /api/v0/admin/skip` (dead-letters <=100 pending/retrying/failed repo
  rows; [scope selector](#admin-scope-selector)),
  `POST /api/v0/admin/backfill`, `POST /api/v0/admin/reopen`
  ([completed work reopen](#completed-work-reopen)),
  `POST /api/v0/admin/repository-retirements`
  ([repository retirement](#repository-retirement)).
- `POST /api/v0/admin/work-items/query`, `POST /api/v0/admin/decisions/query`,
  `POST /api/v0/admin/replay-events/query`,
  `POST /api/v0/admin/dead-letters/query`,
  `POST /api/v0/admin/input-invalid-facts/query`,
  `POST /api/v0/admin/changed-since/poisoned-links/query`. Work-item query,
  dead-letter, and skip responses include `operator_note` and `prior_failure`
  (`status`, `failure_class`, `failure_message`, `updated_at`) from
  `failure_details` when present (cleared by replay).
- `GET /api/v0/admin/delta-union/completeness`: read-only delta-union
  completeness report ([Delta-base union](https://github.com/eshu-hq/eshu/blob/main/docs/internal/runbooks/graph-delta-union.md)).
- `POST /api/v0/admin/collector-failures/acknowledge` and
  `/acknowledgements/query`: see
  [Collector Terminal Failure Readiness](collector-terminal-failure.md#acknowledge-a-failure).

### Reindex progress

`GET /api/v0/admin/reindex/progress?scope_id=...` compares 1–100 deduplicated
`scope_id` parameters' newest activated full generations (by ingest time)
against their effective watermarks (the later of fleet and per-repository
watermarks; optional RFC 3339 `fleet_requested_at` overrides the live fleet
watermark for what-if checks). Re-projection acknowledgements never satisfy a
scope. Each scope is `satisfied`, `pending`, or `never_seen`; top-level
`status` is `complete` only when none is `pending` or `never_seen`. Returns
`fleet_requested_at`, `counts` (all named scopes), `scopes` (up to 10 samples,
unfinished first, with `requested_at`, `last_stored_full_at`,
`active_generation_id`), and `truncated`.

### Safe Replay Workflow

`POST /api/v0/admin/replay` (CLI `eshu admin facts replay --reason "<why>"
[--idempotency-key <key>] [--scope-id <id>] [--stage <stage>]
[--failure-class <class>] [--force]`) is an auditable recovery action:

- Requires `reason` and `idempotency_key` (`400` if missing) and an admin
  all-scopes token (`403` for scoped tokens).
- Refuses unsafe/manual-review classes (`input_invalid`, `unsafe_payload`,
  `projection_bug`, `resource_exhausted`) with `422` unless `force=true`, and
  always refuses superseded-generation projector rows ([refusal contract](#admin-replay-refusals)).
  Replayed rows receive a fresh retry allowance ([retry allowance](#admin-replay-retry-allowance)).
- Serializes via `admin_replay_requests` (`duplicate=true` on same key/input;
  `409` on selector mismatch or in progress) and records a redacted
  `admin_recovery_action` governance audit event.

### Wedged Generation Recovery

Two mechanisms recover `active` generations wedged before
`canonical-nodes-committed`:

- **Self-healing (`GenerationLivenessRunner`):** periodic reducer sweep
  (enabled by default; tuned via `ESHU_GENERATION_LIVENESS_*`, with
  `ESHU_GENERATION_LIVENESS_PROGRESS_WINDOW` default `10m` floored to the poll
  interval) re-enqueues projector work only for `active` generations past the
  activation deadline with no newer same-scope generation, actionable
  outstanding `shared_projection_intents` (`completed_at IS NULL`), drained
  reducer fact work, no pending/running source-local projector row, and no
  recent completion in those domains inside the progress window (active domains
  count as `draining` without spending `liveness_recovery_attempts`). Also
  supersedes orphaned older `active` generations.
- **Operator escape hatch:** `POST /api/v0/admin/recover-generations` (requires
  `reason`, `idempotency_key`, admin token; deduped in `admin_replay_requests`).

Observability: `eshu_dp_active_generations{age_bucket}` (`fresh`, `aging`,
`draining`, `stuck` matching the exact recovery gate),
`eshu_dp_generation_liveness_recovered_total`,
`eshu_dp_generation_liveness_superseded_total`, and
`eshu_dp_generation_liveness_failures_total`.

## Admin Idempotency-Key header

`POST /api/v0/admin/backfill`, `/dead-letter`, `/skip`, and `/reindex` accept
an optional `Idempotency-Key` request header so retries return the first
request's outcome instead of re-running.

- **Without the header:** original behavior, no ledger row. Dead-letter, skip,
  and reindex converge on state; keyless backfill inserts a new
  `fact_backfill_requests` row per call.
- **Validation:** must be one header line of 1–255 visible ASCII characters
  (`0x21`–`0x7E`) after trimming whitespace. Blank or malformed headers answer
  `400` (`Idempotency-Key must be a single value of 1 to 255 visible ASCII
  characters`) without mutating state.
- **Ledger claim (`admin_replay_requests`):** stores operation name plus a
  request fingerprint of every state-changing input (including operator notes).

| Situation | Answer |
| --- | --- |
| First request with key | Runs mutation; normal body plus `idempotency_key` and `duplicate: false`. |
| Same key, same request, completed | No-op returning recorded outcome with `duplicate: true` (`200` backfill/dead-letter/skip, `202` reindex). |
| Same key while first request still running | `409` `a request for this Idempotency-Key is already in progress`. |
| Same key, different request fingerprint | `409` `Idempotency-Key was already used with a different request`. |

- **Concurrency:** dead-letter, skip, and reindex claim via autocommit (a
  concurrent duplicate immediately gets `409` in progress). Keyed backfill
  (`RequestBackfillKeyed`) wraps claim and insert in one transaction: concurrent
  duplicates wait until commit (`409` in progress / `200` duplicate) or rollback
  (unknown `scope_id`/`generation_id` `404` or insert error leaves the key
  unused and reusable).
- **Duplicate payload:** backfill replays `backfill_request_id` and
  `created_at`; workspace reindex replays `requested_at` verbatim; repository
  reindex replays `repositories`; dead-letter and skip replay `count` and
  `work_item_ids` (omitting `items`).
- **Pre-claim checks (leave key unused):** invalid `Idempotency-Key`, ambiguous
  skip `repository_id` (`409`), unresolved repository reindex selectors (`400`),
  and unwired admin store on reindex (`503 admin store not configured`). Because
  skip and repository reindex resolve before reading the ledger, a later retry
  whose selector became ambiguous/unresolvable receives that refusal rather than
  the recorded outcome.
- **Stuck `in_progress` claims:** completed keys never expire. On dead-letter,
  skip, and reindex, an `in_progress` claim older than 1 hour
  (`DefaultInProgressExpiry`) is atomically reclaimed by a same-fingerprint
  retry via claim-time CAS (logging WARN
  `admin_recovery.idempotency_claim_reclaimed`, auditing
  `<op>_idempotency_claim_reclaimed`, incrementing
  `eshu_dp_admin_replay_ledger_outcomes_total{outcome="expired_reclaimed"}`;
  known limitation: if the first owner applied side effects before crashing,
  the reclaimed run records only the second pass's counts/IDs). Keyed backfill
  never reclaims stale `in_progress` rows because `fact_backfill_requests` is
  insert-only; inspect `fact_backfill_requests` before choosing a new key.
- **Audit events (`admin_recovery_action`):** accepted runs emit
  `backfill_accepted`, `dead_letter_accepted`, `skip_accepted`,
  `reindex_accepted`, or `repository_reindex_accepted`; duplicates emit
  `<op>_idempotent_replay`; refusals emit `<op>_refused_invalid_idempotency_key`,
  `<op>_idempotency_key_reused`, `backfill_refused_unknown_scope`,
  `backfill_refused_unknown_generation`, `skip_refused_ambiguous_scope`, or
  `repository_reindex_refused_unresolved_selectors` (`409` in-progress, body
  `400`, `503`, `500`, `499` emit none). Post-commit finalize + audit run on an
  uncancelable 2s context (audit bounded at 500ms and best-effort; failed ledger
  finalize answers `500` with no accepted audit).

## Admin replay refusals

`POST /api/v0/admin/replay` refuses unsafe or manual-review failure classes
(`input_invalid`, `unsafe_payload`, `projection_bug`, `resource_exhausted`)
unless `force=true` is set, and never replays superseded-generation projector
rows even with `force=true`:

- **`failure_class` selector:** refused class answers `422` with `status`,
  `failure_class`, `reason`, `detail` (audit `replay_refused_unsafe_class`).
- **Explicit `work_item_ids`:** any named row in a refused class refuses the
  entire request with `422` and sorted `refused_work_items[]`
  (`work_item_id`, `failure_class`, `reason`; audit
  `replay_refused_unsafe_work_items`).
- **Superseded-generation projector rows:** broad selectors skip them; explicit
  `work_item_ids` return `422` with `generation_id` and
  `failure_class: projector_replay_generation_superseded` (audit
  `replay_refused_superseded_generation`). Runs after the request-level
  `failure_class` check and before the explicit-id unsafe-class check. Reducer
  rows on superseded generations are unaffected.
- **Broad selectors (`scope_id`, `stage`):** silently skip refused classes and
  replay safe rows.
- **Unchanged rules:** refusals run before claiming `idempotency_key` (leaving
  the key reusable); nonexistent or non-`dead_letter`/`failed` IDs are not
  refused (`200` with `replayed_count: 0` means nothing matched); `scope_id`
  and `stage` filter candidates before refusal checks.

## Admin replay retry allowance

A replayed projector or reducer row (`POST /api/v0/admin/replay`, runtime
`POST /admin/replay`, bounded dead-letter drain, poison-liveness auto-retry
sweep, and activation-wake re-enqueue) receives a fresh retry allowance without
lowering `attempt_count`:

| Column | After replay | Why |
| --- | --- | --- |
| `attempt_count` | `GREATEST(attempt_count, 1)`, never lowered | Claim fence with `work_item_id` across shared-owner workers; prevents stale claims from matching new ones (raises operator-skipped `0`-attempt rows to `1`). |
| `replay_attempt_baseline` | Set to kept `attempt_count` | Projector and reducer retry budgets count claims after this baseline (`attempt_count - replay_attempt_baseline`). |
| `admission_wait_attempts` | Reset to `0` | Fresh admission timeout budget (`ESHU_REDUCER_ADMISSION_MAX_ATTEMPTS`, default `48`). |

- **Projector budgets (`ProjectorQueue.Fail`):** projection failures retry while
  `attempt_count - admission_wait_attempts - replay_attempt_baseline < 3`
  (default 3; backoff uses `attempt_count - replay_attempt_baseline`); admission
  timeouts retry while `admission_wait_attempts + 1 < 48`. Reconcile
  re-projection and refinalize apply the same rebase and also reset
  `source_paced_waits = 0`.
- **Reducer budgets (`ReducerQueue.Fail`):** retries count
  `attempt_count - replay_attempt_baseline`; reducer writers that reopen a row
  at `attempt_count = 0` reset `replay_attempt_baseline = 0` in the same
  statement.
- **Poison-liveness sweep:** bounded by `poison_recovery_attempts` in JSONB
  `payload` (default `1`, granting at most `3 * (1 + M)` projection claims and
  `48 * (1 + M)` admission waits; non-retryable failures still dead-letter
  immediately). Writes no replay event; check `payload ->> 'poison_recovery_attempts'`.
- **Readback:** `POST /api/v0/admin/replay` and `.../work-items/query` return
  `replay_attempt_baseline`; `.../replay-events/query` returns
  `replay_attempt_baseline` and `prior_admission_wait_attempts` (`null` for
  reducer rows or pre-migration-334 events). Inspect remaining allowance directly:

```sql
SELECT status, attempt_count, admission_wait_attempts, replay_attempt_baseline,
       attempt_count - admission_wait_attempts - replay_attempt_baseline AS projection_claims_used,
       payload ->> 'poison_recovery_attempts' AS poison_recoveries
FROM fact_work_items
WHERE work_item_id = '<work_item_id>';
```

## Admin scope selector

`POST /api/v0/admin/skip` (`repository_id`) and `POST /api/v0/admin/reopen`
(`scope_id`) resolve raw scope IDs or source keys through one shared resolver:

- **One match:** acts on that exact resolved `scope_id`.
- **Zero matches:** skip returns `200` with `count: 0`; reopen returns `404`.
- **Multiple matches (scope ID colliding with source key):** fails closed with
  `409` naming the matched scopes, records a denied governance audit event
  (`skip_refused_ambiguous_scope` or `reopen_refused_ambiguous_scope`), mutates
  nothing, and leaves the idempotency key unconsumed.

## Completed work reopen

`POST /api/v0/admin/reopen` reopens completed work for one scope and one of
three domains only (`422` for any other domain, before claiming the idempotency
key):

- `repo_dependency`: reopens one completed intent row per acceptance unit at
  its newest accepted source run (following accepted runs across generations;
  reported `generation_id` is informational).
- `workload_materialization` and `submodule_pin`: reopen succeeded reducer rows
  for the resolved active generation.

Uses the shared scope selector (`404` unknown scope, `422` no active generation,
`409` ambiguous, all before idempotency claim). The transaction locks the scope
row `FOR UPDATE` to serialize against generation rollovers and selects rows
with `SKIP LOCKED` under a 5s `lock_timeout`. Requires explicit `reason` and
`idempotency_key` (`400` if missing), an admin all-scopes token (`403` for
scoped tokens), audits `admin_recovery_action` without identifiers, and dedupes
through `admin_replay_requests` (`duplicate=true` on repeat, `409` on mismatch
or in progress). `200` with `reopened_total_count: 0` means nothing matched.

## Repository retirement

`POST /api/v0/admin/repository-retirements` (CLI `eshu admin repository retire
--repository <selector> --reason <why> [--idempotency-key <key>]`) marks
tombstones (`operator_retired`) and runs the phase-1 fence, returning
`202 retiring`; the reducer retirement runner completes graph retraction,
residue census, and row purge (including the derived `go-reachability://<repo>`
scope; in-flight scans are refused at commit).

- **Request:** `repositories` (1–25 selectors: repo ID, scope ID, name, slug,
  or path; all-or-nothing resolution to git default-branch repositories),
  `reason` and `idempotency_key` (stored/emitted only as hashes), admin
  all-scopes token required (`403` for scoped tokens).
- **Response:** `202` with `retirements[]` (`retirement_id`, `repository_id`,
  `scope_id`, `outcome`: `retiring`, `refused`, or `failed`) and `duplicate`.
  `409` names fence refusals (`projector_lease_live`, `inflight_reducers`,
  `lock_timeout`, `claim_fence_busy`, `request_too_large`) or a foreign open
  retirement. On mid-request failure (`409` or `500`), earlier marked rows stay
  open, the failing row reports `refused`/`failed`, and unattempted rows report
  response-only `not_attempted`; re-POST with the same key to resume. Read
  surfaces report `index_state` `retiring` once fenced and `retired` once purged.
- **Inspection (`repository_retirements` row):** tracks `phase` (`fenced` ->
  `done` with `state=complete`), `intent_barrier_at`, `graph_repo_root`,
  `graph_scope_ids`, `rows_deleted`, and `failure_class`/`failure_details`.
- **Observability:** `eshu_dp_repository_retirements_total{outcome}`,
  `eshu_dp_repository_retirements_purged_total`,
  `eshu_dp_repository_retirement_derived_scopes_purged_total`,
  `eshu_dp_repository_retirement_derived_commits_refused_total{outcome}`,
  `admin_retirement_action` audit events, and structured retirement logs
  ([Retirement Trigger And Purge Signals](../telemetry/generation-retention-search-index.md#retirement-trigger-and-purge)).
