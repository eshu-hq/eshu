# Telemetry Logs

Logs are Eshu's highest-context runtime signal. Use them after metrics identify the changed service or phase and traces show where time went. Eshu uses structured JSON logging across Go runtimes so Grafana, Elasticsearch, Datadog, and similar tools ingest the same shape without custom parsing. The code contract lives in `go/internal/telemetry/logging.go`, `contract.go`, and `registry.go`; see also [Telemetry Overview](index.md).

## Log Shape And Pipeline Phases

Go runtimes create JSON `slog` loggers via `telemetry.NewLogger` or `telemetry.NewLoggerWithWriter`. Every line carries guaranteed top-level fields: `timestamp` (UTC RFC3339), `severity_text`, `message`, `service_name`, `service_namespace` (`eshu`), `component`, and `runtime_role`. Inside an active span, `TraceHandler` adds `trace_id`, `span_id`, and `severity_number`.

Common structured dimensions across the Go data plane include `scope_id`, `scope_kind`, `source_system`, `generation_id`, `collector_kind`, `domain`, `partition_key`, `failure_class`, `pipeline_phase`, and `request_id`.

Filter by `pipeline_phase` before searching message text (messages stay human-readable while phase values are durable): `discovery` (selection/scope assignment), `parsing` (parse/snapshot/extraction), `emission` (fact envelope/commit), `projection` (graph/content/intent projection), `reduction` (reducer execution), `shared` (shared projection partitions), `query` (read queries), and `serve` (API/MCP handling).

### JSON Logging Rules and Example

- Keep logs in JSON in deployed environments; treat `event_name` as optional metadata, not a required top-level field.
- Put operational dimensions in structured key/value fields rather than free-form text, preserve `trace_id` and `span_id`, and filter end to end with `pipeline_phase`.

```json
{
  "timestamp": "2026-04-16T15:08:17.112345Z",
  "severity_text": "INFO",
  "message": "bootstrap projection succeeded",
  "service_name": "bootstrap-index",
  "service_namespace": "eshu",
  "component": "bootstrap-index",
  "runtime_role": "bootstrap-index",
  "trace_id": "5b2c4f1f0f0b54f8b7c1fb85ac20fd68",
  "span_id": "f1a4e1f0c3139f0a",
  "severity_number": 9,
  "pipeline_phase": "projection",
  "scope_id": "repository:payments",
  "worker_id": 3,
  "fact_count": 1234,
  "duration_seconds": 2.5
}
```

## Event Names And Core Runtime Logs

`event_name` is sparse by design and appears only where a call site explicitly attaches `telemetry.EventAttr(...)` (or early fallback startup). Do not treat illustrative or legacy names such as `http.request.completed`, `mcp.request.received`, `index.discovery.completed`, `resolution.work_item.completed`, or `graph.batch.commit.started` as universal Go families.

Current Go `event_name` emitters cover runtime lifecycle, datastore connections, bootstrap schema, documentation extraction, query stages, and admin recovery:

- **Runtime, datastore, bootstrap, and docs:** `runtime.startup.failed`, `runtime.shutdown.failed`, `runtime.server.{listening,failed,stopped}`, `runtime.{neo4j,postgres}.connected`, `bootstrap.schema.started`, `bootstrap.{postgres,graph}.applied`, `bootstrap.collector_instance_projection.{backfilled,suppressed}`, `bootstrap.graph.infra_search_key.{readiness,oversized,label_backfilled,backfilled,index_state,index_failed}`, `bootstrap.graph.module_import_key.{migrated,incomplete}`, `documentation.{drift,extraction}.completed`, `{service_query,repository_query}.stage_{started,completed}`, and `supply_chain_query.stage_{started,completed,failed,canceled}`.
- **Phase-scoped write-plane messages (plain structured `slog`, not all promoted to `event_name`):** `bootstrap collection complete`, `bootstrap projection succeeded`/`failed`, `bootstrap phase start`/`complete`, `cross-repo relationship resolution started`/`completed`, `sql relationship materialization started`/`completed`, `inheritance materialization started`/`completed`, `canonical atomic write completed`, `canonical sequential write completed`, and `neo4j transient error, retrying`.
- **Deferred maintenance & activation obligations:** Partition-scoped passes emit `deferred_backfill_targeted_completed` (`outcome`: `completed`|`closure_too_deep`|`fact_load_budget_exceeded`|`error`, `published_owed`, `not_active`, `inapplicable`, `retry`, `owed_recorded`, `owed_seconds`, `duration_s`, `parked_partitions`; span `relationship.backfill_deferred_targeted` with `parked_partition_count` and child `bootstrap.reopen_targeted_work_items`, setting Error only on untyped failures). Obligations emit `reducer.activation_obligation_settle` (`scope_id`, `generation_id`, `claim_token`, `outcome`, `hold_reason`, `failure_reason`, `retry_after_seconds`).
- **Deployment artifacts & config candidates:** `repository_query.stage_completed` (`stage=deployment_artifacts` or `content_infrastructure_overview`) and `service_query.stage_completed` (`deployment_evidence`, adding `anchor_list_truncated`) carry `related_repository_count`, `files_listed`, `files_hydrated`, `files_skipped`, `hydrated_bytes`, `statements`, `blank_check_statements` (500-path chunks), `batch_statements`, `batch_chunk_size` (10), `batch_chunks_in_flight_max` (<=8), `list_seconds`, `hydrate_seconds`, `parse_seconds`, `candidate_count`, `candidates_hydrated`, `candidates_unhydrated`, `repositories_budget_capped`, `repositories_list_truncated` (5,000-file cap), `hydration_budget` (12,000), `hydration_floor` (50), and `error`. Failures log WARN `repository_query.deployment_artifacts_degraded` and set `deployment_artifacts_read_degraded`; dashboard counter: `eshu_dp_config_artifact_candidates_total{outcome}` (`hydrated`, `unhydrated`, `list_truncated`).
- **Graph writes, reads, and infra search readiness:** Startup WARN `graph.write_timeout.unbounded` (`graph_backend`, `env_var`) fires on Neo4j when `ESHU_CANONICAL_WRITE_TIMEOUT` is explicitly non-positive (default `300s`). `query.graph_read.warning` logs slow/deadline/unavailable reads (`pipeline_phase="query"`, `failure_class`, `duration_seconds`; no Cypher or raw errors). `query.graph_read.error` logs backend read errors (WARN for `Neo.ClientError.Statement.*`; ERROR for `Neo.ClientError.Security.*`/`Database.*` and other faults; carries single-line redacted `graph_read.error`, `graph_read.statement_fingerprint`, `graph_read.statement_head`, `graph_query_name`; HTTP returns fixed `graph query failed`, or 400 with redacted message on caller Cypher routes). `query.infra_search_key.readiness_changed` (`ready`, `index_state`, `unkeyed_nodes`, `reason`, `previous_ready`, `previous_reason`, WARN `probe_failed`) and WARN `query.infra_search_key.fulltext_fallback` track infra full-text readiness.
- **Postgres store, lineage, auth, and dead-client bound:** `postgres.store.error` fires once per bounded-pool driver failure (`failure_class`: `unavailable`|`timeout`|`canceled`|`failed`; `postgres_store.operation`: `connect`|`prepare`|`query`|`exec`|`rows`|`begin`|`commit`|`rollback`|`ping`|`reset_session`|`close`; `postgres_store.sqlstate`; `postgres_store.statement_head` with `$N`; `postgres_store.error` <=1,024 UTF-8 bytes + `...(truncated)`). Class 22 data exceptions withhold messages (`data exception message withheld (SQLSTATE <code>)`) across all hosts; `connect` keeps pgx connect text; other server errors keep `<severity>: <message> (SQLSTATE <code>)`; non-server errors withhold text (`driver error text withheld; types=...; cause=...`). Caller cancels log nothing; timeouts, non-`connect` class 22/23, and non-`ErrConnClosed` client encode errors log WARN; `connect` class 22/23, `ErrConnClosed`, dial failures, `P0001`/`40P01`/`40001` log ERROR. `auth.identity_store.unavailable` logs `failure_class` only (`unavailable`/`timeout` WARN, `topology` ERROR; returns `503`; counter `eshu_dp_auth_identity_store_unavailable_total`). `postgres.session.dead_client_bound` (INFO at pool open; `postgres_session` keepalives + `tcp_user_timeout`, `postgres_pool`=`writer`|`reader`; see [Postgres Dead-Client Lock Bound](../postgres-operations.md#dead-client-lock-bound)). `postgres.writer.lineage` logs primary incarnation checks (`accepted` INFO, `raced` INFO, `latched` ERROR `reason=timeline|flush_below_watermark` -> `ErrWrongTopology`).
- **Late partition-lease renewal errors:** INFO `dropped late partition lease renewal error after heartbeat stop` (`domain`, `partition_id`, `partition_count`, `lease_owner`, `error`, `pipeline_phase`=`shared`|`reduction`) from shared-projection, code-call projection, relationship backstop, advisory catalog rollup, and generation retention; never counts a missed heartbeat (owner takeover still uses the lost-lease path).

### Supply-Chain Query And Admin Recovery Events

- **`supply_chain_impact.grouped_inventory_watermark_probe_failed` (WARN):** Emitted once per grouped inventory read (`group_by=service_id`, `workload_id`, or `environment`) whose winners watermark probe failed. Carries error text cut to 256 bytes; the response marks `freshness.state: unknown` and every named bucket `read_model_unavailable`, or returns `503` instead of an empty page when no bucket is found.
- **`supply_chain_query.stage_failed` (ERROR):** Emitted once when a supply-chain query route answers HTTP 500 from its own store-read code (never for client cancels or retryable `503`/`504` reader-fence verdicts). Carries `operation`, `stage`, `repo_id`, `duration_seconds`, error text cut to 256 bytes, and two closed-set labels: `error_site` (`reader_stale`, `reader_unavailable`, `other`) and `error_cause` (`deadline_exceeded`, `canceled`, `conn_done`, `eof`, `conn_refused`, `conn_reset`, `net_timeout`, `sqlstate_<class>`, `unknown`). A `canceled` cause indicates an inner `context.Canceled` while the request remained live (a server fault).
- **`supply_chain_query.stage_canceled` (INFO):** Emitted in place of `stage_failed` when the caller canceled its own request during a stage (error wraps `context.Canceled` and request context is canceled; route returns HTTP 499). Carries `operation`, `stage`, `repo_id`, and `duration_seconds` with no error text or error classes.
- **`admin_recovery.finalize_after_client_cancel` (INFO):** Emitted once when `POST /api/v0/admin/replay`, `/reopen`, or `/recover-generations` recorded its idempotency outcome after the caller canceled (mutation applied, `200` returned to a disconnected client, retries with the same key return that outcome). Carries `operation`, `route`, and `correlation_id`, with no identifiers or error text.
- **`supply_chain_query.stage_completed` (`readiness_snapshot`):** Rises to WARN when the readiness read fails and impact findings/explain answer `readiness_unavailable`. Adds `readiness_unavailable_cause` (`source_targets_malformed` — malformed/duplicate configured targets including unparseable NVD window timestamps or page sizes, `source_targets_overflow` — >200 relevant targets, `consumption_keys_not_ready`, or transient `query_error`) plus `readiness_error` cut to 256 bytes.
- **`supply_chain_query.stage_completed` (`impact_findings_query`):** Carries `reader_borrow_seconds`, `reader_identity_seconds`, `reader_replay_seconds`, and `business_query_seconds` (always on, no sampling, omitted if the guarded reader did not run, never emitted on other stages). Each float sums that guarded-reader stage across all operations in the request (including member-fleet slot reservation, connection acquisition, and failed prior member attempts). `business_query_seconds` covers the call starting the query, not subsequent row streaming, decoding, or handler work.
- **`supply_chain_query.stage_completed` (`read_route`):** Emitted on `impact_findings_query`, `impact_aggregate_count`, `impact_aggregate_inventory`, `impact_aggregate_grouped_inventory`, and `impact_explanation_query` with the closed-set read model (`legacy`, `winners`, `winners_supplement`, `supports_grant`, `supports_image`, `supports_finding_id`, `supports_selector`), matching `eshu.supply_chain.impact.read_route` on the active span (fallback explain lookups report the final route executed; omitted when no routed statement ran or on sibling probe stages).

## Structured Keys

`telemetry.LogKeys()` exposes the frozen registry:

| Key group | Use |
| --- | --- |
| `scope_id`, `scope_kind`, `source_system`, `generation_id`, `collector_kind` | Locate source scope and collection generation. |
| `ci_cd_run.actions_reap_requeued`, `ci_cd_run.actions_reap_exhausted` | Aggregate expired Actions delivery lease transitions on coordinator warning (no delivery/repo IDs). |
| `domain`, `partition_key`, `failure_class`, `refresh_skipped`, `refresh_skip_reason`, `pipeline_phase` | Triage reducer, projection, shared work, retries, and skips (`ingestion refresh skipped`, `commit_transaction` `refresh_outcome=minted`; see [Generation Outcomes](metrics-ingestion-collectors.md#generation-outcomes)). |
| `skip_retract`, `skip_retract_reason` | Scope-wide retract skip decision (`first_generation`, `prior_generation`, `retry_attempt`, `check_unwired`, `recommit`, `already_committed` on `CAN_PERFORM`; `RUNS_IMAGE` and `CAN_PERFORM` also set both as span attributes). |
| `coverage_reason`, `warning_kind`, `error_class`, `active_checks` | Cloud security `trusted advisor checks retracted` (`facts` > `control_plane` > `warning`) and `transient trusted advisor warning excluded from coverage` (`service`, `warning_kind`, `error_class`=`throttled`|`network_timeout`; pair with `eshu_dp_cloud_security_finding_transient_ta_warnings_excluded_total`). |
| `lease_ttl_seconds` | Emitter's local configured partition-lease TTL (compare with `duration_seconds` and error before inferring expiry; also on `repo dependency partition lease held by another owner` and release-failure WARNs). |
| `request_id`, `trace_id`, `span_id`, `acceptance.*` | Request-to-trace correlation and shared-acceptance decisions. |
| `resource.fingerprint`, `resource.identity_kind`, `resource.type` | Safe cloud/infra resource correlation without raw ARNs, addresses, or secret-shaped names. |
| `depth`, `prior_config_addresses`, `state_only_addresses`, `addresses_promoted_to_removed_from_config`, `multi_element.*`, `resource_type`, `attribute_key`, `path`, `error` | Terraform-state drift and composite-capture debugging. |
| `semantic_extraction.status`, `.source_class`, `.provider_kind`, `.provider_profile_class`, `.budget_state`, `.budget_reason` | Semantic extraction queue, provider, and budget lifecycle (no prompts, responses, credentials, or IDs). |
| `producer_grant.producer_id`, `.version`, `.decision`, `.stage`, `.reason`, `.fact_kind` | Producer-grant allow/deny triage (see [Producer-Grant Decisions](#producer-grant-decisions)). |
| `extension_status.origin`, `.state`, `.status_count`, `.fact_count`, `.warning_count`, `.source_latency_ms`, `.partial`, `.retry_after_seconds`, `.retry_after_requested_seconds`, `.inflated_bytes`, `.budget_bytes`, `.compressed_bytes`, `.nvd_seed_read_ms`, `.nvd_seed_buckets`, `.nvd_seed_bytes`, `.aws_service_read_ms`, `.aws_posture_duration_ms`, `.aws_posture_coverage_pages`, `.aws_posture_finding_pages`, `.aws_posture_rows`, `.aws_timing_records_dropped`, `.aws_timings_truncated` | One `component extension result` line per claim (`origin`=`sdk`|`host`; WARN on retryable/terminal/host verdicts, INFO otherwise; relays `input_limit_exceeded` bytes, NVD seed timings, and streaming AWS service/Inspector2 posture timings up to 512 KiB / 2,048 lines while raw stderr stays capped at 64 KiB; zero IDs/URLs/payloads). |
| `group_call_id`, `attempt`, `statement_index`, `statement_count`, `template_id`, `row_count`, `run_duration_s`, `consume_duration_s`, `outcome`, `attempts`, `duration_s`, `post_callback_duration_s` | Opt-in `ESHU_NORNICDB_PROFILE_FILE_GROUPS=true` files-phase transaction callback profiling (omits query text, parameters, paths, and raw errors). |
| `fencing_token` | On WARN `supply chain impact write superseded`: compare `SELECT last_value, is_called FROM supply_chain_impact_fencing_token_seq` with `SELECT MAX(fencing_token) FROM supply_chain_impact_write_admission` to detect sequence lag (re-seed per migration 154 with reducers stopped) vs overtaking workers. |

## Producer-Grant Decisions

Core-issued producer grants authorize first-party producers to emit approved core-owned fact kinds ([Component Producer Grants](../plugin-trust-model.md#component-producer-grants)). Every allow/deny emits:

- Counter `eshu_dp_component_producer_grant_decisions_total` with closed labels `decision` (`allow`, `deny`), `stage` (`install`, `readback`, `activation`, `emission`), `reason` (`granted`; deny: `no_matching_grant`, `revoked`, `expired`, `scope_mismatch`, `schema_not_covered`, `grants_unreadable`), and core `fact_kind` (unknown folds to `other`/`unknown`; producer ID is never a metric label).
- Span event `component.producer_grant.decision` on the active span (e.g., `collector.claimed_run`) with the four labels plus `eshu.producer_grant.producer_id` and `eshu.producer_grant.version`.
- Structured log keys `producer_grant.*`: denies log WARN; allows log INFO only at `install`/`activation` (per-emission/readback allows are counted, never logged; zero credentials, grant scope, config, or payloads).

| Process | Emitted stages | Notes |
| --- | --- | --- |
| `collector-component-extension` | `readback`, `activation`, `emission` | Selects activation, builds host (`NewSource`), rechecks every extension result (denial fails closed as `InvalidResult`, zero facts). |
| `workflow-coordinator` | `readback`, `activation` | Startup registry readback and reload for claims-enabled instances; revocation between readback and reload fails startup closed. |
| `eshu component ...` CLI, API, MCP | none | CLI uses `eshu component grants` / exit status; API/MCP omit per-request observer. |

Separate emitters by OTEL `service_name` (`sum by (service_name, stage) (increase(eshu_dp_component_producer_grant_decisions_total[1h]))`). Triage denies with `sum by (reason) (rate(eshu_dp_component_producer_grant_decisions_total{decision="deny"}[5m]))`; on `grants_unreadable`, inspect the registry home directly.

## Triage Order And Change Rules

Start with metrics to detect a failure or slowdown, pivot to traces to see which stage or store consumed time, and use logs for explanation rather than first-line alerting: (1) check `/admin/status` or queue metrics; (2) filter logs by `scope_id`, `generation_id`, `domain`, `partition_key`, or `request_id`; (3) check `pipeline_phase` and `failure_class`; (4) pivot to `trace_id`; (5) classify root cause from exact retry/write context. When changing log keys: freeze in `go/internal/telemetry/contract.go` (or `logging.go`), register in `registry.go`, update this page and [Cross-Service Correlation](index.md#cross-service-correlation), and run `go test ./internal/telemetry -count=1`.
