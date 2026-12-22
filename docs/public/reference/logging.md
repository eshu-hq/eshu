# Logging Standard

For the operator-facing log guide, also see
[Telemetry Overview](telemetry/index.md).

Eshu uses structured JSON logging on the Go runtimes. That is
intentional: Grafana, Elasticsearch, Datadog, and similar tools can ingest the
same shape without custom parsing.

## Current Go Contract

The logger contract comes from `go/internal/telemetry/logging.go`
and the Go runtime entrypoints.

Guaranteed top-level fields from the Go logger are:

- `timestamp`
- `severity_text`
- `message`
- `service_name`
- `service_namespace`
- `component`
- `runtime_role`

Trace-correlated logs also carry:

- `trace_id`
- `span_id`
- `severity_number`

Common structured dimensions used by the Go data plane include:

- `scope_id`
- `scope_kind`
- `source_system`
- `generation_id`
- `collector_kind`
- `domain`
- `partition_key`
- `failure_class`
- `pipeline_phase`
- `request_id`

`event_name` is **optional** on the Go path. It is present only where a call
site explicitly attaches
`telemetry.EventAttr(...)`.

## Event Names

`event_name` is sparse by design. Current Go code uses it for runtime startup,
runtime server lifecycle, datastore connection, bootstrap schema, documentation
drift/extraction, and query-stage timing events. Examples include:

- `runtime.startup.failed`
- `runtime.shutdown.failed`
- `runtime.server.listening`
- `runtime.server.failed`
- `runtime.server.stopped`
- `runtime.neo4j.connected`
- `runtime.postgres.connected`
- `bootstrap.schema.started`
- `bootstrap.postgres.applied`
- `bootstrap.collector_instance_projection.backfilled`
- `bootstrap.collector_instance_projection.suppressed`
- `bootstrap.graph.applied`
- `bootstrap.graph.infra_search_key.readiness`
- `bootstrap.graph.infra_search_key.oversized`
- `bootstrap.graph.infra_search_key.label_backfilled`
- `bootstrap.graph.infra_search_key.backfilled`
- `bootstrap.graph.infra_search_key.index_state`
- `bootstrap.graph.infra_search_key.index_failed`
- `bootstrap.graph.module_import_key.migrated`
- `bootstrap.graph.module_import_key.incomplete`
- `documentation.drift.completed`
- `documentation.extraction.completed`
- `service_query.stage_started`
- `service_query.stage_completed`
- `repository_query.stage_started`
- `repository_query.stage_completed`
- `supply_chain_query.stage_started`
- `supply_chain_query.stage_completed`
- `supply_chain_query.stage_failed`
- `supply_chain_query.stage_canceled`
- `supply_chain_impact.grouped_inventory_watermark_probe_failed`
- `admin_recovery.finalize_after_client_cancel`

`supply_chain_impact.grouped_inventory_watermark_probe_failed` is a WARN event
emitted once per grouped inventory read (`group_by=service_id`, `workload_id`,
or `environment`) whose winners watermark probe failed. It carries the error
text cut to 256 bytes. The same response reads `freshness.state: unknown` and
every named bucket `read_model_unavailable`; a read that also finds no bucket
answers `503` instead of an empty page.

`supply_chain_query.stage_failed` is an ERROR event emitted once when any
supply-chain query route answers HTTP 500 from its own store-read code. It is
never emitted for a client cancel. It carries
`operation`, `stage`, `repo_id`, `duration_seconds`, the error text cut to 256 bytes, and two
closed-set labels that never contain error text: `error_site` (`reader_stale`,
`reader_unavailable`, `other`) and `error_cause` (`deadline_exceeded`,
`canceled`, `conn_done`, `eof`, `conn_refused`, `conn_reset`, `net_timeout`,
`sqlstate_<class>`, `unknown`). Reader-fence verdicts the shared graph-read
helper maps to a retryable `503`/`504` are not handler-owned 500s and emit no
event. A `canceled` cause is a `context.Canceled` from an inner context while
the request was still live, which is a server fault.

`supply_chain_query.stage_canceled` is an INFO event emitted once, in place of
`stage_failed`, when the caller canceled its own request during a stage (the
error wraps `context.Canceled` and the request context is canceled). The route
answers HTTP 499. It carries `operation`, `stage`, `repo_id`, and
`duration_seconds`, and no error text or error classes, so a canceled stage
still has a terminal line after its `stage_started` without paging at ERROR.

`admin_recovery.finalize_after_client_cancel` is an INFO event emitted once
when `POST /api/v0/admin/replay`, `/reopen`, or `/recover-generations`
recorded its idempotency outcome after the caller had already canceled the
request (#7674). The mutation applied, the route answered `200` to a client
that was gone, and a retry with the same key returns that outcome. It carries
`operation`, `route`, and `correlation_id`, and no identifiers or error text.

The `supply_chain_query.stage_completed` event for stage `readiness_snapshot`
(impact findings and impact explain) rises to WARN when the readiness read
fails and the route answers `readiness_unavailable` instead of an error. That
line adds `readiness_unavailable_cause`, one of `source_targets_malformed`
(malformed or duplicate configured vulnerability-intelligence targets,
including an unparseable NVD window timestamp or page size),
`source_targets_overflow` (more than 200 relevant source targets),
`consumption_keys_not_ready`, or `query_error`, plus `readiness_error`, the
error text cut to 256 bytes (#9227). The first three persist until an operator
fixes configuration or the backfill finishes; `query_error` is transient.

The `supply_chain_query.stage_completed` event for stage `impact_findings_query`
also carries `reader_borrow_seconds`, `reader_identity_seconds`,
`reader_replay_seconds`, and `business_query_seconds` (#7545), so a slow findings
read names the guarded-reader stage that paid for it. Each is a float in seconds
and the SUM of that stage across every guarded-reader operation inside the
findings read (a stage can run more than once per request, for example the
borrow), not a single latency. The four attributes appear together, are always
on with no sampling, and appear only when the guarded reader recorded a stage
for the read; a read that did not go through it omits them rather than logging
zeros. Other stages never carry them. `business_query_seconds` times the
database call that starts the query, not the row streaming and scanning that
follows it, so the four sums can be well below the stage's `duration_seconds`:
the remainder is row consumption, decoding, and handler-side work, not an
unexplained reader stall. On the member-fleet path the borrow counts both the
slot reservation and the connection acquisition, and a read that moved to
another member includes the stages of the attempt that failed first, so the
sums say what the request paid, not only what the final attempt paid.

The `supply_chain_query.stage_completed` event for `impact_findings_query`,
`impact_aggregate_count`, `impact_aggregate_inventory`,
`impact_aggregate_grouped_inventory`, and `impact_explanation_query` also
carries `read_route` (#11493): the closed-set read model (`legacy`, `winners`,
`winners_supplement`, `supports_grant`, `supports_image`,
`supports_finding_id`, or `supports_selector`) chosen by the impact store. When
an explain lookup by public finding id misses and runs its fallback statement,
`read_route` reports the final route executed, matching
`eshu.supply_chain.impact.read_route` on the active span. The attribute is
omitted when no routed store statement ran and never appears on sibling probe
stages.

Do not treat examples such as `http.request.completed`,
`mcp.request.received`, or `index.discovery.completed` as current universal Go
events. Those are test or illustrative values unless a call site explicitly
emits them.

## Phase-Scoped Runtime Logs

Most of the Go write plane uses plain structured `slog` messages plus shared
dimensions, not a separate event namespace per phase.

The important pattern is:

- message stays human-readable
- structured fields carry scope, domain, queue, and phase context
- `pipeline_phase` is the stable phase filter for end-to-end debugging

Current phase values come from `go/internal/telemetry/logging.go`:

- `discovery`
- `parsing`
- `emission`
- `projection`
- `reduction`
- `shared`
- `query`
- `serve`

Examples of current Go runtime messages include:

- `bootstrap collection complete`
- `bootstrap projection succeeded`
- `bootstrap projection failed`
- `bootstrap phase start`
- `bootstrap phase complete`
- `cross-repo relationship resolution started`
- `cross-repo relationship resolution completed`
- `sql relationship materialization started`
- `sql relationship materialization completed`
- `inheritance materialization started`
- `inheritance materialization completed`
- `canonical atomic write completed`
- `canonical sequential write completed`
- `neo4j transient error, retrying`

These are stable enough for operators to search, but they are not all promoted
to `event_name`.

## JSON Logging Rules

- Keep logs in JSON in deployed environments.
- Treat `event_name` as optional metadata, not a required top-level field.
- Put operational dimensions in structured key/value fields, not in free-form
  text.
- Keep trace correlation intact by preserving `trace_id` and `span_id`.
- Use `pipeline_phase` for end-to-end filtering across collector, projector,
  reducer, and query/runtime surfaces.

## Example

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

## Operator Guidance

- Start with metrics to detect the failure or slowdown.
- Pivot to traces to see which stage or store consumed time.
- Use logs to extract scope IDs, failure classes, partition keys, and exact
  retry/write context.

That order keeps logs focused on explanation instead of using them as the
first-line alerting signal.
