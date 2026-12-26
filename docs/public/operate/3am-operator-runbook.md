# 3 AM Operator Runbook

Start from the symptom you were paged for and follow one path. Each path names
the status endpoint to read, the metric to chart, the trace or log field to
pivot on, and the one safe remediation step. Every signal below is a deterministic
read; none requires spelunking, an LLM provider, or write access to the graph.

Begin every page the same way:

```bash
curl -fsS -H "Authorization: Bearer $ESHU_API_KEY" "$ESHU_SERVICE_URL/api/v0/status/operator-control-plane"
```

The operator control-plane read model answers "what is broken, stale, blocked,
or safe to replay" in one call: queue depth with claim-latency and stuck-work
signals, reducer-domain backlogs, collector-family promotion verdicts with the
newest proof artifact, and dead-letter state classed by reducer domain and the
collector-generation commit path. Its `health.state` and the four sections below
route you to the right path. The MCP tool `get_operator_control_plane` returns
the same payload for assistant-driven triage.

!!! note "Scope and redaction"
    Scoped tokens receive the same aggregate counts with raw work-item, scope,
    and generation identifiers and instance-level labels withheld. Never paste a
    raw ARN, hostname, IP, key path, or repo-local secret into a ticket; the
    status surfaces already redact these and expose only `resource.fingerprint`,
    `resource.identity_kind`, and `resource.type`.

## Symptom: stale answer

A query returned an answer the user says is out of date, or a truth envelope
reported `truth.freshness.state = stale`.

- **Status endpoint:** `GET /api/v0/status/freshness-causality`. It explains
  staleness by closed cause (`pending_repo_generation`, `reducer_backlog`,
  `dead_lettered_domain`, `missing_collector_completion`, and the per-answer
  `content_coverage_unavailable`, `unsupported_profile`, `retention_expired`),
  shows the generation lifecycle including retired (superseded) generations, and
  reports pending projection work. Each observed cause carries a bounded
  `next_check` drilldown.
- **Metric:** `eshu_runtime_queue_oldest_outstanding_age_seconds` and
  `eshu_dp_queue_oldest_age_seconds` show how far behind projection is, counting each fact work item from `COALESCE(reopened_at, created_at)` (an item restarts at the reopen whenever it becomes outstanding again: a reducer reopen from `succeeded`, a dead-letter or failed replay, the poison sweep, or a projector re-drive, #9320; a re-driven claim whose lease expired keeps its earlier age).
- **Trace / log field:** pivot on `generation_id` and `domain` from the
  freshness `recent_transitions` rows to the `projector.run` and `reducer.run`
  spans for the lagging scope; `pipeline_phase` separates `projection` from
  `reduction`.
- **Safe remediation:** if the cause is `pending_repo_generation` or
  `reducer_backlog`, the answer is catching up on its own — confirm
  `state = building` and let it drain. If the cause is `dead_lettered_domain`,
  follow [deadletter growth](#symptom-deadletter-growth). Do not force a replay
  for a building scope.
- **Empty security-alert answer:** a zero-row security-alert reconciliation
  read with `coverage.state` other than `complete` names its cause in
  `coverage.reasons`. `collector_not_configured` and
  `repository_outside_target_set` are configuration: add an enabled
  `security_alert` instance or a target that covers the repository. The
  `repository_outside_target_set` reason also covers a repository with no
  provider slug mapped yet. `host_scope_membership_unknown` is not
  configuration you can fix this way: a component-hosted satellite is
  enabled, but its repository membership lives in its activation file,
  not in its claim, so no read can prove the repository is outside it.
  Do not add a claim target for this reason; check the satellite's
  activation-file targets and confirm the instance is healthy with
  `GET /api/v0/status/collectors` and
  `GET /api/v0/status/collector-readiness` instead. The stage log still
  carries `collector_state=outside_target_set` for this verdict: that is
  the bounded fallback token the stage log reuses, not a per-scope state
  this path reads — the verdict is classified before any per-scope
  collection state is observed.
  `no_committed_generation` is still collecting. `collector_state_unavailable`
  means the state read failed: the stage log's `error_class` is
  `deadline_exceeded` (the 1 s deadline), `bound_exceeded` (more than 64
  instances or 1,024 covering targets; reduce the configured targets),
  `query_failed` (a store error), or `canceled` (the caller left; not
  counted). `no_authorized_repositories` is a scoped token with no grants; fix
  its grants. An `org_repository_*` reason or
  `provider_open_alert_page_limit_reached` (#8943) means the collector is
  healthy but did not read that repository of an `org` target in full, so the
  empty answer is `target_incomplete`, `derived`, and `fresh`: key on
  `coverage.state`, not freshness. `org_repository_fanout_cap_reached` is a
  repository past the 100-repository per-claim cap: an `org` target reads only
  its first 100 same-org repositories on every claim, so the rest keep this
  reason until the target is split. If `skipped_cap` is non-zero on every claim
  of one target, or the collector logged `security_alert.org_fanout_over_cap`
  at startup, split the target into org targets of at most 100 same-org
  repositories with disjoint allowlists and distinct `scope_id` values, or use
  `repository`-scope targets (#9019 tracks doing it automatically). `org_repository_read_rate_limited` is a
  rate limit that stopped the fan-out: wait for the limit to reset or raise the
  credential's budget. `org_repository_alerts_disabled` means Dependabot alerts
  are off for the repository: enable them. `org_repository_read_failed` and
  `org_repository_fanout_stopped` come from a failed read (not found, a
  credential or access problem, a 5xx): check the credential and the
  repository's access. The walk stops at the first failing repository
  (`org_repository_read_failed`) and labels the repositories behind it
  `org_repository_fanout_stopped`; fix or remove every repository labeled
  `org_repository_read_failed`, in order. A stuck start is
  `fanout_next_repository IS NULL AND fanout_lap_repository IS NOT NULL` on the
  newest generation's read state row, which means a failed read at the last
  allowlist entry closed a lap (the span attribute
  `eshu.security_alert.org_fanout.lapped` is true). Removing that last entry from
  the allowlist ends the lap and the forward walk resumes. Fixing it ends the
  lap only after every earlier failing repository is fixed too, because the lap
  ends on a full read. `provider_open_alert_page_limit_reached` means the
  repository's own alerts exceed `max_pages` x 100: raise `max_pages`.
  `org_repository_read_incomplete` is a reason a newer collector stored that
  this build does not know. To list the cut-short targets, use the query in
  [Provider Alert Parity](../reference/security-intelligence-source-coverage.md#provider-alert-parity-eshu-collector-security-alerts).
  `terminal_fetch_failure:<class>`
  is a terminal fetch failure (`auth_denied` means the provider refused the
  target's credential; `retryable` or `attempt_budget_exhausted` means the
  retry budget ran out; `identity_mismatch`, `collect_failure`, and
  `commit_failure` come from the claim runner, not the provider); follow
  [collector failure](#symptom-collector-failure). The
  `supply chain query stage completed` log for stage
  `security_alert_collection_state` carries `coverage_state`, `coverage_reason`,
  and `collector_state`, and `eshu_dp_query_security_alert_empty_answers_total`
  counts these answers by `coverage_state` and `reason`.

## Symptom: stuck reducer

Projection has stopped advancing: `health.state = stalled`, or outstanding work
is not draining.

- **Status endpoint:** the operator control-plane `queue.claim_latency`
  (`overdue_claims`, `oldest_outstanding_age`, `coordinator_oldest_pending`) and
  `queue.stuck` (`oldest_outstanding_age`, `blocked_conflicts`); drill into
  `reducer_domains` for the hottest domain.
- **Metric:** `eshu_runtime_health_state` and `/healthz` confirm process
  liveness, `eshu_runtime_queue_outstanding` vs
  `eshu_runtime_queue_in_flight` separates backlog from claimed work, and
  `eshu_dp_reducer_run_duration_seconds` shows slow handlers. Treat
  `eshu_dp_worker_pool_active` as in-flight worker intent, not process liveness.
  During migration 096, a nonzero
  `eshu_runtime_provenance_edge_identity_upgrade_required` with
  `eshu_runtime_provenance_edge_identity_upgrade_applied=1` attributes
  apparently successful work returning to pending to an incompatible old
  reducer.
- **Trace / log field:** the `reducer.run` span carries `domain`,
  `partition_key`, and `conflict_key`; a hot `conflict_key` with many
  `blocked_conflicts` points at conflict-domain contention rather than a crash.
- **Safe remediation:** if `overdue_claims > 0` and the reducer process is
  healthy, the lease holder may have died after claiming work — claims expire
  and re-deliver on their own. Confirm `/healthz` or runtime status plus
  `eshu_runtime_queue_in_flight` / `overdue_claims`, then let the lease lapse.
  Do not require `eshu_dp_worker_pool_active > 0` during the wait; it can be `0`
  after the handler has exited. Do not lower worker counts to "unstick" a
  non-idempotent write; that hides the defect.
  If the migration 096 gauges identify an old reducer, roll that reducer
  forward. Do not disable the compatibility-fence triggers.

### Deferred reconciliation: `security_alert_reconciliation_waiting_for_impact` and `..._impact_not_ready`

A `security_alert_reconciliation` work item that logs WARN `reducer execution deferred`
is waiting by design. The repository has alert facts and owned dependency
evidence, but the package has no impact finding yet. Two failure classes mark
the wait, and they differ in what the wait costs:

- `security_alert_reconciliation_impact_not_ready` (#8827): the
  `supply_chain_impact` work of the same scope and generation is still pending,
  retrying, claimed, or running. This wait is free: the queue keeps
  `attempt_count`, so the reconciliation can wait through any number of
  cycles without being given up. The INFO log `security alert reconciliation
  deferred: supply chain impact in flight for the same scope generation` and
  `eshu_dp_security_alert_reconciliation_impact_wait_total{outcome="deferred_in_flight"}`
  name it, with the producer's `impact_pending`/`impact_retrying`/`impact_claimed`/`impact_running`
  counts and `producer_elapsed` against `producer_max_wait` (30 minutes).
- `security_alert_reconciliation_waiting_for_impact`: no impact work is in
  flight for that scope generation (it finished, dead-lettered, or never
  existed) yet no finding exists for the package. This wait counts against the
  retry budget, and the handler caps it at attempt 3.

Both are counted as
`eshu_dp_reducer_executions_total{domain="security_alert_reconciliation",status="deferred"}`,
not `failed`.

- **Do nothing** while the deferred count is small and the impact findings
  arrive on the next attempt. Do not page on `deferred` alone.
- **Worry** when `deferred_in_flight` keeps rising for one scope. The wait is
  bounded by elapsed time: once the producer row shows no claim, retry, or
  heartbeat for 30 minutes, the reconciliation stops waiting on it and takes
  the counting path. Find the holder with
  `eshu_runtime_domain_oldest_age_seconds{domain="supply_chain_impact"}`, and in
  the status endpoint's blockage view: a reconciliation fenced behind a live
  producer lease appears there under the scope's conflict key, and its
  `holder_domain` names the domain that holds the lease (`supply_chain_impact`
  for this wait). An empty `holder_domain` means no lease holds the fence: the
  row is gated by a missing readiness requirement.
- **Worry** when
  `eshu_dp_security_alert_reconciliation_impact_wait_total{outcome="gave_up_unmatched"}`
  or `{outcome="gave_up_bound_exceeded"}` rises. That is the handler giving up:
  it wrote `unmatched` decisions and the attempt recorded `succeeded`. The WARN
  log `security alert reconciliation gave up waiting for impact evidence and
  wrote unmatched decisions` names the `scope_id`, `generation_id`,
  `attempt_count`, and `impact_wait_outcome`, and the same attempt's success
  line carries `sub_signal_impact_wait_gave_up=1`. `gave_up_unmatched` means no impact work
  was in flight (check whether `supply_chain_impact` dead-lettered for that
  scope); `gave_up_bound_exceeded` means it was in flight but stuck for over 30
  minutes. The written rows carry the same `impact_wait_outcome` on the
  reconciliation API and MCP rows. `{outcome="producer_settled"}` is not a
  give-up: the impact work succeeded and matched nothing, so its rows carry no
  `impact_wait_outcome`.
- A `failed` execution with the `waiting_for_impact` class is not a normal end
  of the wait. It means `ESHU_REDUCER_MAX_ATTEMPTS` is 1 or 2, so the queue
  dead-letters before the handler's cap of 3, or the error is a real one. Replay
  the class from [deadletter growth](#symptom-deadletter-growth).

## Symptom: collector failure

A source is not refreshing, or a collector family reports unhealthy.

- **Status endpoint:** operator control-plane `collector_families` (per-kind
  `promotion_state`, `health`, `claim_state`, `reducer_readback`, newest
  `last_observed_at`, and `blockers`), or `GET /api/v0/status/collector-readiness`
  for the full fleet with recommended next actions.
- **Metric:** `eshu_dp_collector_observe_duration_seconds` and the
  `collector_generation` dead-letter counts in the operator read model
  (`dead_letters.collector_generation`).
- **Trace / log field:** the `collector.observe` and `collector.stream` spans
  carry `source_system` and `collector_kind`; `failure_class` on the log line
  classifies the failure. Source identity appears only as `resource.fingerprint`
  / `resource.identity_kind`.
- **Terminal fetch failure:** an instance whose collection failed terminally,
  for example with revoked credentials, reports `promotion_state=failed` and the
  blocker `terminal fetch failure: <class> (<operation>)` on
  `GET /api/v0/status/collector-readiness`, and `health=degraded` with
  `last_failure_class` on `GET /api/v0/status/collectors`. Classes every kind
  shares: `auth_denied`
  (fix the credential or grant), `not_found` (check the target exists and the
  credential can see it; for the security-alert collector it also means the
  repository has Dependabot alerts disabled, which GitHub answers with a 403),
  `rate_limited` (wait or lower the schedule),
  `retryable` or `attempt_budget_exhausted` (the retry budget ran out on a
  transient failure; check provider health, then let the next cycle run),
  `identity_mismatch` (the collected generation did not match its claim; check
  the collector log for the scope), and `terminal`, `collect_failure`,
  `commit_failure`, or `unknown` (read the collector log line carrying
  `failure_class`). A kind also reports its own classes: for example `jira`
  `permission_hidden`, `aws` `permission_denied` or `stale_fence`, the registry
  kinds `registry_auth_denied` (fix the registry credential), and `scanner_worker`
  `timeout`; any kind running under the extension host can also report
  `invalid_claim`, `invalid_result`, `launch_failure`, `source_state_record`, or
  `status_record` (one of the host's bounded `invalid_result` rejections names
  the rule and a bounded description of the offending value, never the raw
  extension text), and a class
  an extension defines reads `extension_defined`,
  on a kind that is not first-party or on a component-activated instance of a
  first-party kind.
  The full table is in
  [Collector Terminal Failure Readiness](../reference/http-api/collector-terminal-failure.md#values). The
  gauge `eshu_runtime_coordinator_collector_terminal_failure_instances` counts
  affected instances by `collector_kind` and `failure_class`; read it with
  `max by (collector_kind, failure_class)`, never summed, because every runtime
  exports the same value. A failure counts while it is recent (within
  3 x the instance's `scan_interval`, 30 minute floor) and no later completed
  work item exists for the same instance and scope. It clears when you fix the
  cause and the next cycle completes that scope, or when you remove the target
  and wait one window. Pending or retrying items do not clear it. If the
  failure is expected and nobody will fix it (a repository deleted upstream, a
  credential revoked on purpose, a removed target you will not wait a window
  for), find its scope with `eshu admin collector-failure list` (collector
  kind, instance; admin token) and acknowledge it with
  `eshu admin collector-failure acknowledge` (collector kind, instance, scope,
  reason; admin token). The instance then reads
  `partial` with the blocker `terminal fetch failure acknowledged: <class>
  (<operation>)` instead of `failed`, never healthy, and the failure is reported
  again if it changes class or fails after a completed work item on that scope.
  Do not acknowledge anything you intend to fix: fix it and let a completed work
  item clear it. Check that the coordinator is running first, because a failure
  that vanishes with a stopped coordinator is not an expected failure. See
  [Acknowledge a failure](../reference/http-api/collector-terminal-failure.md#acknowledge-a-failure).
  The gauge
  `eshu_runtime_coordinator_collector_terminal_failure_acknowledged_instances`
  counts what is acknowledged. A failure that
  disappears while the coordinator is down or the backlog is stuck is not
  recovery: check coordinator liveness first. Empty security-alert answers are
  not proof of health while this is set.
- **Safe remediation:** a `gated`, `disabled`, or `unsupported` family is usually
  intentional configuration, not an outage — read the `blockers`. A collector
  whose commit dead-lettered before reaching the queue is handled under
  [deadletter growth](#symptom-deadletter-growth).

## Symptom: deadletter growth

Dead-letter counts are rising in the operator read model
(`dead_letters.queue_dead_letter`, `by_domain`, or `collector_generation`).

- **Status endpoint:** operator control-plane `dead_letters` for the class
  breakdown and `latest_failure` (newest `failure_class`, `domain`, and — for
  shared tokens — the correlating `work_item_id`/`scope_id`/`generation_id`).
- **Metric:** `eshu_runtime_queue_dead_letter` and, on `/admin/status`,
  `collector_generation_dead_letters.oldest_dead_letter_age_seconds`.
- **Trace / log field:** pivot on `failure_class` + `domain`; the
  [failure classification](../reference/telemetry/logs.md) separates retryable
  (`dependency_unavailable`, `timeout`) from non-retryable (`input_invalid`) and
  quarantined (`unsafe_payload`) classes.
- **Safe remediation — replay is guarded.** Use the safe replay workflow:

    ```bash
    curl -fsS -X POST -H "Authorization: Bearer $ESHU_API_KEY" \
      -H "Content-Type: application/json" \
      "$ESHU_SERVICE_URL/api/v0/admin/replay" \
      -d '{"failure_class":"timeout","reason":"<why this is safe now>","idempotency_key":"<unique-key>"}'
    ```

    Replay requires an explicit `reason`, an `idempotency_key` (so retries and
    concurrent delivery never double-replay), and an admin (all-scopes) token.
    The `input_invalid`, `unsafe_payload`, `projection_bug`, and
    `resource_exhausted` classes are excluded from broad replays and return `422`
    on an explicit `failure_class` or `work_item_ids` target unless you set
    `force=true` after fixing the cause
    ([refusal contract](../reference/http-api/status-admin.md#admin-replay-refusals)). A duplicate key returns the prior
    outcome (`duplicate=true`); a reused key with different parameters, or one
    whose replay is in progress, returns `409`. The CLI mirrors this:
    `eshu admin facts replay --reason "<why>" --failure-class timeout`. Every
    accepted or refused replay records an `admin_recovery_action` governance audit
    event carrying no secret values. See
    [Safe Replay Workflow](../reference/http-api/status-admin.md#safe-replay-workflow).
- **Own-gate dead letters (#7597):** a `deployable_unit_correlation` or
  `workload_materialization` dead letter in `*_producer_dead_lettered` or
  `*_producer_missing` waits on its scope generation's `deployment_mapping`
  producer. Replay or fix the producer first; its activation reopens these
  consumers on its own (`eshu_dp_reducer_own_gate_wake_total`). If the scope's
  relationship generation is already `active` and the consumer is still
  dead-lettered, replay the consumer with
  `"failure_class":"deployable_unit_correlation_producer_dead_lettered"` (or the
  matching `workload_materialization_*` or `*_producer_missing` class).

## Symptom: graph backend degradation

Queries are slow or erroring while the queue looks healthy.

- **Status endpoint:** `GET /readyz` for dependency readiness, then
  `GET /api/v0/status/pipeline` for the projection view.
- **Metric:** `eshu_api_requests_total` and `eshu_api_request_duration_seconds`
  (emitted by `eshu-api`, replacing the retired in-tree `eshu_dp_api_request_*`
  metrics), `eshu_dp_neo4j_query_duration_seconds`, and
  `eshu_dp_postgres_query_duration_seconds`; elevated read latency with a
  healthy queue points at the API handler or graph/storage backend, not the
  projection pipeline.
- **Trace / log field:** the `query.*` spans with their `postgres.query` /
  `neo4j.query` children isolate whether time is spent in the API handler or the
  backend; `eshu.store` names the backend.
- **Safe remediation:** confirm the backend's own health and headroom before
  touching Eshu. Do not raise worker or batch defaults to compensate for a slow
  backend; that moves contention, it does not remove it. See
  [Cypher Performance](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/cypher-performance.md).

## Symptom: missing proof

A release gate or audit needs a proof artifact that is not present.

- **Status endpoint:** operator control-plane `collector_families[].last_observed_at`
  is the newest proof-artifact timestamp per family;
  `GET /api/v0/status/collector-readiness` reports each family's last proof time,
  blockers, and recommended next action.
- **Metric / field:** the `collector.observe` span's `last_observed_at` and the
  promotion `telemetry` handles name the exact metric and span to chart for the
  family.
- **Safe remediation:** an absent proof for a `gated` or `unsupported` family is
  expected — read the family `blockers`. For an implemented family with stale
  proof, follow [collector failure](#symptom-collector-failure). Record the
  proof commands actually run; an explanation alone is not proof. See
  [Local Testing](../reference/local-testing.md) for the proof gates.

## Symptom: key sidecar tables keep growing

`relationship_reference_candidate_keys`, `package_manifest_consumption_keys`,
`package_registry_identity_keys` or `security_alert_reconciliation_keys`
grows while retention prunes facts.

- **Census:** since #7420 no foreign key removes these rows with their facts;
  retention deletes them explicitly. Run the read-only census below
  (`OrphanCensusSQL` in `go/internal/storage/postgres/facts/keys/census.go`):
  one row per table, scope and generation with orphan key rows, nothing on a healthy
  database; it scans `fact_records` once per table, so run it off-peak or on a replica.
- **Metric:** `eshu_dp_generation_retention_rows_pruned_total` with the four
  table values should move with the `fact_records` value while generations
  carry keys.
- **Log:** the reducer WARN `generation retention fact key delete differs
  from its pre-count` names a pruned batch whose key delete removed more or
  fewer rows than the batch counted (`fact_key_rows_pruned`, `fact_key_rows_counted`).
  The pre-count joins keys to their facts, so extra deleted rows were orphans; rerun the census.
- **Rollout check:** if one release carries both #7420 changes (the explicit
  key deletes and migrations 188 to 190), a retention pod from the older image
  that still runs after `db-migrate` prunes generations without deleting their
  keys. Run the census once the rollout completes.
- **Safe remediation:** queries never read an orphan key row, so answers stay
  correct; the cost is storage. Run the cleanup below once per reported scope
  (`$1`) and generation (`$2`), rerun the census, then find the fact delete that
  skipped the key deletes — never a `fact_id`-only anti-join, which misses keys that point at a fact of another generation.

```sql
SELECT 'relationship_reference_candidate_keys' AS table_name,
    keys.scope_id, keys.generation_id, count(*) AS orphan_rows
FROM relationship_reference_candidate_keys AS keys
WHERE NOT EXISTS (
    SELECT 1 FROM fact_records AS fact
    WHERE fact.fact_id = keys.fact_id AND fact.scope_id = keys.scope_id AND fact.generation_id = keys.generation_id
)
GROUP BY keys.scope_id, keys.generation_id
UNION ALL
SELECT 'package_manifest_consumption_keys', keys.scope_id, keys.generation_id, count(*)
FROM package_manifest_consumption_keys AS keys
WHERE NOT EXISTS (
    SELECT 1 FROM fact_records AS fact
    WHERE fact.fact_id = keys.fact_id AND fact.scope_id = keys.scope_id AND fact.generation_id = keys.generation_id
)
GROUP BY keys.scope_id, keys.generation_id
UNION ALL
SELECT 'package_registry_identity_keys', keys.scope_id, keys.generation_id, count(*)
FROM package_registry_identity_keys AS keys
WHERE NOT EXISTS (
    SELECT 1 FROM fact_records AS fact
    WHERE fact.fact_id = keys.fact_id AND fact.scope_id = keys.scope_id AND fact.generation_id = keys.generation_id
)
GROUP BY keys.scope_id, keys.generation_id
UNION ALL
SELECT 'security_alert_reconciliation_keys', keys.scope_id, keys.generation_id, count(*)
FROM security_alert_reconciliation_keys AS keys
WHERE NOT EXISTS (
    SELECT 1 FROM fact_records AS fact
    WHERE fact.fact_id = keys.fact_id AND fact.scope_id = keys.scope_id AND fact.generation_id = keys.generation_id
)
GROUP BY keys.scope_id, keys.generation_id
ORDER BY 1, 2, 3
```

```sql
WITH relationship AS (
    DELETE FROM relationship_reference_candidate_keys AS keys
    WHERE keys.scope_id = $1 AND keys.generation_id = $2 AND NOT EXISTS (SELECT 1 FROM fact_records AS fact
        WHERE fact.fact_id = keys.fact_id AND fact.scope_id = keys.scope_id AND fact.generation_id = keys.generation_id)
    RETURNING 1
), manifest AS (
    DELETE FROM package_manifest_consumption_keys AS keys
    WHERE keys.scope_id = $1 AND keys.generation_id = $2 AND NOT EXISTS (SELECT 1 FROM fact_records AS fact
        WHERE fact.fact_id = keys.fact_id AND fact.scope_id = keys.scope_id AND fact.generation_id = keys.generation_id)
    RETURNING 1
), registry AS (
    DELETE FROM package_registry_identity_keys AS keys
    WHERE keys.scope_id = $1 AND keys.generation_id = $2 AND NOT EXISTS (SELECT 1 FROM fact_records AS fact
        WHERE fact.fact_id = keys.fact_id AND fact.scope_id = keys.scope_id AND fact.generation_id = keys.generation_id)
    RETURNING 1
), security_alert AS (
    DELETE FROM security_alert_reconciliation_keys AS keys
    WHERE keys.scope_id = $1 AND keys.generation_id = $2 AND NOT EXISTS (SELECT 1 FROM fact_records AS fact
        WHERE fact.fact_id = keys.fact_id AND fact.scope_id = keys.scope_id AND fact.generation_id = keys.generation_id)
    RETURNING 1
)
SELECT (SELECT count(*) FROM relationship) AS relationship_reference_candidate_keys, (SELECT count(*) FROM manifest) AS package_manifest_consumption_keys,
    (SELECT count(*) FROM registry) AS package_registry_identity_keys, (SELECT count(*) FROM security_alert) AS security_alert_reconciliation_keys
```

## Symptom: search index tables keep growing

`eshu_search_index_terms` or `eshu_search_index_documents` grows while retention holds superseded generations for the fact-history window. Readers join the scope's active generation, so a superseded generation's index rows are read-invisible; they are derived from facts the hold keeps anyway.

- **Census:** run the attribution query (#7932) on a replica with the deployed settings to confirm the bytes sit in superseded generations' index rows rather than live bloat.
- **Flag:** `ESHU_GENERATION_RETENTION_SEARCH_INDEX_SUPERSEDED_SWEEP_ENABLED` (bool, default `false`). With the switch off the sweep issues no SQL. Enablement is HELD until primary dead-tuple/bloat measurements for the terms and documents families are attached to #8231 — do not enable on row-count estimates alone.
- **Metric:** `eshu_dp_search_index_superseded_rows_swept_total{table}` moves per swept table while the sweep drains the backlog; phases `census_search_index_superseded` and `sweep_search_index_superseded` on `eshu_dp_generation_retention_phase_duration_seconds` time the listing and the batches.
- **Log:** one `generation retention search index superseded batch committed` line per committed batch (`scope_id`, `generation_id`, `table`, `batch_rows_deleted`); the per-run `generation retention search index superseded sweep completed` line carries `candidates`, `rows_swept`, `batches`, and `unswept_generations`. A backlog that does not fall across runs with rising `unswept_generations` means batches keep finding their generations ineligible — check the per-generation `... superseded generation swept` outcome (`ineligible` with live work or a moved active pointer; the sweep never touches those).
- **Safe remediation:** none needed for correctness — answers stay correct while the rows sit there; the cost is storage. To stop a running sweep, unset the flag and roll the reducer; committed batches stay deleted and later passes list nothing new. To restore a swept generation's index, re-run its search-document projection from the held facts (rebuild on demand, never eager). See [Generation Retention Search Index Pre-Delete](../reference/telemetry/generation-retention-search-index.md#search-index-pre-delete-superseded-sweep-census-and-online-reindex).

## Symptom: relationship tables keep growing

`relationship_evidence_facts`, `relationship_candidates`, `resolved_relationships` or `relationship_generations` grow with every re-index. Retention removes a generation's rows once no scope generation, active generation row or scope pointer names it (#10823). Deletes are on: `ESHU_GENERATION_RETENTION_RELATIONSHIP_SWEEP_ENABLED` defaults to `true` and the census always runs.

- **Census:** `eshu_dp_relationship_retention_orphan_generations{table}` (saturates at 5,000). Take exact counts, estimate WAL (orphan rows x 1.7 KB; replicas split the drain, so they raise the rate, not the total; measured 0.34 KB per row when a generation's rows sit together, and up to 4.3 KB right after a checkpoint, a figure from before each delete took a row lock, which adds about 55 B per row) and lower `..._ROW_CAP` if the drain rate is too high.
- **Deadlock check:** read `pg_stat_database.deadlocks` before and after a drain; the delta must be 0. The sweep never waits for a row lock, so it is no link in a row-lock cycle with a purge; a non-zero delta points at some other statement.
- **Stop:** set the flag to `false` and roll the reducer (unsetting it leaves deletes on); an interrupted batch rolls back whole. A removed `resolved_id` answers the existing 404.
- **Detail:** [Generation Retention Relationships](../reference/telemetry/generation-retention-search-index.md#generation-retention-relationships).

## Symptom: container-image support tables keep growing

`container_image_identity_support_sets` and `container_image_identity_supports` retain superseded sets outside `active_set_id`, `last_set_id`, and the 1h grace window (#12152). Deletes default off: `ESHU_RETENTION_CONTAINER_IMAGE_SUPPORT_DELETES_ENABLED=false` runs only the read-only census.

- **Census & progress:** watch `eshu_dp_retention_container_image_support_unreferenced_sets` (current eligible set backlog), `eshu_dp_retention_container_image_support_rows_swept_total{table}`, and `eshu_dp_retention_container_image_support_capped_total` (capped passes accelerate cadence to `pollInterval/6` unless `lock_timeout` occurred).
- **Contention & deadlocks:** inspect `eshu_dp_retention_container_image_support_sets_skipped_total{reason}` (`lock_busy` from `FOR UPDATE SKIP LOCKED` or `lock_timeout` from the 500ms `lock_timeout` guard) and `eshu_dp_generation_retention_failures_total{reason="container_image_support_sweep"}`. Verify `pg_stat_database.deadlocks` delta stays `0`; a persistent `lock_timeout` streak points to long-running concurrent writers on `container_image_identity_support_sets`.
- **Stop:** unset `ESHU_RETENTION_CONTAINER_IMAGE_SUPPORT_DELETES_ENABLED` (or set `false`) and roll the reducer; any in-flight batch rolls back whole (`<= 10,000` child rows/tx) while `active_set_id`, `last_set_id`, and sets `< 1h` old remain untouched.

## Escalation and proof

- For freshness causality across many scopes, the console **Freshness** dashboard renders these same signals (overall state, per-cause table, generation lifecycle, recent transitions) with the tenant-scoped view withholding raw identifiers.
- Capture the operator control-plane payload and the relevant metric series in the incident; both are deterministic reads safe to attach once redaction is confirmed.
- Related: [Health Checks](health-checks.md), [Telemetry](health-checks.md#telemetry-views-and-signal-order), [Troubleshooting](troubleshooting.md), and the [Hosted Operations Runbook](hosted-operations-runbook.md).
