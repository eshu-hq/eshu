# Claim And Queue Signals

This page covers workflow claim rotation, pacing, per-component quotas, claim-store selection, cross-service claim-plane commit fencing, reducer requeue reasons, the identity fact epoch cache, and package-manifest backfill and dependency reads. High-cardinality identifiers (scope IDs, fairness keys beyond top-10 depth series, package names, claim IDs) stay in logs and spans, never metric labels.

## Fair-Claim Rotation

Workflow queue claims run priority-then-rotation: lowest `claim_priority` tier (closed 0–4) first, then uniform rotation across that tier's fairness keys.

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `eshu_dp_workflow_fair_claims_total` | counter | `collector_kind`, `claim_priority` | Granted claims per priority tier; a flatlining tier with rising backlog is stalled. |
| `eshu_dp_workflow_fairness_key_depth` | gauge | top-10 fairness keys per collector family | Pending depth for the top 10 fairness keys (capped at 10 series/family at emission). One large key beside flat siblings means one account is behind. |
| `eshu_dp_workflow_fairness_key_count` | gauge | collector family | Distinct pending keys per family (denominator of the round-robin wait bound). |

The claimed-run span carries the raw `fairness_key` and `claim_priority`.

## Claim Pacing

Claim issuance paces grants under a hysteresis latch: per-domain pending depth first (`pacing_signal="domain"`, `domain="<collector_kind>/<collector_instance_id>"`), global pending depth ceiling (`pacing_signal="global"`, no `domain`), and per-source reducer backpressure (`pacing_signal="reducer_source"`, `domain="<source_system>"`).

Per-source reducer backpressure engages when at least `ESHU_SOURCE_BACKPRESSURE_DEPTH_FLOOR` claimable reducer rows are older than `ESHU_SOURCE_BACKPRESSURE_ENGAGE_AGE` and releases below `ESHU_SOURCE_BACKPRESSURE_RELEASE_AGE` (observed via `eshu_dp_queue_source_oldest_age_seconds` and `eshu_dp_queue_source_depth`; depth gauge below is omitted for `reducer_source`). Ingester deferrals count on `eshu_dp_reducer_admission_deferrals_total{reason="source_behind",source_system}`. Failed consults fail open (WARN log + `eshu_dp_reducer_admission_source_consult_failures_total{source_system}`; debug `pacing consult failed open` on depth query failures). Enabled consults are timed on `eshu_dp_reducer_admission_source_consult_duration_seconds` (`outcome`=`ok`|`error`, `source_system`/`collector_kind`; keep p95 `<= 100 ms` across `ESHU_SOURCE_BACKPRESSURE_SIGNAL_CACHE_TTL` backed by partial index `fact_work_items_reducer_claimable_source_idx`; unset `ESHU_SOURCE_BACKPRESSURE_*` records nothing). Engagement past `ESHU_SOURCE_BACKPRESSURE_MAX_ENGAGEMENT` marks `stuck` (still slowed, loud). Claim-hot consults run on hosted `collector-component-extension` and claimed-collector processes using core Postgres (claim-plane collectors record nothing here). Coordinator status publishes `source_pacing` rows as latch ground truth.

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `eshu_dp_workflow_claim_pacing_engaged_total` | counter | `pacing_signal`, `domain` (when applicable) | Latch engagements; only the consult that moved the shared latch row increments (+1 globally per engagement). |
| `eshu_dp_workflow_claim_pacing_active` | up/down gauge | `pacing_signal`, `domain` | Process-local active state (sum is `1` while engaged, `0` after every raising process reads release; transiently `2` across release/re-engage or `0` after raising-pod restart; check latch row / `source_pacing` for truth). |
| `eshu_dp_workflow_claim_pacing_stuck_total` | counter | `pacing_signal`, `domain` | Verdicts remaining engaged past `ESHU_SOURCE_BACKPRESSURE_MAX_ENGAGEMENT` above release watermark (never auto-released). |
| `eshu_dp_workflow_claim_pacing_delay_seconds` | histogram | `pacing_signal`, `domain` | Grant delay carried by paced claims. |
| `eshu_dp_workflow_claim_pacing_depth_pending` | gauge | `pacing_signal`, `domain` | Pending depth that fed the pacing verdict (`domain`/`global` only). |

## Claim Quotas

`spec.quotas.maxGenerationsPerHour` is enforced per `(component, scope)` per hour inside the coordinator grant transaction (so N scopes can grant up to N×limit/hour). `spec.quotas.maxFactsPerGeneration` is enforced fail-closed at extension-host emission: the host counts facts across pages and aborts before exceeding the cap. The coordinator builds its lookup once at startup from admitted manifests with at least one claims-enabled instance (conflicting declarations for the same kind fail startup; dormant manifests contribute no budget). Uniform override `ESHU_COMPONENT_QUOTA_MAX_GENERATIONS_PER_HOUR` overrides contributing manifests on restart. `ESHU_COMPONENT_QUOTA_MAX_FACTS_PER_GENERATION` wins over the manifest bound at extension-host emission (`Quota.Resolve`). Invalid values fail startup.

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `eshu_dp_workflow_claim_quota_exceeded_total` | counter | `collector_kind`, `quota_kind` (`generations_per_hour`) | Eligible claims blocked by hourly scope quota; releases when the database hour window rolls. |
| `eshu_dp_workflow_claim_quota_unreadable_fallback_total` | counter | `collector_kind` | Admitted floor-rate fallback grants (default 60/component/coordinator-hour) when quota state was unreadable; logs WARN with `quota.collector_kind`, `quota.limit` (`quota.scope_id` reserved). Floor denials throttle silently. |

## Workflow Claim Store

Each claim-aware hosted collector selects its workflow claim store once at startup: core Postgres when `ESHU_WORKFLOW_CLAIM_PLANE_URL` is blank, or the `eshu-workflow` `workflow.v1` HTTP claim plane when set (never falls back to Postgres; invalid URLs or core-only collectors `collector-vulnerability-intelligence` and `collector-component-extension` fail startup; see [Environment Variable Registry](../env-registry/collectors-platform.md)).

- Startup signals: INFO log `collector.workflow_control_store.selected` (`service`, `workflow_control_store`=`postgres`|`claim_plane`, `claim_plane_endpoint` scheme+host only) and counter `eshu_dp_workflow_control_store_selections_total{backend_kind}`.
- Request health (`go/internal/workflow/claimplane/claim_plane_client.go`): `eshu_dp_workflow_claim_plane_requests_total` and `eshu_dp_workflow_claim_plane_request_duration_seconds` (5ms–10s client timeout), labeled by `operation` (`ClaimNext`, `HeartbeatClaim`, `CompleteClaim`, `ReleaseClaim`, `FailClaimRetryable`, `FailClaimTerminal`, `CheckClaimPacing`, `ValidateAndPinClaimForCommit`, `ListCollectorInstances`, coordinator control routes) and closed `outcome`: `ok`, `rejected` (`stale_fence`, `lease_expired`, `claim_conflict`), `not_found` (idle on `ClaimNext`), `paced`, `invalid` (`invalid`/`version_mismatch`), `server_error`, `timeout`, `canceled` (rollout SIGTERM), `transport_error`, `decode_error`, `request_error`.
- Outage reading: rising `timeout`/`transport_error` on `ClaimNext` causes collector exit and orchestrator backoff; rising `timeout` on `HeartbeatClaim` risks lease reaps (`workflow_claim_mutations_total{code}`, `workflow_claim_reaps_total` on the claim plane) and subsequent `rejected` mutations. Before the commit fence is active on an instance, ingestion commits fail closed with `verify active workflow claim before ingestion commit` and climb `eshu_dp_workflow_claim_retries_total`.

## Claim-Plane Commit Fence

For collectors using `eshu-workflow`, ingestion commits pin the claim before opening the Postgres transaction, re-pin every `lease/3`, write a per-`(generation, work_item)` fence row, and refuse `COMMIT` within 5s of pin expiry (core Postgres collectors emit none of these).

| Signal | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `eshu_dp_ingestion_claim_fence_rejections_total` | counter | `reason` | Terminal refusals: `stale_fence`, `not_found`, `fence_token` (higher token committed), `fence_claim_mismatch` (integrity alarm, ERROR log). Retryable refusals: `deadline` (pin inside 5s margin), `pin_unavailable` (3×10s or `lease/3` attempts failed; no core tx opened). |
| `eshu_dp_ingestion_commit_repins_total` | counter | `outcome` | Commit-time re-pins: `ok`, `stale` (cancels commit), `error` (deferred to deadline check). |
| `eshu_dp_ingestion_commit_pin_slack_seconds` | histogram | none | Latest pin deadline minus store clock at pre-`COMMIT` (healthy: 40–60s on 60s lease; creeping toward 5s warns of slow commits or plane latency). |

Span `ingestion.commit.claim_fence` (`fence_mode="plane"`, `claim_id`, `fencing_token`, `work_item_id`, `generation_id`, `commit_id`, `outcome`) covers pin through `COMMIT`/refusal. Refusals log `claim-plane commit fence refused the commit` (WARN; ERROR for `fence_claim_mismatch`) with scope, generation, work item, claim, reason, requested/stored tokens, and pin slack. Rising `fence_token`/`stale_fence` points to lease/reap/commit latency; rising `deadline`/`pin_unavailable` with flat `stale_fence` points to claim-plane availability or clock skew.

## Reducer Requeue

Every reducer requeue stamps `fact_work_items.last_requeue_reason` from a closed set (NULL reads as `legacy_unclassified`; no `domain` label — break down via SQL `GROUP BY domain, last_requeue_reason`):

| Metric | Type | Use |
| --- | --- | --- |
| `eshu_dp_reducer_requeue_total` | counter | Rows returned to outstanding by `reason` (`retry_backoff`, `readiness_wait`, `waiting_wake`, `maintenance_reopen`, `producer_activation_settle`, `completion_wake`, `cross_scope_replay`, `fanout_holder`, `retouch_new_evidence`, `admin_replay`, `admin_reopen`, `recovery_redrive`). Counted post-commit (`waiting_wake` can run below `eshu_dp_reducer_waiting_wake_total{outcome="reopened"}`); replay-debt flags count once at schedule time; coalesced retouches on pending/retrying rows do not count. |
| `eshu_dp_reducer_requeue_depth` | gauge | Live queue depth by `stage`, `status`, `reason` (`legacy_unclassified` should trend to ~0 after rollout). |
| `eshu_dp_reducer_requeue_oldest_age_seconds` | gauge | Age of oldest outstanding reducer item by `reason`. Climbing `readiness_wait` age with flat counter means parked waits; climbing `recovery_redrive` means non-converging redrives. |

## Identity Fact Cache

Container-image and Kubernetes correlation handlers share one epoch-validated identity fact set. Healthy domains show many `shared` waiters per `reload_total`; high `passthrough_total{reason="epoch_moved"}`, `stale_epoch`, or `load_retry_total` means active sets move faster than a load.

| Metric | Type | Use |
| --- | --- | --- |
| `eshu_dp_identity_cache_reload_total`, `eshu_dp_identity_cache_load_retry_total`, `eshu_dp_identity_cache_reload_duration_seconds` | counter / histogram | Load attempts, single in-flight retries on epoch move, and load wall time. |
| `eshu_dp_identity_cache_passthrough_total` | counter | Uncached loads by `reason` (`cap_exceeded`, `size_unknown` serve consistent set; `epoch_moved`, `probe_error` discard and fail leader with retryable `identity_epoch_unstable`). |
| `eshu_dp_identity_cache_flight_waiter_total` | counter | Waiters joining a flight by `outcome`: `shared`, `shared_error` (load error costs every waiter 1 attempt), `stale_epoch`, `leader_canceled`, `torn_set`, `gave_up_flights` (3 unserved flights = churn), `gave_up_wall` (1 heartbeat = 30s on 60s lease = slow flight). `gave_up_*` run a final probe (unless budget already spent at lead decision) and fail retryably with `identity_epoch_unstable` (tracked via `eshu_dp_reducer_retry_surge_total` and `eshu_dp_queue_dead_letters_total{queue="reducer",failure_class="identity_epoch_unstable"}` after `ESHU_REDUCER_MAX_ATTEMPTS`). |
| `eshu_dp_identity_cache_hit_total`, `eshu_dp_identity_cache_miss_total`, `eshu_dp_identity_cache_probe_duration_seconds` | counter / histogram | Cache hits, misses, and per-call epoch probe duration. |

## Package Manifest Backfill

The reducer sidecar backfill rebuilds one scope via a start transaction plus one transaction per 500-fact page, taking `ingestion_scopes` `FOR NO KEY UPDATE` under a 5s `lock_timeout`. Pass-level gauges live in [Reducer And Storage Metrics](metrics-reducer-storage.md#package-consumption-sidecar-repair-and-id-anchor-census).

| Metric | Type | Meaning |
| --- | --- | --- |
| `eshu_dp_package_manifest_backfill_page_duration_seconds`, `eshu_dp_package_manifest_backfill_scope_lock_wait_seconds` | histogram | Per-transaction time by `outcome` (`committed`, `lock_timeout`, `failed`) and `ingestion_scopes` row lock wait. Tail toward 5s means ingester held the scope row; `lock_timeout` with low scope lock wait means SQLSTATE 55P03 on dirty-scope or sidecar rows (check `scope_failed` log error). |
| `eshu_dp_package_manifest_backfill_scope_rebuilds_total` | counter | Scope rebuilds by `phase` (`initial`, `dirty_repair`) and `outcome` (`cleared`, `left_dirty` — harmless concurrent dirty rewrite repaired later, `skipped`, `disappeared`, `lock_timeout`, `failed`). |
| `eshu_dp_package_manifest_non_ascii_names_total` | counter | Manifest dependency rows with non-ASCII package names by `ecosystem` (counted per commit attempt; paired with `event_name=package_manifest_consumption_keys.non_ascii_names` carrying `scope_id`, `generation_id`, `ecosystem`, `rows`). |

## Package Manifest Dependency Read

`ListActivePackageManifestDependencyFacts` loads active Git manifest dependency rows in 500-row unnamed-statement custom-plan keyset pages. Completed reads emit samples labeled by `read` (`plain`, `maven_family`, or bug `unclassified`):

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `eshu_dp_package_manifest_dependency_read_seconds` | histogram | `read` | Whole-read wall time (includes delta-base pages). Rising wall time at flat pages signals plan regression. |
| `eshu_dp_package_manifest_dependency_read_pages` | histogram | `read` | Keyset pages issued for the active query. |
| `eshu_dp_package_manifest_dependency_read_delta_union_total` | counter | `read`, `outcome` | Delta-base union decisions per delta-active scope: `union_base_found`, `union_base_unmatched`, `union_base_missing`, `union_scope_mismatch`, `union_no_baseline`, `union_resolve_failed`. |

`union_base_missing` and `union_scope_mismatch` fall back to delta rows only and log WARN (`scope_id`, `generation_id`, `delta_baseline_commit_sha`, `delta_union_base_commit_sha`), which can cause `reducer_security_alert_reconciliation` (upsert-only) to commit `reconciliation_status = provider_only` (`provider_only=<n>` on handler success log) until forced full re-parse; see Delta-base union.
