# Reducer And Storage Metrics

This catalog covers reducer execution, shared follow-up, graph writes, storage,
correlation, supply-chain impact, capacity, and memory metrics. The identity
fact epoch cache counters (`eshu_dp_identity_cache_*`) and the
`identity_epoch_unstable` failure class are on the
[Identity Fact Cache Metrics](metrics-identity-cache.md) page.

## Reducer Execution

| Metric | Type | Use |
| --- | --- | --- |
| `eshu_dp_reducer_intents_enqueued_total` | counter | Reducer intent enqueue volume by domain. |
| `eshu_dp_reducer_admission_deferrals_total` | counter | Ingester source-local reducer intent enqueue deferrals while reducer backlog is at the configured high-water mark. |
| `eshu_dp_reducer_readiness_waits_total` | counter | Evaluations of a reducer handler's commit-first cross-scope readiness wait that had missing endpoints, by `domain` and `outcome`. `deferred`: the ready edges committed, then the intent returned a retryable readiness class to wait for the rest. `abandoned`: the missing set settled at first-defer plus the bound (30 min); it fires once per (scope, domain, missing set), because the anchor lives in `reducer_readiness_waits` and survives a superseding generation. `settled_missing`: a later evaluation committed at once on an already settled set, with no wait. Emitted by `iam_can_perform_materialization` and `workload_cloud_relationship_materialization`. A steady `abandoned` or `settled_missing` rate names upstream nodes that never materialize. |
| `eshu_dp_reducer_executions_total` | counter | Reducer execution volume by domain and status. `status="deferred"` (#7597) is a retryable failure in a class the queue exempts from the retry budget (a readiness wait such as `deployable_unit_correlation_resolution_not_ready`); it logs WARN `reducer execution deferred` with `failure_class` and is not counted as `failed`. `status="failed"` is every other handler failure, including the counting own-gate classes `*_producer_dead_lettered` and `*_producer_missing` on `deployable_unit_correlation` and `workload_materialization`, and logs ERROR `reducer execution failed`. A failure-rate alert on `status="failed"` therefore excludes readiness waits; watch a steady `deferred` rate per domain for a wait that never ends. `status="deferred"` also covers an expected wait that does spend the retry budget (#8826): `security_alert_reconciliation` returns `security_alert_reconciliation_waiting_for_impact` while a package has owned dependency evidence but no impact finding yet, and the attempt records `deferred` with the same WARN log while the attempt is below `ESHU_REDUCER_MAX_ATTEMPTS`. The handler waits on attempts 1 and 2 only: at attempt 3 it writes `unmatched` decisions and the attempt records `succeeded` with `sub_signal_impact_wait_gave_up=1` (not set when the same generation's impact work all succeeded, a genuine no-match, #8956), so at the default budget of 3 the wait never fails and nothing dead-letters. `failed` for this `failure_class` means the budget is 1 or 2, or a real error. While the same scope generation's `supply_chain_impact` work is in flight the wait uses the non-counting class `security_alert_reconciliation_impact_not_ready` instead (#8827): it records `deferred` the same way, keeps `attempt_count`, and is bounded by elapsed time, not by the budget; see [Security Alert Reconciliation Impact Wait](security-alert-reconciliation-impact-wait.md) and `eshu_dp_security_alert_reconciliation_impact_wait_total`. |
| `eshu_dp_reducer_own_gate_wake_total` | counter | Own-gate consumer wake statements (#7597), by `site` and `outcome`, once per statement. `site="activation"` runs inside every relationship-generation activation and reopens the generation's `deployable_unit_correlation`/`workload_materialization` dead letters in `*_producer_dead_lettered` or `*_producer_missing`; `site="fail"` runs after a consumer's own such dead letter and reopens it when the generation is already active. `outcome="reopened"` reopened at least one row, `noop` none, `error` the statement failed (activation rolled back and the producer retries; at `fail` the dead letter stays and an ERROR log names it). A steady `site="fail",outcome="reopened"` rate means consumers dead-letter after their producer activated. |
| `eshu_dp_reducer_maintenance_gate_pauses_total` | counter | Shared maintenance gate pauses (#12922), by `loop` and `reason`, once per paused pass. `concurrency_limit` means two gated loops already held slots; `index_build` and `replay_lag` mean Postgres health paused heavy maintenance; `probe_error` means the health probe failed and the gate failed closed. Alert on a sustained `reason="probe_error"` rate for any loop: maintenance is stalled until the probe recovers. The gated and ungated loop table is in the reducer background-maintenance doc. |
| `eshu_dp_reducer_waiting_reconcile_skipped_total` | counter | Wait rows the waiting audit kept for a later pass instead of dropping as reconciled (#12621), by `failure_class` and `reason`. `wait_row_unavailable`: a re-park, a wake, or another replica's audit holds the row lock, or the row is already gone. `queue_row_parked`: the queue row, re-read under that lock, is parked again. An occasional count is the guard working. A count that keeps rising for one `failure_class` while `eshu_dp_reducer_waiting_oldest_age_seconds` climbs means something holds that class's wait rows locked. |
| `eshu_dp_reducer_stale_generation_swept_rows_total` | counter | Reducer `fact_work_items` rows terminalized as `superseded` by the periodic stale-generation sweep (#10863). Claims fence these rows read-only at hand-out, so a flat counter with a growing stale backlog means the sweeper is stalled, not that stale work is executing. |
| `eshu_dp_reducer_stale_generation_sweep_passes_total` | counter | Stale-generation sweep cycles (#10863) by `outcome` (`ok`, `failed`), once per cycle (up to 10 bounded statements of 500 rows). A rising `failed` rate means cleanup is erroring; claims stay correct through the gate meanwhile. |
| `eshu_dp_reducer_stale_generation_sweep_duration_seconds` | histogram | Wall time of one stale-generation sweep cycle (#10863) by the same outcome. Full batches every cycle with rising duration means stale backlog is outrunning the per-cycle bound. |
| `eshu_dp_reducer_run_duration_seconds` | histogram | Handler execution window after a worker starts a work item. |
| `eshu_dp_reducer_queue_wait_seconds` | histogram | Time visible in the reducer queue before handler start. |
| `eshu_dp_reducer_batch_claim_size` | histogram | Batch claim size where batched reducer claiming is used. |
| `eshu_dp_reducer_batch_buffer_depth` | gauge | Current reducer batch prefetch items claimed and hold-heartbeated but not yet executing (`queue="reducer"`). A nonzero steady value with idle workers means the buffer holds prefetched work; stuck above the configured depth means a pop-side leak. |
| `eshu_dp_reducer_batch_buffer_dwell_seconds` | histogram | Time a prefetched item waits in the buffer between claim and worker execution start. Dropped items (evicted or drained) record none; a dwell climbing past the 60s claim lease means the hold heartbeat is the only thing keeping the claim alive. |
| `eshu_dp_reducer_batch_buffer_hold_heartbeat_failed_total` | counter | Reducer batch prefetch items evicted after their hold heartbeat failed during the buffer dwell, by `domain`. A rising rate means leases are dying in the buffer faster than workers drain it. |
| `eshu_dp_reducer_heartbeat_missed_total` | counter | Reducer lease heartbeat failures by domain, including the immediate pre-heartbeat emitted at claim time. A non-zero rate means a worker's lease may be reclaimed and re-executed by another worker. Completed handler wall time lands on `eshu_dp_reducer_handler_duration_seconds` by domain (the #10866 bound-setting measurement; histogram top bucket 3600s); handlers released without returning count on `eshu_dp_reducer_handler_abandoned_total` (shutdown release) or `eshu_dp_reducer_handler_timed_out_total` (expired per-domain bound, `failure_class="reducer_handler_timeout"`) by domain instead, with an ERROR `reducer execution failed` log line carrying the class. The configured bound per domain is exported on `eshu_dp_reducer_handler_timeout_seconds` (0 = unbounded); alert `eshu_dp_reducer_batch_worker_execution_age_seconds > on(domain) eshu_dp_reducer_handler_timeout_seconds` plus `increase(eshu_dp_reducer_handler_timed_out_total[10m]) > 0`. |
| `eshu_dp_work_wake_notifications_total` | counter | PostgreSQL `LISTEN/NOTIFY` push-wake notifications received by the dedicated unpooled `WorkWakeListener` (#11941), labeled by closed `stage` (`projector`, `reducer`). At 3 AM, a flat rate under active ingestion with rising `eshu_dp_work_wake_fallback_polls_total` means push-wakes are not reaching this pod (check `ESHU_WORK_WAKE_ENABLED`, PgBouncer bypass, or listener reconnect logs). |
| `eshu_dp_work_wake_reconnects_total` | counter | Reconnects of the dedicated unpooled `WorkWakeListener` connection after a drop or `pg_terminate_backend` (#11941), labeled by closed `stage` (`projector`, `reducer`). Each reconnect emits an immediate wake so missed notifications trigger a prompt claim check; a sustained rising rate points to Postgres primary restarts, idle-connection kills, or a transaction-mode pooler sitting in front of the listener DSN. |
| `eshu_dp_work_wake_fallback_polls_total` | counter | Idle claim-loop wakes triggered by the 2s–5s `ESHU_WORK_WAKE_FALLBACK_POLL_INTERVAL` safety-net timer when no push-wake arrived (#11941), labeled by closed `stage` (`projector`, `reducer`). Steady fallback polls during an idle queue are expected (one per 2s–5s); if they dominate while work is actively enqueued, push-wake delivery is degraded and claims are converging at the fallback interval instead of sub-50ms. |

`eshu_dp_reducer_executions_total{status="succeeded"}` means the reducer ACK completed. `ack_claim_rejected` marks a rejected single-item ACK, and each superseded claim dropped from a batch ACK (one record per dropped claim,
carrying its work item id); a successor whose ACK committed in such a batch is
recorded as `succeeded` with its result. `ack_outcome_unknown` marks a batch
whose ACK may have committed only some of its surviving items, or an ACK cut
short by shutdown. `fail_interrupted_by_shutdown` marks a `Fail` (its retry UPDATE or its wait-park statements) cut short by shutdown (#11256): the item retries on its backstop, its claim expires for reclaim, or it is already dead-lettered (the terminal update committed), the run stops cleanly, and the WARN log carries the handler error and the cancelled `Fail` error. `ack_abandoned_to_lease_expiry` marks an ACK, single-item or batch, that kept failing with a Postgres deadlock
(40P01) or serialization failure (40001) through its five attempts: the claim
stays leased and is reclaimed when the lease expires, and the run keeps
draining. A steady rate of it points at lock contention on the queue rows, not
at a stopping process. Inspect durable queue state before treating any of these
as completed work.

Compare queue wait with run duration before changing worker counts. High queue age with low run duration points to claim, routing, or conflict-domain pressure. High run duration points to the handler, store, or graph-write path.

## Package-Consumption Sidecar Repair

| Metric | Type | Use |
| --- | --- | --- |
| `eshu_dp_package_manifest_backfill_passes_total` | counter | Reducer repair attempts by closed `outcome`: `contended` (another replica owns the advisory lock), `failed`, `incomplete` (successful bounded pass, readiness still false or the sbt key repair still pending), or `ready`. |
| `eshu_dp_package_manifest_backfill_duration_seconds` | histogram | Election plus pass wall time by the same outcome; failed attempts are included. |
| `eshu_dp_package_manifest_backfill_last_success_unixtime` | gauge | Unix second of the last successful elected pass; use `time() - eshu_dp_package_manifest_backfill_last_success_unixtime` for pass age. It is absent until the first success. |
| `eshu_dp_package_manifest_backfill_dirty_scopes` | gauge | Dirty scopes after an elected successful pass, capped at 26; 26 means at least two 25-scope repair passes remain. Sampled by one bounded SQL read per pass, never by the scrape callback. |
| `eshu_dp_package_manifest_backfill_cursor_updated_unixtime` | gauge | Unix second when the initial scope-walk cursor last advanced; zero before the first scope. A flat cursor with `ready=0` and repeated `incomplete` passes warrants checking the per-scope progress logs. |
| `eshu_dp_package_manifest_backfill_ready` | gauge | One when both sidecars are ready after an elected successful pass, zero otherwise; a pending sbt key repair does not lower it, because readers are ready. Contended and failed passes do not overwrite the last known value. Per-page transaction timing, scope-row lock wait, and per-scope rebuild outcomes: [Package Manifest Backfill Page Timing](package-manifest-backfill.md). |
| `eshu_dp_security_alert_key_backfill_passes_total` | counter | Security-alert reconciliation key backfill passes (#12012) by closed `outcome`: `contended` (another replica holds advisory lock `(5318, 12012)`), `failed`, `incomplete` (more scopes remain or orphan verification did not reach 0), or `ready`. |
| `eshu_dp_security_alert_key_backfill_duration_seconds` | histogram | Election plus pass wall time of one security-alert reconciliation key backfill pass by the same closed `outcome`. |
| `eshu_dp_security_alert_key_backfill_ready` | gauge | One once `security_alert_reconciliation_keys_v1` is present after a completed rebuild and verified 0-orphan census, zero otherwise. Contended and failed passes preserve the last value. |
| `eshu_dp_security_alert_key_backfill_orphans` | gauge | Remaining orphan rows in `security_alert_reconciliation_keys` after a completed elected backfill pass (0 before the ready marker stamps). |
| `eshu_dp_security_alert_key_backfill_last_success_unixtime` | gauge | Unix second of the last successful elected security-alert reconciliation key backfill pass; `time() - eshu_dp_security_alert_key_backfill_last_success_unixtime` is pass age. |
| `eshu_dp_relationship_reference_key_backfill_passes_total` | counter | Relationship reference candidate key backfill passes (#12019, #12533) by closed `outcome`: `contended` (another replica holds advisory lock `(5318, 12019)`), `failed`, `incomplete` (more Pass 1/2/3 batches remain), `ready`, or `revoked` (post-ready pre-v3 `keys_version < 3` residue detected after cutover, revoking the v3 marker — and v2 if `keys_version < 2` rows exist — and immediately re-running Pass 1–4; paired with WARN log `event_name=relationship_reference_candidate_keys.readiness_marker_revoked`). |
| `eshu_dp_relationship_reference_key_backfill_duration_seconds` | histogram | Election plus pass wall time of one relationship reference candidate key backfill pass by the same closed `outcome`. |
| `eshu_dp_relationship_reference_key_backfill_ready` | gauge | One once `relationship_reference_candidate_keys_v3` is present after Pass 1 (`0` pre-v3 rows), Pass 2 (`0` missing active rows), and Pass 3 (`0` verified orphans) complete, zero otherwise (including after post-ready marker revocation while Pass 1–4 drain). Contended and failed passes preserve the last value. |
| `eshu_dp_relationship_reference_key_backfill_orphans` | gauge | Remaining orphan rows in `relationship_reference_candidate_keys` observed during Pass 3 verification sweeps; exports non-zero counts while orphans are still being discovered during verification and reaches `0` when the ready marker is stamped. |
| `eshu_dp_relationship_reference_key_backfill_last_success_unixtime` | gauge | Unix second of the last successful elected relationship reference candidate key backfill pass; `time() - eshu_dp_relationship_reference_key_backfill_last_success_unixtime` is pass age. |
| `eshu_dp_fact_records_domain_family_backfill_passes_total` | counter | Online `fact_records.domain_family` DB-cursor backfill passes (#11944 Stage 2B PR2b) by closed `outcome`: `contended` (another replica holds advisory lock `(5318, 11944)`), `failed`, `incomplete`, or `ready`. |
| `eshu_dp_fact_records_domain_family_backfill_duration_seconds` | histogram | Election plus pass wall time of one `fact_records.domain_family` backfill pass by the same closed `outcome`. |
| `eshu_dp_fact_records_domain_family_backfill_ready` | gauge | One once `fact_records_domain_family_v1` is stamped after a clean full sweep (`0` NULL rows), zero otherwise; contended and failed passes preserve the last value. |
| `eshu_dp_fact_records_domain_family_backfill_rows_updated_total` | counter | Total committed `fact_records` rows whose NULL `domain_family` was populated by the online backfill worker. |
| `eshu_dp_fact_records_domain_family_backfill_last_success_unixtime` | gauge | Unix second of the last successful elected `fact_records.domain_family` backfill pass. |
| `eshu_dp_graph_id_anchor_unreachable_nodes` | gauge | Snapshot of graph nodes with an `id` that the labeled Neo4j entity-context anchor cannot reach, from the last successful id-anchor census pass. Zero is the invariant. A nonzero value means a writer produced an id-bearing node on a label with no uid or id uniqueness constraint, a uid-constrained node whose uid is null, or one whose uid differs from its id. The census is one read transaction, not a point in time, and a failed pass keeps the last good value. Sampled by one bounded `AllNodesScan` per pass, never by the scrape callback. Neo4j only. |
| `eshu_dp_graph_id_anchor_id_bearing_nodes` | gauge | Snapshot of graph nodes that carry an `id`, from the same successful census pass as `eshu_dp_graph_id_anchor_unreachable_nodes`. An empty graph also reads zero unreachable nodes, so read the pair: `eshu_dp_graph_id_anchor_unreachable_nodes == 0 and eshu_dp_graph_id_anchor_id_bearing_nodes > 0` is the healthy reading. A failed pass keeps the last good value. No labels. Neo4j only. |
| `eshu_dp_graph_id_anchor_census_last_success_unixtime` | gauge | Unix second of the last successful census pass; `time() - eshu_dp_graph_id_anchor_census_last_success_unixtime` is the age of the snapshot. Absent until the first pass succeeds. |
| `eshu_dp_graph_id_anchor_census_passes_total` | counter | Census passes by closed `outcome`: `ok` or `failed` (graph error or the `ESHU_ID_ANCHOR_CENSUS_TIMEOUT` deadline). |
| `eshu_dp_graph_id_anchor_census_duration_seconds` | histogram | Wall time of each census pass by the same outcome. The pass scanned 1,130,424 nodes in about 1.95 s on QA (image sha-57167b0, 2026-10-08). |

The reducer emits a structured elected-pass log with `ready`, `dirty_scopes_capped`, `cursor_updated_unixtime`, and `duration_seconds`; contention and failure have separate structured logs. A progress-sampling failure warns and leaves the progress gauges stale without failing the repair pass. Storage writes key=value process logs for each completed scope during the initial walk and dirty repair. These signals describe reducer repair progress; the API readiness reader remains the authority for a particular request. A missing pass gauge after startup or a growing pass age indicates the elected repair is not completing. Metric labels never contain scope IDs or package names.

## Persisted Search Index

| Metric | Type | Use |
| --- | --- | --- |
| `eshu_dp_search_index_mutations_total` | counter | Document and term upsert/retire volume for the persisted semantic search index. |
| `eshu_dp_search_index_errors_total` | counter | Search index write failures by bounded operation. |
| `eshu_dp_search_index_write_duration_seconds` | histogram | Persisted search index write duration split by bounded operation and result. |

Search index metrics use bounded labels such as `domain`, `kind`, `operation`,
and `result`. Scope IDs, generation IDs, document IDs, paths, terms, and
provider-native identifiers stay in spans, structured logs, or durable facts.

## Generation Retention

| Metric | Type | Use |
| --- | --- | --- |
| `eshu_dp_generation_retention_generations_pruned_total` | counter | Superseded and failed generations pruned by bounded retention cleanup. |
| `eshu_dp_generation_retention_generations_pruned_by_class_total` | counter | Generations pruned by closed retention `class` (`deactivated`, `vuln_intel`, `failed`, `general`, #11936). |
| `eshu_dp_generation_retention_supports_predrain_rows_total` / `eshu_dp_generation_retention_supports_predrain_batch_duration_seconds` | counter / histogram | Rows deleted from `supply_chain_impact_finding_supports` and per-batch duration in committed pre-Begin predrain batches (#11936). |
| `eshu_dp_generation_retention_rows_pruned_total` | counter | Rows pruned by bounded table/data-class label. Since #7420 the `relationship_reference_candidate_keys`, `package_manifest_consumption_keys` and `package_registry_identity_keys` values are the explicit key sidecar deletes' affected rows (whole-generation and chunk page), not the planning count. |
| `eshu_dp_generation_retention_failures_total` | counter | Cleanup failures by bounded reason: `store_error`, `key_index_unavailable` when a cycle is refused because a retention key index is missing or invalid, `search_index_orphan_sweep` when the #7427 search index orphan census or sweep fails (the pass itself still counts; log `failure_class=generation_retention_search_index_orphan_sweep_error`), `search_index_superseded_sweep` when the #8231 superseded sweep fails (same pass-keeps-counting posture; log `failure_class=generation_retention_search_index_superseded_sweep_error`), `search_index_partition_reindex` when automated per-leaf PK `REINDEX INDEX CONCURRENTLY` fails (#11944 Stage 2; log `failure_class=generation_retention_search_index_partition_reindex_error`), `search_index_partition_reindex_cleanup` when post-failure `_ccnew`/`_ccold` invalid-index cleanup fails on both primary and fallback connections (WARN log naming `partition`, `leaf`, and `cleanup_error`, `failure_class=generation_retention_search_index_partition_reindex_cleanup_error`), `relationship_orphan_sweep` when the #10823 relationship census or sweep fails (same posture; log `failure_class=generation_retention_relationship_sweep_error`), `container_image_support_sweep` when the #12152 container-image support census or sweep fails (same posture; log `failure_class=generation_retention_container_image_support_sweep_error`), `expired_report_error` when the #7585 expired-generations live-signal report read fails (log `failure_class=generation_retention_expired_report_error`), or `lease_lost` when partition lease renewal loses ownership or fails with a non-cancel error and cancels the in-flight pass (#10792; log `failure_class=generation_retention_lease_lost`). |
| `eshu_dp_generation_retention_skipped_total` | counter | Candidate generations skipped by bounded reason: `row_limit` (it fits alone but the batch was full: transient, a later pass retries it), `row_limit_own_rows` (the recount found its rows outside the changed-since ledger over `BatchRowLimit` after a clean pre-screen: a facts-grew race, the next cycle's pre-screen diverts it to a chunk), `row_limit_chunked` (an over-limit generation drained one bounded fact chunk this cycle: progress, the next cycle re-selects the remainder until it fits and prunes whole, #7981), `same_sha_newest` (a same-SHA duplicate batch kept its newest copy per identity this cycle: retained, pruned once older copies clear, #7981), `row_limit_ledger` (it exceeds the limit only because of its changed-since ledger rows: deferred to a batch of its own), `uncovered_writer` (an uncovered projection writer the reconcile probe still needs: never pruned at any age; reported oldest-first up to the `BatchGenerationLimit` batch limit, so the count is a floor when writers exceed the cap, #7472; the targeted re-lock also reports members that flip to uncovered after selection, #7903), `delta_base` (a delta-active scope's newest activated full generation or a delta in the chain after it; a newer full that is pending or failed is never the base: never pruned at any age, including past the hard ceiling; same oldest-first cap and floor semantics, #7802), `search_index_undrained` (the pass's search index pre-delete did not empty the generation's `eshu_search_index_terms` and `eshu_search_index_documents` rows: the row cap or deadline ran out, a batch yielded to a writer's row lock, or the pre-delete never read it; a later pass drains it, #7427), `advisory_lock_busy` (another pass or pre-delete batch holds the generation's advisory lock, class 7427; this pass leaves it, #7427), `lease_contended` (another reducer replica holds the single-owner `generation_retention` partition lease so this pass skipped without pruning; #10792). |
| `eshu_dp_generation_retention_over_limit_batches_total` | counter | Retention batches of one generation admitted over `BatchRowLimit` by its changed-since ledger rows. A rising rate means the limit is small for the links being written; the cycle log's `rows_over_batch_row_limit` gives the excess of one batch, and its `locked_scope_rows` the distinct scopes of the pruned batch (usually the pass's full lock set since #7334; members the under-lock refit skips stay held but uncounted). Since #10020 the packer counts post-drain rows, so a drainable generation whose facts plus ledger exceeded the limit pre-drain packs within the limit and reports 0 here; only ledger-alone overage on a lone batch reports (arb-10020-batch-predrain-packing). |
| `eshu_dp_generation_retention_duration_seconds` | histogram | Cleanup transaction duration: from the prune transaction's start to its commit. It excludes the #7427 search index pre-delete batches that run before the transaction opens; those report through the `predelete_search_index` and `sweep_search_index` phases and `eshu_dp_generation_retention_search_index_batches`. |
| `eshu_dp_generation_retention_batch_size` | histogram | Superseded generation count selected by one cleanup batch. |
| `eshu_dp_generation_retention_oldest_eligible_age_seconds` | histogram | Oldest selected superseded generation age in one batch. |
| `eshu_dp_generation_retention_phase_duration_seconds` | histogram | Cleanup transaction time by bounded `phase`: `key_index_check`, `select_candidates`, `count_rows` (the unlocked planning counts: pre-screen, progressive windows, re-checks), `locked_recount` (the recount under the targeted re-lock, split from planning counts so Gate 3 can evidence each bar separately, #10020), `record_events`, `delete_shared_projection_intents`, `prune_content_file_references`, `lock_infra_repositories`, `prune_content_entities`, `delete_infra_orphans`, `prune_content_files`, `delete_changed_since_ledger` (the changed-since ledger delete, #7127), `delete_fact_keys` (the explicit per-fact key sidecar deletes of relationship_reference_candidate_keys, package_manifest_consumption_keys and package_registry_identity_keys, one statement per candidate and table, #7420), `delete_scope_generations`, `commit`, and, before the transaction opens, `predelete_search_index` (the search index pre-delete's committed keyset batches), `sweep_search_index` (its from-start re-sweeps that confirm each table is empty), #7427, and `predrain_chunk` (the over-limit chunk pre-delete's committed batches, #10020; `prune_chunked_facts` is retired — no page drains under the scope lock anymore). After the pass, at most once per poll interval, `census_search_index_orphans` and `sweep_search_index_orphans` (the orphan census and sweep, #7427 PR2), `census_search_index_partition_sizes` (per-partition size census, #10874) and `reindex_search_index_partition` (automated online PK reindex, #11944 Stage 2) followed by `census_search_index_superseded` and `sweep_search_index_superseded` (the flagged superseded sweep listing and batches, #8231; the listing phase records every enabled run, the sweep phase only when batches ran), then `census_relationship_orphans` and `sweep_relationship_orphans` (the relationship census, which runs whenever retention runs, and its flagged sweep batches, #10823; [Generation Retention Relationships](generation-retention-relationships.md)), then `census_container_image_supports` and `sweep_container_image_supports` (the container-image support-set census, which runs whenever retention runs, and its flagged bounded sweep batches, #12152). Every pass times its targeted re-lock of the selected set under `select_candidates` (#7334). The pre-deletes' batch counts: [Generation Retention Search Index Pre-Delete](generation-retention-search-index.md), `eshu_dp_generation_retention_chunk_predelete_batches`, and the cycle log's `chunk_predelete_batches`. |
| `eshu_dp_generation_retention_scope_lock_hold_seconds` | histogram | How long one cleanup transaction held its re-locked `ingestion_scopes` rows, from the targeted re-lock of the selected set to the commit. The selection, pre-screen and planning counts run unlocked (#7334). A fact insert into one of those scopes waits up to this long. |
| `eshu_dp_generation_retention_expired_blocked_total` / `eshu_dp_generation_retention_expired_report_duration_seconds` | counter / histogram | #7585 expired-generations live-signal report: blocked generations by closed `reason` (`active_current`, `live_work`, `retrying`, `dependency_pin` reserved), plus one duration sample per successful report read (no labels). Only expired-but-blocked rows count; eligible and scoped-out (#7472, #7802) rows emit nothing. Span events and logs carry the scope/generation identifiers, never metric labels. |
| `eshu_dp_changed_since_ack_journal_total` | counter | Committed projector Acks with `ESHU_CHANGED_SINCE_LINK_ENABLED` on (#7127 PR-3b, dark; ingester and bootstrap-index) by `outcome`: `journaled` (the Ack wrote its `source = ack` activation row), `exists` (the generation already had a row), `gate_skipped` (a journal pass held its try-only key, so the Ack wrote nothing and did not wait; the next sweeper journals the generation, and an INFO log names `scope_id` and `generation_id`; the log is sampled: the first skip in the process, then at most one a minute, each with `gate_skipped_since_last_log` (the skips not logged since the last line); the counter counts every skip). A steady `gate_skipped` share means Acks often land during journal passes; it costs no accuracy, only an `ack` row. |
| `eshu_dp_changed_since_links_total` | counter | Changed-since link attempts (#7127, dark) by `link_kind` (root, incremental, none) and `outcome` (linked, break, failed, poisoned, canceled; `canceled` is a link cut short by reducer shutdown, not counted as a failure). A rebase over a pruned prior is `root`/`linked`. |
| `eshu_dp_changed_since_link_retries_total` | counter | Non-counting changed-since link misses by `reason` (cursor_locked, generation_locked, generation_lock_timeout, slot_busy, journal_busy; generation_locked covers the activating generation and the link's prior; generation_lock_timeout is a generation lock that waited 250 ms in PostgreSQL's update-chain walk or on a table lock and gave up, from a link or a journal pass; journal_busy is a journal pass that skipped because a projector Ack held the journal key shared or another replica's pass held it); nothing written, the cursor did not move. A journal_busy rate equal to the cycle rate on every replica means the pass is starved: Acks still journal themselves, but the backfill and sweeper wait, and the backlog gauge does not count the scopes waiting on them. A steady generation_lock_timeout rate means a transaction holds generation rows for long: check `pg_stat_activity` and `pg_blocking_pids` (usually a retention batch, or a migration). |
| `eshu_dp_changed_since_link_failures_total` | counter | Counting changed-since link failures by `failure_class` (statement_timeout, connection_lost, sql_error, internal); each is recorded on the scope cursor with backoff. |
| `eshu_dp_changed_since_chain_breaks_total` | counter | Chain breaks by `reason`. pruned_before_link, delta_without_root, prior_mismatch, overlay_unproven and link_poisoned advance the activation without a link and keep the state. prior_pruned is a rebase (#7127 PR-3e): the state's generation was pruned, so the state moved by the same diff and a root link was recorded. |
| `eshu_dp_changed_since_link_retrying_scopes` | gauge | Scopes with a counted failure pending on their head activation, computed in SQL (fleet-wide). |
| `eshu_dp_changed_since_link_poisoned_scopes` | gauge | Scopes carrying the link_poisoned marker until their next full link, computed in SQL. |
| `eshu_dp_changed_since_link_duration_seconds` | histogram | Committed root or incremental link duration by `link_kind`. |
| `eshu_dp_changed_since_link_delta_rows` | histogram | Link delta rows one link wrote, by `link_kind`. |
| `eshu_dp_changed_since_link_keys` | histogram | Effective keys of the generation a link reached, by `link_kind`. |
| `eshu_dp_changed_since_link_backlog` | gauge | Activation rows above their scope cursor. |
| `eshu_dp_changed_since_link_lag_seconds` | gauge | Age of the oldest activation above its scope cursor. |
| `eshu_dp_changed_since_state_bytes` | gauge | Total size of `changed_since_key_state`. |
| `eshu_dp_changed_since_state_rows` | gauge | Planner row estimate of `changed_since_key_state`. |
| `eshu_dp_changed_since_deltas_bytes` | gauge | Total size of `changed_since_link_deltas`. Generation retention bounds it; a value that only grows means retention is not pruning the ledger. |
| `eshu_dp_changed_since_deltas_rows` | gauge | Planner row estimate of `changed_since_link_deltas`. |
| `eshu_dp_changed_since_ledger_orphans` | gauge | Orphan probe by `kind`: `link` (a link naming a pruned generation or prior), `activation` (an activation of a pruned generation), `bucket_group` (bucket counts with no link). Sampled at most once a minute. Zero while every ledger writer locks the generations it names (#7127 PR-3e); non-zero only briefly for a deleted scope, so a value that persists is a writer defect. |
A cleanup cycle checks that `fact_records_content_entity_key_idx`,
`fact_records_file_key_idx` (migrations 146, 147) and the three key sidecar
`*_partition_idx` indexes (058, 182, 183; #7420) are valid before it locks
anything; without them each probe or key delete scans its table under the scope
locks. When any is missing, invalid (a failed concurrent build), or a different
shape, the cycle is refused: `eshu_dp_generation_retention_failures_total{reason="key_index_unavailable"}`
increments and the reducer logs `failure_class=generation_retention_key_index_unavailable`
with the index name. Rebuild the index (a restart reruns the migration, which
drops an invalid index first) and the next poll proceeds.

Retention metrics intentionally do not label raw scope IDs, generation IDs,
repository paths, source names, or provider identifiers. Use the retention event
table's safe hashes and structured logs for authorized drilldown.

Each `generation_retention_events` row carries `row_counts`, the rows its
generation's pruning removes by table. A content row shared by several
generations in one batch is counted once, on the newest of them. For the
content tables (`content_entities`, `content_files`, `content_file_references`),
the generation-owned tables that carry an event count, and the changed-since
ledger tables (`changed_since_links`, `changed_since_link_deltas`,
`changed_since_link_bucket_counts`, `changed_since_activations`; a link naming
two pruned generations is counted on the newer), a batch's event
counts sum to the rows that `eshu_dp_generation_retention_rows_pruned_total`
adds for that table, in the absence of concurrent writes between the count and
the deletes. The search index tables (`eshu_search_index_terms`, `eshu_search_index_documents`) follow the same rule for pruned generations: each pruned generation's event adds the rows its #7427 pre-delete removed before the transaction. Rows pre-deleted for a generation the pass then did not prune (undrained, lock busy, or dropped at the re-lock) appear only on the counter, because that generation gets no event until a later pass prunes it, and that event counts only what remains. Rows committed by pre-delete batches of a pass that then fails are not on the counter (the runner records no result for a failed pass); the per-generation `generation retention search index pre-delete completed` log line still reports them. `scope_generations` has no event count (every other pruned
table, including `shared_projection_unroutable_intents` since #7784, is
counted). A chunk-drained generation reports the final remainder in its
event row; prior chunks appear in the counters only. The `infra_resource_entities` delete also removes mirror rows
that were already orphaned before the batch, so the counter can exceed the event
sum for that table.

## Status Summary Writer

The reducer's periodic writer of the `status_summary_snapshots` read model
(#7009), on only when `ESHU_STATUS_SUMMARY_WRITER_ENABLED=true`. One pass
writes three rows, each in its own transaction under one advisory lock:
`active_work_summary`, `terraform_state`, `coordinator_snapshot` (#8828).
`passes_total`, `pass_duration_seconds` and `writer_up` carry `model_key`
(`active_work_summary`, `terraform_state`, or `coordinator_snapshot`); `overrun_total` carries the first
model's key only.

| Metric | Type | Use |
| --- | --- | --- |
| `eshu_dp_status_summary_writer_passes_total` | counter | Writer passes by `model_key` and `outcome`, one sample per model transaction (a companion that was not attempted because the first model skipped on the lock or the missing table counts with that outcome): `ok` (row advanced), `skipped_lock` (another replica held the advisory lock this tick; expected on every replica but one), `skipped_missing_table` (migration 161 not applied yet), `rejected_guard` (a stored row was as new or newer; nothing changed), `error` (rolled back; the next tick retries). |
| `eshu_dp_status_summary_writer_pass_duration_seconds` | histogram | Duration of one model's own writer transaction (Begin to Commit or Rollback), by `model_key` and `outcome`. The `ok` samples are the cost each model adds to the primary every interval; a rise on `model_key="terraform_state"` and not on the active-work model points at `fact_records`; a rise on `model_key="coordinator_snapshot"` points at `workflow_work_items` growth (a table with retention off, or retention that is not pruning). |
| `eshu_dp_status_summary_writer_overrun_total` | counter | Passes longer than `ESHU_STATUS_SUMMARY_WRITER_INTERVAL`. The next pass then starts on the following interval boundary, so a steady rise means the stored row ages past one interval. |
| `eshu_dp_status_summary_writer_up` | gauge | 1 while this reducer's writer loop runs, 0 after it stops. Absent when the writer is disabled. |

## Status Summary Reader

The status snapshot's read of the stored `status_summary_snapshots` row (#7009),
on only when `ESHU_STATUS_SUMMARY_READ_ENABLED=true`. Emitted by every process
that builds a status store with instruments: the API, the MCP server, and the
hosted runtimes. With the flag off, each read counts once as `source=live`,
`reason=flag_off`.

| Metric | Type | Use |
| --- | --- | --- |
| `eshu_dp_status_summary_read_total` | counter | Status snapshot reads of a stored summary by `model_key` (`active_work_summary`, `terraform_state`, `coordinator_snapshot`), `source` (`model`: the stored row was served; `live`: the reader is off; `live_fallback`: the live statement answered because the row could not be served) and `reason` (`fresh`, `flag_off`, `missing`, `not_installed`, `version`, `row_count`, `stale`, `decode`). A steady `live_fallback` share means the writer is down, slow, or on another statement version; `stale` points at a slow or stopped writer, `version` at a rolling upgrade. |
| `eshu_dp_status_summary_read_age_seconds` | histogram | Age of the stored row, from the database clock, at each read that served it (`source=model` only). Compare its upper buckets with `ESHU_STATUS_SUMMARY_STALE_AFTER` (default `33s`): a p95 near the limit predicts fallbacks. |
| `eshu_dp_status_summary_scrape_total` | counter | Runtime `/metrics` scrapes of the active-work summary and the coordinator snapshot by `model_key` (`active_work_summary`, `coordinator_snapshot`), `source` (`model`: a fresh stored row; `last_row`: the newest row this process can decode, now stale, including a stale row found at startup; `zero`: the empty summary because the process can decode no row) and `reason` (`fresh`, `missing`, `not_installed`, `version`, `row_count`, `stale`, `decode`). A scrape never runs the live statement, so `last_row` or `zero` is the whole signal that the writer is down, slow, or on another version; the per-scrape gauges `eshu_runtime_status_summary_stale` and `eshu_runtime_status_summary_age_seconds` carry the same state. Emitted only while the reader is on. |

On the runtime `/metrics` scrape the same span attributes carry `source` `model`, `last_row`, or `zero`, and a scrape that serves a row other than a fresh one logs
`status summary row not served fresh on the metrics scrape; serving the newest decodable row or the zero summary` at Warn, at most once a minute per reason per process, with
`model_key`, `source`, `reason`, `age_seconds`, and `failure_class=status_summary_scrape_stale`.

The `postgres.status_snapshot` span carries `status.active_work.source`,
`status.active_work.as_of_age_seconds`, `status.active_work.as_of_age_signed_seconds`
(the age before the clamp at zero), and, on a fallback,
`status.active_work.fallback_reason`; the Terraform-state model sets the same
four attributes under `status.terraform_state.`, and the coordinator model under `status.coordinator.`. A fallback logs
`status summary row not served; running the live statement` at Warn,
at most once a minute per model and reason per process, with `model_key`, `source`,
`reason`, `age_seconds`, and `failure_class=status_summary_fallback`.

## Infra Read Model Reconcile

| Metric | Type | Use |
| --- | --- | --- |
| `eshu_dp_infra_inventory_reconcile_total` | counter | Repositories the reducer's infra read model reconcile checked, by `outcome`: `match`, `suspect` (differed once; re-checked next cycle), `repaired` (differed on two checks one interval apart, then re-derived), `fenced` (re-derived because a binary that does not derive, or manual SQL, wrote its content rows; unscoped reads stay on the graph while any repository waits for this), `error` (a repository check, or a whole cycle, failed). |
| `eshu_dp_infra_inventory_reconcile_duration_seconds` | histogram | Wall time of one reconcile cycle, failed cycles included (at most `ESHU_INFRA_INVENTORY_RECONCILE_REPO_BUDGET` repositories). |
| `eshu_dp_infra_inventory_dirty_repos` | gauge | Repositories carrying a rolling-upgrade fence mark (#6793), sampled at the start of each reducer reconcile cycle whether or not the backfill marker exists. Unscoped infra aggregate reads stay on the graph while it is above zero. |
| `eshu_dp_infra_inventory_dirty_oldest_age_seconds` | gauge | Age of the oldest fence mark at each reconcile cycle; 0 with none. A value that keeps growing means nothing is repairing marks (reconcile disabled, or the reducer is still an older release). |

Repository ids appear only in the `infra_inventory.reconcile.drift` and
`infra_inventory.reconcile.failed` logs, never as metric labels.

## Current-State Read Models

- Work item, Vault inventory, and GCP IAM binding read models (#12262): `eshu_dp_current_state_read_model_rows_total` (`table` = `work_items_current` \| `vault_inventory_current` \| `gcp_iam_bindings_current`, `outcome` = `projected` \| `stale_skipped` \| `deleted` \| `pruned` \| `quarantined` \| `superseded` \| `skipped` \| `principal_filtered`) counts current-state row outcomes per scope generation. `superseded` counts every row of a write whose generation was no longer active. `pruned` moves only for `vault_inventory_current` and `gcp_iam_bindings_current`, and only for a complete snapshot: no coverage or collection warning and no quarantined fact (for GCP IAM, also no skipped observation). `skipped` and `principal_filtered` move only for `gcp_iam_bindings_current`: `skipped` counts IAM observations with a blank identity or no fingerprinted member, and `principal_filtered` counts dropped personal `user:` or `group:` principals. `work_items_current` never prunes, because the Jira collector is incremental. Each completion log carries `fence_rejection_reason` (`superseded_generation` \| `stale_fence` \| `none`) and logs at WARN on `stale_fence`.

## Generation Liveness

| Metric | Type | Use |
| --- | --- | --- |
| `eshu_dp_active_generations` | observable gauge | Current active scope generation count by closed activation-age bucket `age_bucket` (`fresh`, `aging`, `draining`, `stuck`). |
| `eshu_dp_generation_liveness_recovered_total` | counter | Wedged active generations re-driven through projector re-enqueue by the liveness sweep. |
| `eshu_dp_generation_liveness_superseded_total` | counter | Orphaned older active generations superseded by the liveness sweep. |
| `eshu_dp_generation_liveness_failures_total` | counter | Generation liveness recovery sweep failures by bounded reason. |

The `eshu_dp_active_generations{age_bucket="stuck"}` series is the operator alarm
signal: a non-zero `stuck` count means generations are activating but not
completing, and none of their actionable outstanding shared intents sits in a
`projection_domain` queue that completed any intent inside
`ESHU_GENERATION_LIVENESS_PROGRESS_WINDOW`. The `draining` bucket counts the
same blocked generations while their domain queues are still moving; the sweep
leaves them alone and spends no recovery budget. A generation whose domain queue
never goes quiet stays `draining`; recover it by hand with
`POST /api/v0/admin/recover-generations` if it is genuinely wedged.
`ESHU_GENERATION_LIVENESS_PROGRESS_WINDOW` defaults to `10m` and is raised to
the sweep poll interval when set lower.

Each re-drive logs `generation liveness re-drove wedged generation` at Info
with `scope_id`, `generation_id`, `liveness_recovery_attempts`,
`reason="no_intent_progress_within_window"`, and `progress_window`. Skipped
(`draining`) generations are not logged individually; the gauge bucket is
their signal. Read it against the recovered and superseded counters to
separate self-healing from a backlog the sweep cannot clear; a rising
`eshu_dp_generation_liveness_failures_total` means the sweep itself is failing,
and the bounded failure reason lives in reducer logs.

## Activation Obligations

The activation obligation consumer (#7584,
`go/internal/reducer/maintenance/obligation/runner.go`) settles the
exact-generation obligations `ProjectorQueue.Ack` writes. No scope or generation
id is ever a label; the per-obligation log line carries them.

| Metric | Type | Use |
| --- | --- | --- |
| `eshu_dp_activation_obligations` | gauge | Obligation rows by `status` (`pending`, `leased`, `completed`, `obsolete`, `inapplicable`), sampled once per consumer cycle. |
| `eshu_dp_activation_obligation_oldest_open_age_seconds` | gauge | Age of the oldest pending or leased obligation, sampled once per cycle. |
| `eshu_dp_activation_obligation_claim_age_seconds` | histogram | Obligation age when a consumer claimed it. |
| `eshu_dp_activation_obligation_finalize_total` | counter | Finalize attempts by `outcome` (`completed`, `phase_not_ready`, `work_pending`, `obsolete`, `inapplicable`, `not_owner`, `missing`, `lease_lost`, `error`). |
| `eshu_dp_activation_obligation_woken_total` | counter | `deployment_mapping` rows made visible by committed Finalize wakes. Since #11104 the phase publish usually wakes these rows first, so a low value is expected; those wakes count on `eshu_dp_reducer_waiting_wake_total{wake_site="phase_exact_in_tx"\|"phase_exact_post_commit"}`. |
| `eshu_dp_activation_obligation_maintenance_duration_seconds` | histogram | Maintenance callback duration by `outcome` (`success`, `error`); its count is the callback count. |
| `eshu_dp_activation_obligation_catch_up_inserted_total` | counter | Obligations owed by catch-up to already-active generations missing their phase. |
| `eshu_dp_activation_obligation_pruned_total` | counter | Finished obligations deleted by the bounded prune. |
| `eshu_dp_activation_obligation_failures_total` | counter | Consumer step failures by `reason` (`claim`, `finalize`, `finalize_lock_timeout`, `maintenance`, `maintenance_timeout`, `closure_too_deep`, `catch_up`, `prune`, `stats`). `closure_too_deep` is a held refusal, logged at Info, not an error. |

Alert on `eshu_dp_activation_obligation_oldest_open_age_seconds` above one
consumer lease (default 2 minutes). Since #11942 Stage 2B Option 2A, targeted
maintenance runs under catalog churn on the current catalog and writes memos
only for contributing affected partitions, leaving stale untouched memos for the
sharded backstop (`go/internal/reducer/maintenance/backstop`). Only
`closure_too_deep` holds at lease cadence until the sharded backstop converges
affected partitions. Past that bound, consumers or backstop workers are not
reaching the scope. `inapplicable` rows are expected for cloud and cluster scopes (no
repository fact) and for a repository whose repo_id another scope owns; they
are terminal and never reclaimed.

A rising `oldest_open_age_seconds` with a flat `finalize_total{outcome="completed"}`
means obligations are owed but not settling: read
`finalize_total{outcome="phase_not_ready"}` (the callback ran but the phase is
still absent) against `failures_total{reason="maintenance"}` (the callback
failed). `failures_total{reason="finalize_lock_timeout"}` (logged at Warn)
counts a Finalize that waited past its 1 s lock timeout behind a long
ingestion commit or Ack holding the same scope row: expected contention,
nothing is written, and the next claimer settles the obligation after its
lease. `reason="finalize"` (logged at Error) is every other Finalize failure.
`work_pending` counts obligations held open while a handler for the
generation is still claimed or running, or while more than one wake batch (32
rows) waits. A work_pending Finalize shortens the obligation's lease to 5 s
(half the default poll interval), so the next poll tick reclaims it instead of
waiting out the claim lease (#12581). Each finalize logs
`activation obligation finalized` at Info with `scope_id`, `generation_id`,
`outcome`, `woken` and `claim_token`, plus `retry_after_seconds` on a
work_pending requeue; failures log
`activation obligation step failed` with
`failure_class=activation_obligation_<reason>`.

## Graph Orphan Sweep

| Metric | Type | Use |
| --- | --- | --- |
| `eshu_dp_graph_orphan_nodes` | observable gauge | Current zero-relationship node count by closed `node_label`, served from a background snapshot (up to `ESHU_GRAPH_GAUGE_REFRESH_INTERVAL` old). |
| `eshu_dp_gauge_snapshot_refreshes_total` | counter | Background graph-gauge snapshot refreshes by `gauge` and `outcome` (`success`, `error`, `timeout`). |
| `eshu_dp_gauge_snapshot_refresh_duration_seconds` | histogram | Duration of each background snapshot refresh by `gauge` and `outcome`. |
| `eshu_dp_gauge_snapshot_age_seconds` | observable gauge | Age of the snapshot each graph-backed gauge is serving; absent until the first successful refresh. |

The graph orphan sweep counts only the closed label set used by the reducer
cleanup path: `Repository`, `Platform`, and `EvidenceArtifact`. Counts are
capped by `ESHU_GRAPH_ORPHAN_SWEEP_COUNT_LIMIT` per label, so the gauge is a
dashboard signal, not an exact audit record. Sweep cycle logs carry per-label
counts, marks, deletes, duration, and `failure_class=graph_orphan_sweep_error`
without repository paths, resource identifiers, or generation ids.

## Shared Follow-Up And Acceptance

| Metric | Type | Use |
| --- | --- | --- |
| `eshu_dp_shared_projection_cycles_total` | counter | Shared projection partition cycles by domain and partition key. |
| `eshu_dp_shared_projection_intent_wait_seconds` | histogram | Maximum selected intent age for a partition cycle. |
| `eshu_dp_shared_projection_processing_seconds` | histogram | Graph-write and completion duration after partition selection. |
| `eshu_dp_shared_projection_step_seconds` | histogram | Shared projection substeps such as selection, load, retract, write, replay, and mark-completed. |
| `eshu_dp_shared_projection_stale_intents_total` | counter | Stale shared projection intents drained during processing, by `domain`, `runner`, and a closed `reason`: `acceptance_mismatch` (the intent's generation differs from the accepted generation for its acceptance key), `generation_superseded` (the intent was blocked on a prerequisite phase row and its scope generation is superseded, so the row will never publish), or `covered_by_full_successor` (the intent's superseded generation is covered by a newer emitted full generation, so replaying it would be a wasted retract/write cycle), or `acceptance_absent_generation_gone` (the intent has no acceptance row and its scope generation row is gone, so it can never become authoritative; #7853). A steady `generation_superseded` rate is orphan cleanup, not a stall; a steady `covered_by_full_successor` rate is skipped replays draining a superseded backlog, not a stall; a steady `acceptance_absent_generation_gone` rate is generation-gone orphan cleanup, not a stall. Intents with no acceptance row whose generation still exists (torn writes) are never drained; they log one WARN per cycle, `shared projection intents have no acceptance row but their scope generation still exists`, with `torn_write_count`. The shared projection log line `shared projection skipped intents until their prerequisite graph phase is committed` and its `blocked_intent_wait_seconds` cover only intents on generations that are not superseded, so a large wait there is a real prerequisite-phase stall. |
| `eshu_dp_shared_projection_partition_heartbeat_missed_total` | counter | Shared projection partition lease heartbeat failures by domain. A non-zero rate means a slow partition cycle's lease may be reclaimed by another worker while the original holder is still processing. |
| `eshu_dp_shared_projection_lane_blocked_total` | counter | Cycles a lane-wide gate held shut before lease claim (#7133). For `code_calls` the count is per-cycle (#10871: one shared gate answer per cycle, not one per partition); `repo_dependency` counts per quiescence-blocked cycle. Labels: `domain` (`code_calls`, `repo_dependency`) and `reason` (`canonical_code_quiescence`, `reducer_graph_work_active`). A steady rate while that domain's pending intents stay flat is a wedged lane; the `code call projection lane blocked` warning names the blocking scope ids. |
| `eshu_dp_shared_projection_lane_blocking_scopes` | gauge | Scopes last seen holding the lane-wide gate, by `domain` and `reason`. The code-call runner samples it when a blocked episode starts and at most once a minute after that, and sets that reason's series to zero on release or when the lane switches to a different blocked reason; the `code call projection lane released` line records either close with the closed `blocked_reason` and `blocked_seconds`. |
| `eshu_dp_shared_acceptance_lookup_duration_seconds` | histogram | Shared acceptance lookup latency. |
| `eshu_dp_shared_acceptance_lookup_errors_total` | counter | Shared acceptance lookup failures. |
| `eshu_dp_shared_acceptance_upsert_duration_seconds` | histogram | Shared acceptance write latency. |
| `eshu_dp_shared_acceptance_upserts_total` | counter | Shared acceptance write volume. |
| `eshu_dp_shared_acceptance_stale_writes_total` | counter | Shared acceptance writes skipped because the stored row already carries a newer generation (ordered by `(generation_ingested_at, generation_id)`), by `domain` (`unknown` if a key maps to no intent). Non-zero means late or out-of-order acceptance writers; each skip kept the newer generation. |
| `eshu_dp_shared_acceptance_rows` | observable gauge | Durable shared acceptance row count. |
| `eshu_dp_shared_edge_write_groups_total` | counter | Shared edge write group volume (labels: bounded `domain`, `execution_mode` — `group`, `artifact-sequential`). |
| `eshu_dp_shared_edge_write_group_duration_seconds` | histogram | Shared edge write group latency (labels: bounded `domain`, `execution_mode`). |
| `eshu_dp_shared_edge_write_group_statement_count` | histogram | Statements per shared edge write group (labels: bounded `domain`, `execution_mode`). |
| `eshu_dp_shared_edge_target_miss_total` | counter | Shared edge write batches deferred on an absent graph target (label: bounded `domain`). |
| `eshu_dp_shared_edge_runs_on_retract_omissions_total` | counter | Impossible `RUNS_ON` retract roles omitted by bounded `domain` and `reason`; use the structured omission log for source and repository context. |
| `eshu_dp_code_call_edge_batches_total` | counter | Isolated code-call edge batch volume; per-visit verified row counts ride `eshu_dp_code_call_edge_submitted_rows_total` (rows attempted, by `domain`) and `eshu_dp_code_call_edge_matched_rows_total` (rows whose `MATCH` bound and whose `MERGE` committed, by `domain`) (#10938 — a shortfall on an enforced relationship parks the visit and counts on `eshu_dp_shared_edge_target_miss_total`). |
| `eshu_dp_code_call_edge_batch_duration_seconds` | histogram | Isolated code-call edge batch latency. |
| `eshu_dp_shared_projection_partition_visits_total` | counter | Shared-projection partition visits by `domain` and closed `outcome` (`visited`, `backoff_skipped`, `lease_held`, `error`) (#7724). Every cell records one outcome per cycle, and every outcome except `backoff_skipped` is one lease claim attempt: this is the idle-claim signal. |
| `eshu_dp_shared_projection_partition_backoff_seconds` | gauge | Current per-partition backoff delay by `domain` and `partition_id` (#7724; bounded 11×8 grid). Zero means full cadence; `T_max` (default 30s) means pinned. |
| `eshu_dp_shared_projection_cycle_backoff_seconds` | gauge | Current global shared-projection cycle backoff interval, sampled every cycle (0 on productive ones: immediate re-poll, no wait) (#7724). |
| `eshu_dp_shared_projection_partitions_at_max_backoff` | gauge | Partitions pinned at `T_max` backoff, sampled every cycle (#7724). |
| `eshu_dp_shared_projection_prefetch_keys_total` | counter | Distinct prefetch keys submitted to the store by `domain` and closed `kind` (`acceptance`, `readiness`); readiness counts only queried keys (#7724). |
| `eshu_dp_shared_projection_prefetch_queries_total` | counter | Prefetch SQL queries issued by `domain` and `kind`; batched prefetches issue at most ceil(keys/1000) (#7724). |
| `eshu_dp_shared_projection_prefetch_rows_total` | counter | Prefetch rows returned (found keys) by `domain` and `kind` (#7724). |
| `eshu_dp_shared_projection_prefetch_cache_hits_total` | counter | Readiness answers served from the cross-round cache by `domain` and `kind`; acceptance never records hits (#7724). |
| `eshu_dp_shared_projection_prefetch_seconds` | histogram | Prefetch store time by `domain` and `kind` (#7724). |
| `eshu_dp_shared_projection_selection_rounds_total` | counter | Selection widen rounds run by `domain` (#7724). |

These metrics are domain-scoped. Use traces and logs when you need repository
or generation context. Backing-off cycles also log one `shared projection
cycle backoff summary` line, and `Runner.BackoffState()` exposes the
per-partition debug API; `blocked_intent_wait_seconds` stays the
prerequisite-phase stall signal, distinct from backoff.

## Storage And Graph Writes

| Metric | Type | Use |
| --- | --- | --- |
| `eshu_dp_postgres_query_duration_seconds` | histogram | Buckets 0.001 s to 300 s (the 5, 10, 30, 60, 120, and 300 s buckets, #9422, give the owned-package planner read a finite bucket). Postgres query and exec latency from the instrumented wrapper, measured until `QueryContext` or `ExecContext` returns (not until the rows are read). Labeled by `operation` (`read` or `write`) and `store`, a fixed name per wired store (never a query string). `store="status_snapshot"` covers the API status snapshot reads behind the status, collector, readiness, index, and ingester routes (#6794); each read also emits a `postgres.query` span, and a caller-labeled read adds a bounded `db.query.summary` span attribute naming the read. The reducer's `aws_cloud_runtime_drift` evidence loader labels its two reads `aws_runtime_drift_resources` and `aws_runtime_drift_active_state_by_arn` (#7666). |
| `eshu_dp_status_snapshot_read_duration_seconds` | histogram | Duration of each status snapshot read (`StatusStore.ReadStatusSnapshotFiltered`), one sample per read measured until the reader returns (rows scanned and decoded), labeled by `read` (closed set: `scope_counts`, `generation_counts`, `generation_transitions`, `active_work_summary`, `producer_activity`, `collector_generation_dead_letters`, `coordinator`, `registry_collectors`, `aws_cloud_scans`, `aws_freshness`, `infra_inventory`, `vulnerability_sources`, `collector_fact_evidence`, `terraform_state`, `semantic_extraction`, plus `active_work_summary_model`, `terraform_state_model`, and `coordinator_model` for the stored summary row reads when `ESHU_STATUS_SUMMARY_READ_ENABLED` is on) and `outcome` (`success`, or `error` for any query, iteration, scan, or decode failure). Emitted by every process whose status store carries instruments, including the hosted runtimes and the API and MCP servers. Replaced `eshu_dp_status_stage_counts_cache_total`, retired with the stage-counts cache in #6794. |
| `eshu_dp_neo4j_query_duration_seconds` | histogram | Neo4j/NornicDB Bolt query latency. Logical reads use `operation="read"` and bounded `outcome` values: `success`, `slow`, `recovered`, `deadline`, `caller_deadline`, `unavailable`, `canceled`, or `error`. |
| `eshu_dp_iac_resource_list_duration_seconds` | histogram | Bounded IaC resource list (`GET /api/v0/iac/resources`) handler latency, labeled by `iac.kind`. |
| `eshu_dp_iac_resource_list_errors_total` | counter | Bounded IaC resource list handler errors, labeled by `iac.kind` and `reason`. |
| `eshu_dp_neo4j_deadlock_retries_total` | counter | Legacy graph-write retry counter labeled by bounded `write_phase` and `reason` (`connectivity_error`, `transient_error`, `write_conflict`, `commit_unique_conflict`, or `neo4j_parser_interval_race`) for deadlocks, lock timeouts, driver connectivity failures, retryable NornicDB commit conflicts, and the false `Variable not defined` SyntaxError from a data race in the Neo4j query parser (#8190). Repository, node, statement, and raw error values stay out of labels. |
| `eshu_dp_neo4j_batch_size` | histogram | Grouped graph write batch size. |
| `eshu_dp_neo4j_batches_executed_total` | counter | Grouped graph write batch execution volume. |
| `eshu_dp_canonical_writes_total` | counter | Canonical graph write batch volume. |
| `eshu_dp_canonical_write_duration_seconds` | histogram | Canonical graph/content write latency. |
| `eshu_dp_canonical_atomic_writes_total` | counter | Atomic canonical write attempts. |
| `eshu_dp_canonical_atomic_fallbacks_total` | counter | Atomic write fallbacks. |
| `eshu_dp_canonical_repository_retirements_total` | counter | Different-id `Repository` nodes the canonical writer retired because they still held the path it was re-projecting (`repository_cleanup` phase, the only statement allowed to delete a `Repository`; #7324). Labeled by `outcome`: `clean` (the backend deleted no relationships with it) or `dropped_relationships` (it deleted at least one). Counted from the backend's own write summary at most once per committed retirement. The last reported attempt wins, so a driver or executor retry does not double-count. If the retirement committed but the driver still returned an error, the retry's cleanup matches nothing, so that retirement is not counted. A projection whose retirement matched nothing (every steady-state retry) records nothing, and first-generation and delta projections never run it. The relationship count covers BOTH directions, including the retired node's own `REPO_CONTAINS`/`CONTAINS` edges (a live Neo4j retirement deleted 20: 11 incoming reducer edges plus 9 projector edges), so `dropped_relationships` does not by itself mean an incoming edge was lost. Splitting by direction and type needs a graph read and is a follow-up. Each increment pairs with a `canonical repository retired` log (WARN when relationships were deleted, INFO when clean) carrying `scope_id`, `generation_id`, `repo_id` (the repository being projected), `path`, `nodes_deleted`, `relationships_deleted`, `deletes_counted` and `outcome`. When the executor reported no write summary, whether anything was retired is unknown: the writer logs `canonical repository retirement not counted: executor reported no write summary` at DEBUG with `deletes_counted=false`, never the retired line, and moves no counter. The production projector, ingester and bootstrap Bolt executors always report one. A steady-state projection logs nothing at INFO or WARN. On NornicDB, whose Bolt summary counters are measured as unreliable, a real retirement can report zero deletes and so record nothing here. Any non-zero `dropped_relationships` rate means reducer edges other scopes wrote into the retired node are gone and nothing re-arms them. Trace the `path` to the repository re-key (see #7324). |
| `eshu_dp_canonical_repository_stubs_created_total` | counter | `Repository` nodes a shared-edge writer MERGE-created by id because no node held that id (#7446). The `repo_dependency` upserts (`DEPENDS_ON` and the typed repository relationships) and the `submodule_pin` `PINS_SUBMODULE` upsert keep MERGE-by-id on the target, so a write naming an id the path-conflict retirement removed re-creates a path-less stub (`path` null; a `repo_dependency` stub carries that writer's `evidence_source`, a `submodule_pin` stub has none). Labeled by `writer`: `repo_dependency` or `submodule_pin`. The value is the backend's own `NodesCreated` for those statements, counted once per committed execution unit (an atomic group or one auto-commit statement): a driver or executor retry re-reports every statement, and only the last attempt's entries count. A write whose targets all exist records nothing. If a stub committed but the driver still returned an error, the retry's MERGE matches the node that already exists and reports zero created, so that stub is not counted and not logged: a missing count can mean a retried commit, not a missing stub. Each non-zero statement pairs with a `canonical repository stub created` INFO log carrying `writer`, `evidence_source`, `nodes_created`, `batch_rows` and, for a one-row statement, `source_repo_id`, `target_repo_id`, `generation_id` with `attributed=true` (the created node is the target or, for the by-id source MERGE, the source, so the pair names the candidates); a multi-row statement lists up to 10 `source->target@generation` `candidates` with `attributed=false`, because the backend counts per statement, not per row. When the executor reported no write summary the writer logs `canonical repository stubs not counted: executor reported no write summary` at DEBUG with `stubs_counted=false` and moves no counter. The reducer's Bolt runner reports `NodesCreated` on Neo4j and NornicDB alike (#6783 measured it correct on both), so the counter emits on both backends; only Neo4j has a live proof (the live test is pinned to Neo4j in the ledger). With `ESHU_DIFFERENTIAL_CAPTURE` on, the capture recorder replaces the write-count collector below the edge writer, so nothing is counted and the DEBUG line fires. The stub is truthful while an owner asserts an edge into it and is reaped by the `Repository` orphan sweep once its owners retract by `evidence_source`. A sustained rate means writers keep naming retired ids: correlate with `eshu_dp_canonical_repository_retirements_total` (see #7324). |
| `eshu_dp_graph_oversized_index_keys_skipped_total` | counter | Graph node writes dropped before they reach the backend because a schema index key would exceed 8000 UTF-8 bytes (`graph.MaxIndexKeyBytes`, under Neo4j's range-index key limit), labeled by `node_label` and `property` (both from the Go-owned graph schema, so closed sets). Emitted by the canonical materialization guard (WARN `canonical row skipped: indexed value exceeds key size limit`) and by the statement guard every graph write passes through (WARN `graph write skipped: indexed value exceeds key size limit`, with `operation`, `repo_id`, `entity_id`, `file_path`, `key_bytes`, and a 64-byte `value_prefix`). It counts once per write attempt: a work-item retry that rebuilds the write counts the same node again, a driver-level transient retry does not. Any non-zero rate is a parser or collector bug emitting an unbounded identity value (#7058); the rest of the write still lands. |
| `eshu_dp_graph_index_key_guard_unanalyzed_total` | counter | Graph write attempts to a schema-indexed node label in a Cypher shape the oversized-index-key analyzer cannot read, labeled by `node_label` (a schema-indexed label) and `reason` (`unbound_label`, `unresolved_value`, or `unparsed_write`); both are closed sets. The rows are written as-is, so an oversized value in that shape would fail the Neo4j write unguarded. Counted once per write attempt by `InstrumentedExecutor`; the first attempt of each distinct statement also logs the WARN `graph write shape not analyzed by the index-key guard` with `operation`, `node_label`, `reason`, and a `statement_head` capped at 200 characters (never parameter values). Any non-zero rate means a writer took a shape the analyzer needs to learn (#7058). |
| `eshu_dp_canonical_projection_duration_seconds` | histogram | Canonical projection phase cost. |
| `eshu_dp_graph_write_backpressure_engaged_total` | counter | Graph writes that blocked for an in-flight permit (write-path backpressure engaged), labeled by operation and gate (`canonical` or `semantic`; the projector has a single pool and always reports `canonical`). |
| `eshu_dp_graph_write_backpressure_wait_seconds` | histogram | Time a graph write blocked waiting for an in-flight permit, labeled by operation and gate (`canonical` or `semantic`). |
| `eshu_dp_producer_manifest_tag_outcomes_total` | counter | Code-call producer manifest rows by generation-tag outcome (#7760). Labeled by `kind` (`package` for package.json, `composer` for composer.json (#7601 PHP keys), or `gomod`) and `outcome` (`clean`, `null_tag`, `dangling_tag`, `unactivated_tag`, or `manifest_less`); one sample per row each manifest read sees. A `manifest_less` row is a scope with no stored manifest and a never-activated generation that the newest activated full generation does not cover (#8243), so stale superseded history no longer inflates it. A rising non-clean share means tags are failing safe to dirty NULL rows the anchored scan still visits. Post-deploy diagnostic: wrap any of the three manifest queries (package.json, composer.json, go.mod) as `SELECT outcome, count(*) FROM (<query>) AS q(scope_id, content, outcome) GROUP BY 1 ORDER BY 1;` (see (#7760)). |

Use graph/storage metrics before tuning NornicDB row caps, Neo4j batch sizes, or
worker counts. A non-zero `eshu_dp_graph_write_backpressure_engaged_total` rate
means the write path hit its concurrency ceiling and is slowing intake rather
than letting concurrent writes time out and flood the dead-letter queue; rising
`eshu_dp_graph_write_backpressure_wait_seconds` p95 is the precursor to write
timeouts. On the reducer, `ESHU_GRAPH_WRITE_CANONICAL_MAX_IN_FLIGHT` and
`ESHU_GRAPH_WRITE_SEMANTIC_MAX_IN_FLIGHT` (each falling back to
`ESHU_GRAPH_WRITE_MAX_IN_FLIGHT` when unset; issue #4448) size two independent
pools, so the two `gate` label values saturate independently — check both
before assuming the whole write path is bottlenecked.

## Correlation, Drift, And Relationship Work

| Metric | Type | Use |
| --- | --- | --- |
| `eshu_dp_correlation_rule_matches_total` | counter | Match-phase activity by rule pack and rule. |
| `eshu_dp_terraform_remote_state_resolution_total` | counter | `data "terraform_remote_state"` reads the deferred relationship backfill resolved to an owning repository (#12701), by `direction` (`forward`: the reader is in the pass; `reverse`: an owner is in the pass and pulled the reader in) and `outcome` (`linked`, `ambiguous` when two or more repositories own the key, `unresolved`). Emitted by the whole and partition-scoped passes; the `deferred_backfill_terraform_remote_state` log line carries the same tallies with `pass`. |
| `eshu_dp_relationship_generation_retractions_total` | counter | Rows and items a same-generation relationship rerun took back (#12724), by bounded `kind`: `remote_state_evidence_deleted`, `remote_state_retract_skipped_stale_index`, `resolved_pruned`, `candidates_pruned`, `intents_pruned`, `retract_reopened`. The deferred backfill records the first two when it deletes a reader's stale `TERRAFORM_REMOTE_STATE` evidence, or skips the delete because the index observed the reader at another generation; the cross-repo resolver records the rest when its generation replace prunes write intents, resolved rows, and candidates, and reopens a unit's retract row. A steady `remote_state_retract_skipped_stale_index` means readers advance between the index load and their batch. |
| `eshu_dp_correlation_drift_detected_total` | counter | Admitted Terraform config/state drift by pack, rule, and drift kind. |
| `eshu_dp_correlation_drift_intents_enqueued_total` | counter | `config_state_drift` reducer intents ACTUALLY inserted (not attempted -- skipped duplicates are not counted), labeled `source=bootstrap_index` (Phase 3.5), `source=ingester_runtime_trigger` (shared runtime projector trigger in `cmd/ingester` and `cmd/projector` on `state_snapshot:*` activation #5593 or repository TF config reopen #12217), or `source=reducer_catch_up_sweep` (bounded 5-minute background sweep). |
| `eshu_dp_config_state_drift_runtime_trigger_failures_total` | counter | Runtime `config_state_drift` trigger failure outcomes in `cmd/ingester` / `cmd/projector`, labeled `outcome=trigger_error` (downstream error) or `outcome=bootstrap_wiring_rejected` (refused trigger erroneously wired on bootstrap-index). |
| `eshu_dp_config_state_drift_repo_reopen_outcomes_total` | counter | Repository-activation `config_state_drift` reopen gate evaluations (#12217) by bounded `outcome` (`non_tf_skip`, `non_tf_cleared`, `unchanged`, `reopened`, `no_active_targets`, `ambiguous_skipped`, `unowned_skipped`, `superseded`, `error`). |
| `eshu_dp_correlation_orphan_detected_total` | counter | AWS runtime resources without Terraform-state backing. |
| `eshu_dp_correlation_unmanaged_detected_total` | counter | AWS/Terraform-state resources missing current Terraform config backing. |
| `eshu_dp_cloud_security_finding_slice_skipped_warnings_total` | counter | Covered-service `aws_warning` facts a cloud security finding pass left out because the scope's slice is dedicated to another service (#12538), by `service` (`guardduty`, `securityhub`, `inspector2`, `trustedadvisor`). Unsliced scopes and multi-service labels such as `core` never count. A nonzero rate points to a shard named after one service that also collects others: the pass ignores those warnings, so a denied service's stale findings stay in the graph. |
| `eshu_dp_cloud_security_finding_transient_ta_warnings_excluded_total` | counter | Transient Trusted Advisor `aws_warning` facts a cloud security finding pass excluded from TA coverage (#12523), by `service` (`trustedadvisor`) and `error_class` (`throttled`, `network_timeout`). The transient warning alone does not cover TA, so prior Trusted Advisor checks and resources stay in the posture tables with no carry age bound unless another signal in the same generation (TA facts — including sole-loader carried TA facts under `#12482` — a control-plane fact, or a covering non-transient TA warning) covers TA, because Trusted Advisor kinds are not carried forward on non-sole-loader claims; a sustained rate means the Trusted Advisor loader keeps failing transiently and its unreplaced rows keep aging. |
| `eshu_dp_drift_unresolved_module_calls_total` | counter | Terraform module calls the drift loader could not resolve locally. |
| `eshu_dp_drift_schema_unknown_composite_total` | counter | State composite attributes dropped because provider schema coverage was missing or unsafe. |
| `eshu_dp_gcp_materialization_facts_total` | counter | GCP resource and relationship materialization input cardinality by reducer domain and fact kind. |
| `eshu_dp_gcp_materialization_graph_writes_total` | counter | GCP materialization graph-write cardinality by reducer domain and write kind (`node` or `edge`). |
| `eshu_dp_gcp_materialization_duration_seconds` | histogram | GCP materialization stage duration by reducer domain and write phase. |
| `eshu_dp_gcp_relationship_edges_total` | counter | GCP relationship edge outcomes by relationship type and join mode. |
| `eshu_dp_iac_reachability_rows_total` | counter | IaC usage rows materialized after projection drains. |
| `eshu_dp_iac_reachability_materialization_duration_seconds` | histogram | Corpus-wide IaC reachability materialization cost. |
| `eshu_dp_cross_repo_resolution_duration_seconds` | histogram | Cross-repo relationship resolution latency. |
| `eshu_dp_cross_repo_evidence_loaded_total` | counter | Evidence rows loaded for cross-repo resolution. |
| `eshu_dp_cross_repo_edges_resolved_total` | counter | Cross-repo edges resolved and routed for materialization by `relationship_type`. |
| `eshu_dp_cross_repo_edges_dropped_total` | counter | Cross-repo edges withheld at the ownership partition by `relationship_type` and bounded `reason` (`foreign_owned`). |
| `eshu_dp_deferred_backfill_batch_duration_seconds` | histogram | Wall time of each per-repository batch transaction inside the deferred backward-evidence backfill. Watch batch-by-batch progress instead of waiting for the whole pass. |
| `eshu_dp_deferred_backfill_block_duration_seconds` | histogram | Wall time of one block of the whole deferred maintenance pass, labeled by `block` (`catalog_load`, `params_build`, `partition_list`, `memo_gate`, `fact_load`, `discover`, `write_batches`, `fanin`, `reopen`; the only label). One sample per completed block per pass; `reopen` records once per domain call under the single value `reopen`; a failed block records none; the partition-scoped pass records none. See [Deferred Backfill Block Timing](deferred-backfill-blocks.md). |
| `eshu_dp_deferred_backfill_batches_completed_total` | counter | Committed per-repository batches in the deferred backward-evidence backfill. Rising during a pass is the operator-visible backfill progress signal. |
| `eshu_dp_deferred_backfill_targeted_duration_seconds` | histogram | Wall time of one partition-scoped deferred maintenance pass (#7584, updated #11942 Stage 2B) by pass `outcome`: `completed`, `closure_too_deep`, or `error`. Its sample count is the pass count. The pass reuses the whole pass's loader, batch and fan-in code with instruments off, so the whole pass's `eshu_dp_deferred_backfill_*` series do not count it. |
| `eshu_dp_deferred_backfill_targeted_outcomes_total` | counter | Owed-partition results of the partition-scoped pass by `outcome` (`published`, `not_active`, `inapplicable`, `retry`), one per owed partition and never per pass. |
| `eshu_dp_deferred_backfill_targeted_reopened_total` | counter | Succeeded reducer work items the partition-scoped pass reopened, by `domain`. Correlation domains (including `aws_cloud_runtime_drift` and `container_image_identity`) use derived partition-scoped changed-evidence gates; fleet-wide whole-corpus sweeps remain on `bootstrap-index`. |
| `eshu_dp_relationship_incremental_trigger_duration_seconds` | histogram | Wall time of each incremental relationship fan-in / backstop trigger (#11942 Stage 2B), labeled by `trigger_kind` (`obligation`, `producer_activation`, `completion_wake`, `backstop`) and `outcome` (`success`, `skipped`, `error`). |
| `eshu_dp_relationship_backstop_drift_total` | counter | Drifted partitions or changed correlation domains repaired by the sharded backstop (#11942 Stage 2B), labeled by closed `reason` (`missing_phase`, `reopen_owed`, `memo_stale`, `argocd_stale`, `correlation_changed`). Zero at steady state. |
| `eshu_dp_relationship_backstop_shard_duration_seconds` | histogram | Wall time of one sharded relationship backstop shard tick (#11942 Stage 2B), labeled by `outcome` (`success`, `contended`, `lease_lost`, `error`). Pair `lease_lost` with WARN log `event_name=relationship_backstop.lease_lost` to diagnose DB/lease renewal failures or preemption during shard sweeps. |
| `eshu_dp_deferred_backfill_targeted_inbound_rows_total` and `eshu_dp_deferred_backfill_targeted_inbound_bytes_total` | counter | Anchor-scoped relationship facts the partition-scoped pass streamed across all partitions, as total scanned rows and raw payload bytes, one sample per pass including a pass that failed its per-partition inbound byte budget or page-fetch timeout (#9781, #12941). Read them with the `deferred_backfill_targeted_started` log: a rows count near the whole-corpus size means the anchor set stopped narrowing; because the inbound byte budget applies per partition rather than cumulatively, a successful pass for a widely-referenced shared repository can legitimately report cumulative bytes above `DefaultInboundBudgetBytes`, while a single-partition breach fails loudly and names the offending `(scope_id, generation_id)` partition. |
| `eshu_dp_evidence_facts_discovered_total` | counter | Evidence facts discovered during ingestion. |
| `eshu_dp_argocd_applicationset_template_source_total` | counter | Argo CD ApplicationSet template sources that resolved to a catalog repository during ingestion, by `outcome`: `deploy_source` (a deploy-source fact was newly emitted), `template_source_self_reference` (the template source is the generator's own config repository; a control-to-deployed template-source fact was newly emitted instead of a self-loop), `template_source_control_config` (the generator reads config from the control repository itself; a control-to-deployed template-source fact naming the control repository as the config repository was newly emitted), `skipped_control_repo` (the template source is the control repository; nothing emitted), `skipped_templated_destination` (a matched repository's destination was still a template string, so no platform fact; a per-matched-repository extra on top of an emitted repository edge, not a partition). Counts distinct facts, not every considered url as the Flux counter does. Template sources that match no catalog repository are not counted. `skipped_control_repo` is a designed skip; a sustained `skipped_templated_destination` rate means platform edges are not being recorded because destinations are templated (the repository edge was still emitted). Counted per ingestion batch, so a retried commit can count a fact twice. |
| `eshu_dp_crossplane_package_resolution_total` | counter | Crossplane package references found during ingestion, by `outcome`. A reference is a `pkg.crossplane.io` Configuration, Provider, or Function `spec.package`, or a `meta.pkg.crossplane.io` `spec.dependsOn` entry. `linked`: exactly one other repository matched the package path, by owner/name slug or, for a single-segment or ECR path, by repository name. `unresolved`: no indexed repository matched, such as an upstream community package. `ambiguous`: two or more repositories matched, so no edge was written. `self`: the package is built from the repository that holds the manifest. A sustained `unresolved` or `ambiguous` rate means package lineage is under-linking. Each fact carrying a reference counts it once, so a retried commit can count a reference twice. |
| `eshu_dp_iam_can_perform_edges_total` | counter | IAM CAN_PERFORM edges committed by bounded resolution mode. |
| `eshu_dp_iam_can_perform_skipped_total` | counter | IAM CAN_PERFORM catalog-action evaluations withheld by bounded skip reason. |
| `eshu_dp_iam_can_perform_conditioned_total` | counter | Condition-gated IAM CAN_PERFORM evidence classified by bounded confidence. |
| `eshu_dp_iam_can_perform_cross_scope_targets_total` | counter | IAM CAN_PERFORM exact target ARNs looked up in sibling AWS service scopes of the same account, by `outcome` (`resolved`, `unresolved`, `not_ready`, `scope_unregistered`, `abandoned`, `glob_local_only`). Emitted only by evaluations that commit, so it does not scale with readiness polls. `scope_unregistered` means the scope the ARN names (account, region, service) is not registered yet, so the intent waits after committing its ready edges. `abandoned` means the target was committed as unresolved because its wait settled. A rising `abandoned` or `not_ready` rate means target scopes are stuck, not that policies lost grants. |
| `eshu_dp_incident_routing_evidence_total` | counter | PagerDuty incident-routing graph evidence outcomes by reducer domain, outcome, source class, and slot kind. |

`eshu_dp_drift_unresolved_module_calls_total` uses the closed reasons
`external_registry`, `external_git`, `external_archive`, `cross_repo_local`,
`cycle_detected`, `depth_exceeded`, and `module_renamed`.

## Package, Image, CI/CD, And Supply Chain Correlation

| Metric | Type | Use |
| --- | --- | --- |
| `eshu_dp_package_source_correlations_total` | counter | Package source-correlation decisions by reducer domain and outcome. |
| `eshu_dp_package_consumption_repo_edges_total` | counter | Repo-to-repo `DEPENDS_ON` edge intents derived from package consumption-to-owner correlations, by reducer `domain` (`repo_dependency`) and `outcome` (`projected` for emitted edges, `skipped_no_owner` for consumers whose packages resolve no owner and instead emit a refresh/retraction). |
| `eshu_dp_code_import_repo_edges_total` | counter | Repo-to-repo `DEPENDS_ON` edge outcomes derived from per-file external import sources correlated to package-registry ownership (evidence_source `projection/code-imports`), by reducer `domain` (`repo_dependency`) and `outcome` (`considered`, `written`, and the conservative skip reasons `skipped_relative`, `skipped_unresolved`, `skipped_ambiguous`, `skipped_no_owner`, `skipped_self`). |
| `eshu_dp_container_image_identity_decisions_total` | counter | Container image identity decisions by reducer domain and outcome. |
| `eshu_dp_container_image_identity_retirements_total` | counter | Container image identity retirement safety outcomes by reducer domain and bounded outcome: `retirement_attempted`, `legacy_deleted`, `held_config_blob_unavailable`, `held_tag_list_truncated`, or `held_missing_manifest_digest`. An attempted retirement can still lose the fact-store freshness fence, so do not interpret it as a committed tombstone. |
| `eshu_dp_ci_cd_run_correlations_total` | counter | CI/CD run correlation decisions by reducer domain and outcome. |
| `eshu_dp_service_catalog_correlations_total` | counter | Service catalog correlation decisions by reducer domain and outcome. |
| `eshu_dp_service_catalog_correlation_guardrails_total` | counter | Service catalog correlation guardrail events by reducer domain and bounded guardrail. |
| `eshu_dp_service_catalog_runtime_readiness_total` | counter | Service catalog runtime readiness fence decisions (#7816) by reducer domain and `outcome`: `ready` (correlated repositories' workload_materialization work at the active generation is terminal), `no_producer` (no such work: a repository without workloads), `deferred` (work pending, retrying, claimed, or running; the intent deferred with `service_catalog_correlation_runtime_not_ready` and wrote nothing), or `bound_exceeded` (every in-flight repository's workload_materialization work has been in flight with no worker attempt for ProducerReadinessMaxWait (30 min), measured from the latest of the row's cycle start, last claim, scheduled visibility, and lease expiry (claim_until); a live heartbeat keeps the lease current, so only an abandoned or starved row ages out; the handler committed the runtime evidence it could read). A rising `bound_exceeded` means a stuck workload producer is starving service runtime evidence. The matching info (deferred) and warn (bound_exceeded) logs carry `scope_id`, `generation_id`, `in_flight_repo_count`, up to 10 `in_flight_repo_ids`, summed `producer_pending`/`retrying`/`claimed`/`running` counts, `producer_elapsed` (since the oldest in-flight repository's last-workable time; negative while that time lies in the future, during a retry backoff or a live lease) against `producer_max_wait`, `producer_newest_claim_until` (the latest in-flight lease end, only while a producer row holds a lease), and the catalog intent's `elapsed_since_cycle_start` for context. Since #8169 a pending `repo_dependency` RUNS_ON intent also defers (`producer_kind`, `runs_on_intents_pending`), and a workload ACK re-triggers the catalog: see [Service Catalog Runtime Re-trigger](service-catalog-runtime-retrigger.md) for `eshu_dp_service_catalog_runtime_retrigger_total`. |
| `eshu_dp_search_decay_policy_applications_total` | counter | Search decay scoring decisions by policy id, evidence class, and outcome. |
| `eshu_dp_sbom_attestation_attachments_total` | counter | SBOM and attestation attachment decisions by reducer domain and outcome. |
| `eshu_dp_supply_chain_impact_findings_total` | counter | Supply-chain impact findings by reducer domain and outcome. |
| `eshu_dp_supply_chain_impact_findings_retracted_total` | counter | Superseded supply-chain impact finding rows a reducer pass tombstoned because its complete finding set for the (scope, generation) no longer derives them, by reducer domain. |
| `eshu_dp_supply_chain_impact_evidence_truncated_total` | counter | Supply-chain impact evidence truncations, one increment per pass per reason, for a cause that can hide a live finding so the pass retracted nothing, by reducer domain and reason (`active_expansion_rounds` or `evidence_budget`, which is spent by envelope count or by retained payload bytes; the WARN line carries both charges and both limits). A scope that increments it on every pass keeps its stale findings; the WARN log line carries the scope and generation. For how many scopes are stuck now and how close the widest pass is to the budget, see [Supply-Chain Active Evidence Signals](supply-chain-active-evidence.md#evidence-headroom). |
| `eshu_dp_supply_chain_impact_write_superseded_total` | counter | Supply-chain impact passes rejected at write admission because a fresher pass (a higher fencing token) was already admitted for the same scope and generation, by reducer domain. The pass fails retryable and non-counting and the queue re-runs it with a fresher token; a scope that stays superseded means two workers keep overtaking each other, or the sequence `supply_chain_impact_fencing_token_seq` lags the admitted watermark after a restore or manual reset (repair: stop every reducer replica, run the seed in migration 154 by hand, then restart them; the seed is not live-safe, and the sequence must never be reset on its own). The winners read model has its own signals: [Supply-Chain Impact Winners Resweep](supply-chain-impact-winners.md). |
| `eshu_dp_supply_chain_impact_asset_dirty_triggers_enqueued_total` | counter | Coalesced per-asset dirty triggers written to `supply_chain_impact_asset_dirty_triggers` (#11943), by closed `outcome` (`inserted`, `coalesced`, `error`). Emits live in Stage 1 from the non-blocking dark/shadow `vuln-intel://` fan-out producer; see [Supply-Chain Impact Supports](supply-chain-impact-supports.md#asset-dirty-triggers). |
| `eshu_dp_supply_chain_impact_asset_dirty_triggers_completed_total` | counter | CAS `dirty_version` completion attempts on `supply_chain_impact_asset_dirty_triggers` (#11943), by closed `outcome` (`completed`, `requeued`, `lease_lost`, `error`), emitted live by the Stage 2A multi-worker consumer. |
| `eshu_dp_supply_chain_impact_asset_dirty_triggers_backlog_depth` | gauge | Current pending row count in `supply_chain_impact_asset_dirty_triggers` (#11943), sampled continuously (including `0`) by the Stage 2A consumer. |
| `eshu_dp_supply_chain_impact_owner_scope_fill_steps_total` | counter | Online `owner_scope_id` backfill steps (#11943 Stage 2A), by closed `outcome` (`chunk`, `verify`, `gap`, `complete`, `failed`). |
| `eshu_dp_supply_chain_impact_owner_scope_fill_rows_total` | counter | Supports updated (`filled`) or skipped (`skipped`) by the online `owner_scope_id` backfill (#11943 Stage 2A). |
| `eshu_dp_supply_chain_impact_owner_scope_fill_pauses_total` | counter | Online `owner_scope_id` backfill pauses (#11943 Stage 2A), by closed `reason` (`replay_lag`, `free_disk`, `disk_unreadable`, `index_build`, `probe_error`). |
| `eshu_dp_supply_chain_impact_owner_scope_fill_complete` | gauge | 1 once `supply_chain_impact_owner_scope_fill_v1` completes at `contract_version=1`, else 0 (#11943 Stage 2A). |
| `eshu_dp_supply_chain_impact_catalog_index_sync_duration_seconds` | histogram | Wall-clock duration of normalized catalog and asset key index sync transactions (`vuln_catalog_*_index`, `asset_*_keys`, #11943 Stage 2B-1), by closed `target` (`vuln_catalog`, `asset_keys`). |
| `eshu_dp_supply_chain_impact_catalog_index_sync_rows_total` | counter | Rows written or deleted in normalized Stage 2B-1 catalog and asset key indexes (#11943), by closed `target` (`vuln_catalog`, `asset_keys`) and `outcome` (`written`, `deleted`, `error`). |
| `eshu_dp_supply_chain_impact_asset_invalidation_targets_total` | counter | Distinct non-derived asset scopes identified by set-based catalog-to-asset or CVE-signal invalidation (#11943 Stage 2B-1), by closed `source` (`package_index`, `cpe_index`, `winners_cve_owner`, `total`). |
| `eshu_dp_supply_chain_impact_evaluation_mode_total` | counter | Supply-chain impact evaluation mode taken per pass (#11943 Stage 2B-1), by closed `mode` (`legacy`, `asset_owned`, `vuln_intel_cutover`, `vuln_intel_cutover_refused`). |
| `eshu_dp_supply_chain_impact_asset_index_backfill_complete` | gauge | 1 once all Stage 2B-1 catalog/asset backfill markers (`vuln_catalog_index_v1`, `asset_key_index_v1`, `asset_owned_eval_v1`) complete, else 0 (#11943 Stage 2B-1). |

Package names, image digests, run IDs, commit SHAs, environment names, and
artifact identifiers stay in logs, traces, or durable facts.

## Documentation Truth

| Metric | Type | Use |
| --- | --- | --- |
| `eshu_dp_documentation_entity_mentions_extracted_total` | counter | Documentation entity mention extraction by source system and outcome. |
| `eshu_dp_documentation_claim_candidates_extracted_total` | counter | Non-authoritative claim candidates after exact subject resolution. |
| `eshu_dp_documentation_claim_candidates_suppressed_total` | counter | Claim candidates intentionally suppressed before exact finding emission. |
| `eshu_dp_documentation_drift_findings_total` | counter | Read-only documentation drift findings by outcome. |
| `eshu_dp_documentation_drift_generation_duration_seconds` | histogram | Documentation drift finding generation latency. |

Ambiguous or unmatched mention outcomes usually point to catalog or alias problems, not writer problems.

## Capacity And Memory

| Metric | Type | Use |
| --- | --- | --- |
| `eshu_dp_pipeline_overlap_seconds` | histogram | Overlap between major pipeline phases. |
| `eshu_dp_gomemlimit_bytes` | observable gauge | Effective Go memory limit, read live at each scrape (env or cgroup); `0` when unset. Registered by `telemetry.NewProviders`, so every runtime exports it; before #9567 only five runtimes did, and not the reducer. |

Use `eshu_dp_pipeline_overlap_seconds` when parallelism increases memory overlap or
storage contention. Use `eshu_dp_gomemlimit_bytes` with container RSS to decide whether a
service is undersized, over-concurrent, or missing cgroup-based memory limit detection.
