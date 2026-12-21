# Telemetry Logs

Logs are Eshu's highest-context runtime signal. Use them after metrics identify
the changed service or phase and traces show where time went.

The code contract lives in `go/internal/telemetry/logging.go`,
`go/internal/telemetry/contract.go`, and `go/internal/telemetry/registry.go`.
For the platform envelope, see [Logging Standard](../logging.md).

## Log Shape

Go runtimes create JSON `slog` loggers through `telemetry.NewLogger` or
`telemetry.NewLoggerWithWriter`.

Every line from those loggers carries:

| Field | Meaning |
| --- | --- |
| `timestamp` | UTC RFC3339 timestamp normalized from the built-in `slog` time key. |
| `severity_text` | Normalized `slog` level. |
| `message` | Human-readable log message. |
| `service_name` | Runtime service name from telemetry bootstrap. |
| `service_namespace` | Stable namespace, normally `eshu`. |
| `component` | Component name passed by the runtime. |
| `runtime_role` | Runtime role passed by the runtime. |

When the log call receives a context with an active OpenTelemetry span,
`TraceHandler` also adds `trace_id`, `span_id`, and `severity_number`.
Startup logs and logs emitted outside an active span can omit those fields.

## Event Names

`event_name` appears only when a call site attaches
`telemetry.EventAttr(...)` or writes the key directly during early fallback
startup. It is not a required field on every log line.

Current event-name call sites include runtime startup, shutdown, listener,
Postgres, Neo4j, data-plane schema bootstrap, documentation extraction and
drift completion, and repository or service query stage timing. Verify current
names with `EventAttr(...)` call sites before documenting a new event family.

Older examples such as `resolution.work_item.completed` and
`graph.batch.commit.started` are not universal Go event families in the current
code.

The partition-scoped deferred maintenance pass (#7584, updated #11942 Stage 2B and #11536)
logs one `deferred_backfill_targeted_completed` line per pass with `outcome`
(`completed`, `closure_too_deep`, `fact_load_budget_exceeded`, or `error`), per-owed counts (`published_owed`,
`not_active`, `inapplicable`, `retry`), closure sizes, `owed_recorded` and
`owed_seconds` (the partitions it owed a maintenance reopen replay before its
memo publish, and that insert's wall time, #11728; both also on the pass span,
and 0 when nothing changed), `duration_s`, and `parked_partitions`
(`parked_partition_count` on the pass span: partitions whose fact load breached
the per-partition budget and parked alone while healthy siblings committed,
#11536). Its trace span is
`relationship.backfill_deferred_targeted`, opened only when the caller passes a
tracer, with the reopen child `bootstrap.reopen_targeted_work_items`; the span
records the error and sets an error status only on an untyped failure, never on
a designed refusal (`closure_too_deep`, `fact_load_budget_exceeded`). The shared
memo-gate, batch, fan-in and fact-load lines carry no path label; attribute them
by the pass line that follows (`deferred_backfill_targeted_completed` or
`deferred_backfill_completed`). The activation obligation consumer's span is
`reducer.activation_obligation_settle`, one per settle, with `scope_id`,
`generation_id`, `claim_token`, `outcome` and any `hold_reason`,
`failure_reason`, or `retry_after_seconds` (a work_pending requeue).

The repository story `deployment_artifacts` stage line
(`repository_query.stage_completed`, `stage=deployment_artifacts`) carries the
read counts of the deployment-artifact load (#7126): `related_repository_count`,
`files_listed`, `files_hydrated` (config candidates whose content was fetched),
`files_skipped` (selected candidates whose content no extractor reads; they are
blank-checked), `hydrated_bytes` and `statements` (every content-store list, get,
batched get and non-blank check of the stage), `blank_check_statements` (one per
chunk of up to 500 paths, so it can exceed the repository count),
`batch_statements` (the `GetFileContents` statements of the config-artifact
load, one per chunk of up to `batch_chunk_size` paths, which replace one get per
hydrated file), `batch_chunk_size` (10; 0 when the load issued no such
statement, including when the request ended before the first chunk),
`batch_chunks_in_flight_max` (the most chunk reads of one repository that ran
at once, at most 8), `list_seconds`, `hydrate_seconds`, `parse_seconds`, and
`error`. Since #7951 it also carries the candidate counts of the load, summed
over the request with no repository id or path: `candidate_count` (candidates
inside every walked list window), `candidates_hydrated` (taken by the
per-repository allowances), `candidates_unhydrated` (left unread because the
request budget ran out), `repositories_budget_capped`,
`repositories_list_truncated` (related lists cut at 5,000 files),
`hydration_budget` (12,000) and `hydration_floor` (50). The repository context
`content_infrastructure_overview` line and the service routes'
`deployment_evidence` line (`service_query.stage_completed`, when the content
fallback ran) carry the same counts; the service line adds
`anchor_list_truncated` (0 or 1, the service repository's own list). A failed load
also logs `repository_query.deployment_artifacts_degraded` (WARN) with the
error text and the same counts, sets an error status on the request span, and
adds `deployment_artifacts_read_degraded` to the response `limitations`
(story) or `partial_reasons` (context). The counter
`eshu_dp_config_artifact_candidates_total{outcome}` (`hydrated`, `unhydrated`,
`list_truncated`) carries the same candidate outcomes, so a dashboard shows the
budget biting without a log search.

`graph.write_timeout.unbounded` is a startup WARN from the ingester, reducer,
projector, and bootstrap-index when the graph backend is Neo4j and the
effective `ESHU_CANONICAL_WRITE_TIMEOUT` is zero, which since #7471 happens
only when the operator explicitly opts out with a non-positive duration (unset
or invalid values use the `300s` default). It carries `graph_backend` and
`env_var`: Neo4j graph writes then have no transaction timeout, so a hung
write can outlive the lease that admitted it.

`query.graph_read.warning` is emitted only for slow, deadline, or unavailable
graph-read outcomes. It carries `pipeline_phase="query"`, a bounded
`failure_class`, and `duration_seconds`; it deliberately omits Cypher text,
graph addresses, and raw driver errors.

`query.infra_search_key.readiness_changed` (#7245) is logged by the API and
MCP server when the infra search readiness probe result changes: at the first
probe and on each flip. It carries `ready`, `index_state` (`online`,
`populating`, `failed`, `missing`, `unknown`), `unkeyed_nodes`, `reason`, the
previous `previous_ready` and `previous_reason`, and `probe_failed` (WARN) when
the probe read failed. `query.infra_search_key.fulltext_fallback` is a WARN for
one search whose full-text read failed and was answered by the legacy
statement. Neither carries Cypher text or raw driver errors; the failed graph
read's own `query.graph_read.*` record carries its class.

`query.graph_read.error` is a record for a graph read the backend failed
outside the deadline and availability classes. It is ERROR level, except that a
statement the backend rejects as malformed (`Neo.ClientError.Statement.*`) is
WARN, so a client cannot raise an ERROR stream with a bad query. Authentication,
authorization, and missing-database errors (`Neo.ClientError.Security.*`,
`Neo.ClientError.Database.*`) are Eshu's own configuration faults and stay
ERROR. The reader cannot tell who wrote a rejected statement, so a rejected
Eshu-built statement is WARN too; the `outcome="error"` metric still counts it.
The record fires once per failed read. It carries the same bounded fields as the
warning plus `graph_read.error`: the first line of the driver text with every
numeric and string literal replaced by `<REDACTED>`. The lines after it, which
quote the statement, are dropped because the redactor reads text as Cypher and a
double-quoted literal inside the quoted line would survive; the redacted
statement is in `graph_read.statement_head`. The HTTP response for the same read
carries only the fixed text `graph query failed`, except on the two
caller-authored Cypher routes, which answer 400 with the redacted message for a
rejected statement (#7253).

`postgres.store.error` is a record for a Postgres driver failure on the API,
MCP server, or `core-api` bounded pool (#7253, #12064). It fires once per failure (a close that repeats an earlier error adds no second
record), at the `database/sql` driver seam, so it covers every store that takes that pool. It
carries `failure_class` (`unavailable`, `timeout`, `canceled`, `failed`),
`postgres_store.operation` (`connect`, `prepare`, `query`, `exec`, `rows`,
`begin`, `commit`, `rollback`, `ping`, `reset_session`, `close`),
`postgres_store.sqlstate` (empty unless the server answered), a bounded
`postgres_store.statement_head` (the store's SQL with `$N` placeholders, never a
value), and `postgres_store.error`, cut to at most 1,024 bytes at a UTF-8
boundary, then marked `...(truncated)`. It is operator-only: it can name the
connection target, a relation, or a constraint, and the HTTP response for the
same failure carries only a fixed per-class string.

What `postgres_store.error` holds depends on whether the text could carry a
bound value (#12063). The first rule below that matches applies:

- A class 22 (data exception) error, on any operation, reads `data exception
  message withheld (SQLSTATE <code>)`, because the server can write the
  rejected value into the message. Every server error in the failure is
  checked, so a class 22 error from any host of a multi-host connection string
  is withheld, and `postgres_store.sqlstate` names that code. On a multi-host
  connect error, `failure_class` and `postgres_store.sqlstate` can therefore
  come from different hosts. A context cancellation anywhere in the failure
  takes precedence (and logs nothing), then a context deadline or a network
  timeout that pgx reports anywhere in it (`timeout`). Otherwise
  `failure_class` follows the first server error, so a server-reported timeout
  (SQLSTATE 57014 or 55P03) makes it `timeout` only when it is that first
  server error. `postgres_store.sqlstate` names a class 22 code when any host
  returned one.
  `postgres_store.statement_head` names the statement when the call has one.
- A `connect` failure that pgx reports as a connect error keeps the driver's
  text: the connection target and the dial, TLS, authentication, or connect
  hook cause. A stdlib after-connect hook, which runs statements through the
  pgx connection, does not produce a connect error. A class 22 server error
  from it is withheld by the first rule, another server error from it falls to
  the next rule, and a failure the server did not report, such as an encode
  failure, falls to the last rule.
- Any other server error keeps the server's
  `<severity>: <message> (SQLSTATE <code>)`.
- Any other failure reads `driver error text withheld; types=<Go error types>`,
  because pgx writes the argument into an encode failure. A `; cause=` suffix
  names the network operation and peer address, the system call error,
  `i/o timeout`, `context deadline exceeded`, `unexpected EOF`, `EOF`,
  `conn closed`, or `driver: bad connection` when one applies.

A server message outside class 22 can still echo a value, for example from a
`RAISE` in a function.

A caller-canceled request logs nothing. These log at WARN: a timeout, a data or
integrity error (SQLSTATE class 22 or 23) on an operation other than `connect`,
and a `prepare`, `query`, `exec`, or `rows` failure with `failure_class=failed`
that the server did not report, such as an argument pgx cannot encode, unless
it wraps `pgconn.ErrConnClosed`. Everything else is ERROR. Outside `connect`, a
bad value or an argument pgx cannot encode therefore logs at WARN. A statement
that times out logs at WARN, and a client disconnect logs nothing. Other server
errors a request can provoke still log at ERROR, as before, for example a
`RAISE` in a function (SQLSTATE P0001), a deadlock (40P01), or a serialization
failure (40001).

A class 22 or 23 error on `connect` moved from WARN to ERROR (#12063) unless
`failure_class=timeout`: a failed connect means the pool could not open a
connection, which an operator has to see. A class 22 there can mean a connection
string or startup setting is wrong, such as `statement_timeout=abc` (SQLSTATE
22023); its message is still withheld. A connection lost mid-statement
(`failure_class=unavailable`) stays at ERROR, as does a failed dial that is not
a timeout, such as a refused connection. A dial that times out is
`failure_class=timeout` and logs at WARN.

A `failed` or `unavailable` failure with no SQLSTATE that wraps
`pgconn.ErrConnClosed` (`cause=conn closed`) logs at ERROR, as pgx's
closed-connection errors do. pgx's lock error for a call on a connection it
already closed is safe to retry, so it is `unavailable`. A bare
`pgconn.ErrConnClosed` is `failed`, and so is pgx v5.13.0's error for a
connection that closed after the statement was sent, which pgx marks not safe
to retry. The classification is unchanged, so each keeps the `failure_class` it
had before. A `database/sql` call on a connection the pgx stdlib driver already
sees as closed usually returns `driver.ErrBadConn`, which passes through
unbounded and logs no record.

During a Postgres outage every business request logs one record, because its
freshness checkpoint runs on the writer pool before any business read; the
volume is the request rate and is not sampled.

`auth.identity_store.unavailable` is a record for a credential the API could not
evaluate because the identity store was unreachable, including a refusal for
lack of resources such as too many connections (#7586). The identity
resolver emits one per affected request, and the request answers a retryable
`503` instead of a `401`. It carries only `failure_class`: `unavailable` and
`timeout` log at WARN, and `topology` logs at ERROR because the writer pool was
refused for a replaced primary (a promotion or a restore), which does not clear
until the process restarts, or for a different cluster, which is refused on each
dial without latching. It never carries the credential, a
subject, or driver text. When the failure came through the bounded pool, the
`postgres.store.error` record for the same call carries the failure detail; a
bare deadline or a `database/sql` connection sentinel has no paired record.
Count the same events with `eshu_dp_auth_identity_store_unavailable_total`.

`postgres.session.dead_client_bound` (INFO) is written once when a pool opens
(#12610). Its `postgres_session` group carries `dead_client_timeout_seconds` and
the `tcp_keepalives_idle`, `tcp_keepalives_interval`, `tcp_keepalives_count`,
and `tcp_user_timeout` values the pool's connections send; the API and MCP pools
add `postgres_pool` (`writer` or `reader`). Pools opened by
`runtime.OpenPostgres*` write it through Go's default logger, as text on
standard error; `runtime.OpenBoundedPostgres` uses the caller's logger. A zero
timeout means the bound is disabled. The record is WARN, with an `error` field
and no settings, when a bound built in code is out of range. See
[Postgres Dead-Client Bound](../postgres-dead-client-bound.md).

`postgres.writer.lineage` is a record of the pool's decision about a changed
primary incarnation (#7586). `outcome=accepted` (INFO) means the primary
restarted on the same lineage and the new identity was published for every pool;
it carries the previous and observed incarnation, the timeline, and the observed
flushed LSN. `outcome=raced` (INFO) means another dial published a different
incarnation first, so this dial connects again; it carries `observed_incarnation`
and `published_incarnation`, and the pool also logs one `postgres.store.error`
for the raced dial that failed, which is expected during a restart. `outcome=latched` (ERROR) means
the primary was refused and the `Access` now answers `ErrWrongTopology` until the
process restarts; `reason` is `timeline` or `flush_below_watermark`, and the
record carries the previous and observed timeline, the watermark LSN, and the
observed flushed LSN.

See [Graph-read safety](graph-read-safety.md) for the shared deadline and
operator triage contract.

`dropped late partition lease renewal error after heartbeat stop` (#12606) is
an INFO line from a reducer partition-lease heartbeat whose last renewal
returned an error after the heartbeat had stopped. The five emitters are the
shared-projection worker, code-call projection, relationship backstop,
advisory catalog rollup, and generation retention. It carries `domain`,
`partition_id`, `partition_count`, `lease_owner`, `error`, and
`pipeline_phase` (`shared` for the shared-projection worker, `reduction` for
the other four). It changes no cycle result and counts no missed heartbeat;
the owner-scoped release follows and WARNs if it fails. A renewal refused
because another owner holds the lease is never logged this way: it takes the
lane's lost-lease path.

## Structured Keys

`telemetry.LogKeys()` exposes the frozen registry. Start with these groups:

| Key group | Use |
| --- | --- |
| `scope_id`, `scope_kind`, `source_system`, `generation_id`, `collector_kind` | Locate source scope and collection generation. |
| `ci_cd_run.actions_reap_requeued`, `ci_cd_run.actions_reap_exhausted` | Aggregate expired Actions delivery lease transitions in the coordinator warning when any claim budget is exhausted; no delivery or repository IDs. |
| `domain`, `partition_key`, `failure_class`, `refresh_skipped`, `refresh_skip_reason`, `pipeline_phase` | Triage reducer, projection, shared-work, retry, and skip behavior. `refresh_skip_reason` is the closed reason on the `ingestion refresh skipped` line (#7978). The `commit_transaction` stage line carries `collector_kind` and `refresh_outcome=minted` (#10020); see [Generation Outcome Telemetry](generation-outcomes.md). |
| `skip_retract`, `skip_retract_reason` | Explain whether a reducer materializer ran its scope-wide retract before rewriting. `skip_retract_reason` is one of `first_generation` (skipped: first attempt, no strictly older generation), `prior_generation`, `retry_attempt`, `check_unwired`, `recommit`, or `already_committed` (skipped: the cross-scope wait decision found this generation, queue cycle, and missing set already committed, so this evaluation ran no commit; CAN_PERFORM only). Only the `RUNS_IMAGE` and `CAN_PERFORM` completion logs carry the reason; both decide through `reducercontract.DecideFirstGenerationRetract`, so on those two the reason is never empty. Other materializers log `skip_retract` without a reason until they migrate to that helper. `RUNS_IMAGE` and `CAN_PERFORM` also set both keys as attributes on their handler span (#8167). |
| `coverage_reason`, `warning_kind`, `error_class`, `active_checks` | On the cloud security finding reducer's `trusted advisor checks retracted` line (#12523): why Trusted Advisor checks were covered (`facts` outranks `control_plane`, then `warning`), the covering warning, and how many checks stayed active. The `transient trusted advisor warning excluded from coverage` line carries `service`, `warning_kind`, and `error_class` (`throttled` or `network_timeout`): the transient TA warning was excluded from TA coverage, so prior Trusted Advisor rows stay in place with no carry age bound unless another signal in the same generation (TA facts — including sole-loader carried TA facts under `#12482` — a control-plane fact, or a covering non-transient TA warning) covers TA. Pair it with `eshu_dp_cloud_security_finding_transient_ta_warnings_excluded_total`. |
| `lease_ttl_seconds` | A runner's configured partition-lease TTL in seconds — always the emitter's local configured value, never another holder's remaining time. Reducer sweep/cleanup cycle logs: the TTL claimed at cycle start (no renewal: a slow cycle's `duration_seconds` can exceed it even on success, so compare the two fields before inferring ownership lasted through completion); on a cycle-failed log, the TTL that would have guarded the cycle (the claim itself may have errored before any lease was held), so pair it with the error before inferring anything about expiry (#7047); the sweep/cleanup lease-release-failure warnings carry the configured TTL after which the lease expires server-side if the failed release left it held. Repo-dependency logs: the local claim TTL on `repo dependency partition lease held by another owner`, and the TTL after which the lease expires server-side if the failed release left it held on the lease-release-failure warning (#6747). |
| `request_id` plus emitted `trace_id` and `span_id` | Correlate request logs with traces. |
| `acceptance.*` | Debug shared-acceptance decisions. |
| `resource.fingerprint`, `resource.identity_kind`, `resource.type` | Correlate cloud or infrastructure resources without exposing raw ARNs, Terraform addresses, or secret-shaped names. |
| `depth`, `prior_config_addresses`, `state_only_addresses`, `addresses_promoted_to_removed_from_config`, `multi_element.*`, `resource_type`, `attribute_key`, `path`, `error` | Debug Terraform-state drift and composite-capture behavior. |
| `semantic_extraction.status`, `semantic_extraction.source_class`, `semantic_extraction.provider_kind`, `semantic_extraction.provider_profile_class`, `semantic_extraction.budget_state`, `semantic_extraction.budget_reason` | Debug semantic extraction queue, provider, and budget lifecycle without logging prompts, provider responses, credentials, source IDs, or provider profile IDs. |
| `producer_grant.producer_id`, `producer_grant.version`, `producer_grant.decision`, `producer_grant.stage`, `producer_grant.reason`, `producer_grant.fact_kind` | Tell a producer-grant deny from an allow. Denies log at WARN; allows log at INFO only for `install` and `activation` (per-emission and readback allows are counted, never logged). Never carries credentials, grant scope, config, or fact payloads. See [Producer-Grant Decisions](producer-grant-decisions.md). |
| `extension_status.origin`, `extension_status.state`, `extension_status.status_count`, `extension_status.fact_count`, `extension_status.warning_count`, `extension_status.source_latency_ms`, `extension_status.partial`, `extension_status.retry_after_seconds`, `extension_status.retry_after_requested_seconds`, `extension_status.inflated_bytes`, `extension_status.budget_bytes`, `extension_status.compressed_bytes`, `extension_status.nvd_seed_read_ms`, `extension_status.nvd_seed_buckets`, `extension_status.nvd_seed_bytes`, `extension_status.aws_service_read_ms`, `extension_status.aws_posture_duration_ms`, `extension_status.aws_posture_coverage_pages`, `extension_status.aws_posture_finding_pages`, `extension_status.aws_posture_rows`, `extension_status.aws_timing_records_dropped`, `extension_status.aws_timings_truncated` | One `component extension result` line per component-extension claim result, with `collector_kind` and `failure_class`. `origin` is `sdk` or `host`. WARN for retryable, terminal, and host verdicts; INFO otherwise. `retry_after_seconds` is the delay the extension requested after the one-hour cap, and `retry_after_requested_seconds` is the raw request before the cap. Neither is the applied delay: `ClaimedService` uses the larger of the poll interval and `retry_after_seconds`, and none once the attempt budget is spent. `state` is the extension's result state, not the durable claim outcome. A claim whose final result is not complete or unchanged, and whose satellite printed input-limit figures on stderr (`input_limit_exceeded`) also carries `extension_status.inflated_bytes`, `extension_status.budget_bytes`, and `extension_status.compressed_bytes` (integers only, relayed through a fixed allowlist, #9823). A claim whose final result is complete, and whose satellite printed its NVD seed timing on stderr, also carries `extension_status.nvd_seed_read_ms`, `extension_status.nvd_seed_buckets`, and `extension_status.nvd_seed_bytes` (integers only, relayed through a fixed allowlist, #11387; the `nvd_seed_read_ms` / `nvd_seed_bytes` pair is the Bar1 recorded pair tracked by #11386). A validated `aws` SDK claim whose satellite printed `service read` or Inspector v2 `posture read` lines on stderr also carries `extension_status.aws_service_read_ms` (a JSON object mapping host-canonical AWS service names from the host-owned static vocabulary to summed non-negative `duration_ms` integers) and/or `extension_status.aws_posture_duration_ms`, `extension_status.aws_posture_coverage_pages`, `extension_status.aws_posture_finding_pages`, and `extension_status.aws_posture_rows` (summed non-negative integers; scanned streaming up to 512 KiB / 2,048 lines while raw stderr stays capped at 64 KiB so trailing posture lines are preserved), plus `extension_status.aws_timing_records_dropped` (count of prefilter-matched records dropped for unknown keys, invalid types, or unknown/mismatched service names; omitted when 0) and `extension_status.aws_timings_truncated` (`true` when the streaming timing scan cap was exceeded; omitted when false, #12630). Never carries a scope, instance, work item, or claim id, a URL, or payload. |
| `group_call_id`, `attempt`, `statement_index`, `statement_count`, `template_id`, `row_count`, `run_duration_s`, `consume_duration_s`, `outcome`, `attempts`, `duration_s`, `post_callback_duration_s` | With `ESHU_NORNICDB_PROFILE_FILE_GROUPS=true`, separate each files-phase transaction callback attempt, each fixed File template, and the final managed-transaction outcome. `consume_duration_s` appears only when `Result.Consume` was called. `post_callback_duration_s` appears only after a callback completed successfully; it includes driver retry, network, and commit work, so it is not an isolated commit timer. Query text, parameters, paths, and raw errors are omitted. |
| `fencing_token` | On the "supply chain impact write superseded" WARN line: the database-issued token the rejected supply-chain impact pass drew before its evidence load. Diagnose a persistent superseded rate by comparing `SELECT last_value, is_called FROM supply_chain_impact_fencing_token_seq` with `SELECT MAX(fencing_token) FROM supply_chain_impact_write_admission`: the sequence lags the admitted watermark (repair: stop every reducer replica, run the seed in migration 154 by hand, restart them; see the core README) when `last_value` is below the maximum, or equals it while `is_called` is false (the next `nextval()` would reissue the admitted token); otherwise two workers are overtaking each other. It is an integer ordering value and carries no repository or package data. |

High-cardinality values such as file paths, repository paths, package names,
state locators, image digests, delivery IDs, and raw cloud resource identifiers
must not become metric labels. For cloud/runtime resource logs, use
`resource.fingerprint`, `resource.identity_kind`, and `resource.type` instead
of the raw identifier.

## Pipeline Phases

`pipeline_phase` is the stable filter for end-to-end debugging:

| Value | Covers |
| --- | --- |
| `discovery` | Repository selection and scope assignment. |
| `parsing` | File parse, snapshot, and content extraction. |
| `emission` | Fact envelope creation and durable commit. |
| `projection` | Fact-to-graph, content, or intent projection. |
| `reduction` | Reducer intent execution. |
| `shared` | Shared projection partition processing. |
| `query` | Read-path query operations. |
| `serve` | API or MCP request handling. |

Use `pipeline_phase` before searching by message text. Messages can change;
phase values are the durable operational contract.

## Triage Order

1. Start from `/admin/status` or queue metrics to identify the affected runtime.
2. Filter logs by `scope_id`, `generation_id`, `domain`, `partition_key`, or
   `request_id`.
3. Check `pipeline_phase` and `failure_class`.
4. Pivot to `trace_id` when the log line carries one.
5. Use exact errors and high-cardinality identifiers from logs to decide
   whether the failure is source data, storage, graph, retry, contention, or
   caller shape.

## Change Rules

When changing log behavior:

1. Add new frozen keys in `go/internal/telemetry/contract.go`, or in
   `logging.go` for scoped diagnostic keys when the grandfathered contract file
   cannot grow.
2. Register keys in `go/internal/telemetry/registry.go`.
3. Add helper functions in `go/internal/telemetry/logging.go` only when
   repeated call sites need them.
4. Update this page and [Cross-Service Correlation](cross-service-correlation.md)
   when the key affects async traceability.
5. Run `go test ./internal/telemetry -count=1`.

Do not add high-cardinality metric labels to avoid writing a log. Logs and
trace attributes are the right place for unbounded operational detail.
