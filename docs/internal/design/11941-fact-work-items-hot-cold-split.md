# Split fact_work_items into active queue and partitioned history (#11941)

Status: Proposed — **Stage 2 DDL DEFERRED (Bar #4 FAILED in live PG18 diagnostic testing;
do not lower targets).** Design record under #11941; does not execute schema
migration, DDL changes, or production cutover.

**Split `fact_work_items` into a hot active table (retaining live claim paths
and all 3 live cross-scope triggers) and a monthly `RANGE (archived_at)`
`fact_work_items_history` archive for terminal rows, using lock-bounded
decoupling of the 6 remaining `ON DELETE CASCADE` FKs, two-phase MVCC-safe
archival, Lock-Order Rule L1 promotions aligned with `#12937`'s per-scope
fences, and updated `eshu-api` / `go/coreserve` manifests. Stage 2 DDL stays
DEFERRED: Bar #4 failed `> 90%` buffer and `< 15 ms` latency targets, and
Pivots #1, #1b, #1c, and #3 have since merged on `main` (`7ae0f7a8b3`), leaving
Bar #1 (`pg_stat_statements` reset and post-Stage-5 QA soak) plus Pivot #2
(heap-bloat census) as the sole external gate.**

## Context

`fact_work_items` (`go/internal/storage/postgres/migrations/005_fact_work_items.sql`)
holds every projector and reducer work item in one unpartitioned relation.
Terminal rows stay in the hot table until generation retention prunes their
`scope_generations` parent, so hot scans traverse index trees dominated by cold
history.

Measured QA telemetry (`2026-12-14`) quantifies the pressure:

- **Row and storage skew:** `133,585` rows — `95.0%` terminal (`111,677`
  `succeeded`, `14,868` `superseded`, `360` `dead_letter`) and `5.0%` active
  (`pending`, `claimed`, `running`, `retrying`). Total size is `2,882 MB`
  (`660 MB` heap, `1,817 MB` indexes — `2.75x` index-to-heap — and `405 MB`
  TOAST/overhead) despite `1,592` healthy autovacuum runs.
- **Claim tail latency:** `1h` claim `p95` sat at `104–865 ms` across lanes
  (`7–58x` above the `< 15 ms` claim target).
- **Bar #1 soak gate:** Stage 1 shipped materialized `domain_readiness_gates`
  (`415_domain_readiness_gates.sql`, `416_domain_readiness_gates_backfill.sql`)
  and `LISTEN`/`NOTIFY` push-wake
  (`go/internal/storage/postgres/wake/listener.go`); Stage 5 shipped migration
  `529`, per-scope fences, `ClaimBatch` simplification, and projector claim
  hoisting/indexing (`#12937`, `#12959`, `#12968`, `#13019`, `#13025`, `#13026`,
  `#13028`, `#13031`). Because QA `pg_stat_statements` `stats_reset`
  (`2026-11-26`) predates those merges, Bar #1 remains mandatory before any
  Stage 2 DDL.
- **Admin API ownership settled:** `eshu-hq/eshu-api#69` closed `2026-12-07`,
  anchoring operator mutation and read contracts in `go/coreserve/`
  (`mutation.go`, `reader.go`), `go/internal/core/admin/mutation/`, and
  `go/internal/query/admin/store/`.

## Options

| Option | Cost and operational risk | Verdict |
| --- | --- | --- |
| Keep single-table `fact_work_items` with more partial indexes | Zero migration work; terminal rows still bloat heap, PK, `fact_work_items_scope_generation_idx`, `fact_work_items_generation_idx`, and cross-scope source indexes (`2.75x` index-to-heap amplification). | Rejected if Bar #1 post-Stage-5 soak still exceeds `< 15 ms` claim `p95`. |
| Partition `fact_work_items` in place by `LIST (status)` | Every status transition triggers cross-partition row movement (`DELETE` + `INSERT`), breaks `PRIMARY KEY (work_item_id)` uniqueness without `(status, work_item_id)`, and needs `ACCESS EXCLUSIVE` shadow swap. | Rejected — high write amplification and PK breakage on every claim/ACK. |
| Archive terminal rows inside worker `Ack`/`Fail` | Coupling archival to worker `UPDATE` complicates live `BEFORE`/`AFTER UPDATE` cross-scope triggers (`093`, `365`, `382`, `465`) and adds history writes and lock ordering to hot ACKs. | Rejected — unsafe under mixed-version rolling upgrades. |
| **Hot active `fact_work_items` + monthly `RANGE (archived_at)` `fact_work_items_history` via two-phase sweeper** | Decouples all 6 remaining `ON DELETE CASCADE` FKs, adds cross-table checks on enqueue/reopen/admin paths, and updates `coreserve` manifests. Shrinks active heap/indexes ~20x, preserves all 3 live triggers, and expires history via `DETACH PARTITION CONCURRENTLY` + `DROP TABLE`. | **Chosen (gated by Bar #1 + Pivot #2 and Bar #4).** |

```mermaid
flowchart TD
    Enq["Enqueue / EnqueueBatch"] --> Guard{"Exists in active or history?"}
    Guard -->|yes| Skip["No-op (idempotent)"]
    Guard -->|no| Active["fact_work_items (hot active + 3 live triggers)"]
    Active --> Claim["Claim / Heartbeat / Ack / Fail (in-place UPDATE)"]
    Claim -->|committed terminal + grace elapsed| Copy["Phase 1: INSERT INTO fact_work_items_history"]
    Copy --> Wait["Wait older snapshots (xmin barrier)"]
    Wait --> Prune["Phase 2: DELETE FROM fact_work_items (SKIP LOCKED)"]
    Prune --> Hist["fact_work_items_history (RANGE archived_at monthly leaves)"]
    Hist -->|Reopen / Replay / Poison| Promo["Atomic CTE: shared scope fence + DELETE history + UPSERT active"]
    Promo --> Active
    Hist -->|retention horizon| Drop["DETACH PARTITION CONCURRENTLY + DROP TABLE"]
```

## Decision

### 1. Rolling-safe FK decoupling and retention lifecycle

`fact_work_items(work_item_id)` has **6** live inbound `ON DELETE CASCADE`
foreign keys (verified at `7ae0f7a8b3`):

| # | Child table | Migration | Stage 2 disposition |
| --- | --- | --- | --- |
| 1 | `fact_replay_events` | `006_fact_work_item_audit.sql` | Decouple `work_item_id` FK; retain `scope_id`/`generation_id` FKs. |
| 2 | `deployable_unit_reopen_fingerprints` | `193_deployable_unit_reopen_fingerprints.sql` | Decouple FK; explicit retire/prune + orphan sweep. |
| 3 | `aws_drift_reopen_fingerprints` | `317_aws_drift_reopen_fingerprints.sql` | Decouple FK; explicit retire/prune + orphan sweep. |
| 4 | `container_identity_reopen_epochs` | `318_container_identity_reopen_epochs.sql` | Decouple FK; explicit retire/prune + orphan sweep. |
| 5 | `workload_materialization_reopen_fingerprints` | `321_corpus_narrow_fingerprints.sql` | Decouple FK; explicit retire/prune + orphan sweep. |
| 6 | `service_catalog_correlation_reopen_fingerprints` | `321_corpus_narrow_fingerprints.sql` | Decouple FK; explicit retire/prune + orphan sweep. |

The former 7th FK (`fact_work_item_leases`, `322_fact_work_item_leases.sql`)
was dropped by `529_drop_fact_work_item_leases_and_obsolete_triggers.sql`
(`#13019`, `03450baa94`, closing `#12918`, after `#12944` `90ba976df3` retired
Go dual-writes and the orphan observer). Live reducer lease uniqueness is now
enforced solely on `fact_work_items` via
`fact_work_items_reducer_live_lease_uniq`.

Leaving any of the 6 FKs attached during archival would cascade-delete replay
audit history (`fact_replay_events`) and reopen fingerprints (causing false
reopens). Because `ALTER TABLE <child> DROP CONSTRAINT` takes `ACCESS EXCLUSIVE`
on child then parent, a plain `ALTER` deadlocks live writers (`40P01`) or stalls
claims (see `188_relationship_reference_candidate_keys_drop_fact_fk.sql`).
Decoupling runs in three phases:

1. **Phase A (App-level lifecycle + orphan census):** Deploy explicit cleanup of
   the 5 fingerprint tables on scope retirement and generation deletion (never
   on archival), plus a read-only orphan census for rows missing from both
   `fact_work_items` and `fact_work_items_history` (verifying
   `fact_replay_events` against `scope_generations`).
2. **Phase B (Migration-188 lock-order single-FK drops):** Drop the 6 FKs in 6
   isolated migrations (never mixed with bulk DML): check `pg_constraint` first
   so re-runs take zero locks; `LOCK TABLE fact_work_items IN ACCESS EXCLUSIVE
   MODE` under `lock_timeout`; `LOCK TABLE <child> IN ACCESS EXCLUSIVE MODE
   NOWAIT` (failing fast with `55P03` for retry); then `ALTER TABLE <child> DROP
   CONSTRAINT IF EXISTS <conname>`. Keep archival disabled behind a flag until
   all 6 FKs are gone.
3. **Phase C (`scope_generations` / `generation_retention` + partition drop):**
   - Active `fact_work_items` keeps its `ingestion_scopes` and
     `scope_generations` `ON DELETE CASCADE` FKs (`005_fact_work_items.sql`) and
     `fact_work_items_generation_idx` (`294_fact_work_items_generation_idx.sql`,
     `#10525`). `lockPrunedGenerationWorkItemsQuery`
     (`go/internal/storage/postgres/generation_retention_sql.go`) and
     `GenerationRetentionPhaseDeleteGenerations`
     (`go/internal/storage/postgres/generation_retention.go`) continue to lock
     and cascade-delete only the active slice in `work_item_id COLLATE "C"`
     order.
   - `fact_work_items_history` carries no FK to `scope_generations` or
     `ingestion_scopes`. Pre-create future monthly leaves
     (`fact_work_items_history_YYYY_MM`) and expire old months via
     `ALTER TABLE fact_work_items_history DETACH PARTITION ... CONCURRENTLY`
     followed by `DROP TABLE`.
   - A bounded orphan sweep deletes stale rows from the 5 fingerprint tables
     absent from both `fact_work_items` and `fact_work_items_history` (with an
     age floor). `fact_replay_events` keeps its `scope_id`/`generation_id`
     cascade FKs (`006_fact_work_item_audit.sql`), so generation retention
     prunes audit rows without scanning history.

### 2. Rolling mixed-version trigger and per-scope fence safety

`fact_work_items` carries **3** live triggers (verified at `7ae0f7a8b3`):

1. `fact_work_items_enforce_cross_scope_required_replay`
   (`BEFORE UPDATE OF status`, `093_cross_scope_completion_queue.sql`,
   converged by `365_cross_scope_ack_trigger_requeue_reason.sql`)
2. `fact_work_items_cross_scope_completion`
   (`AFTER UPDATE OF status`, `093_cross_scope_completion_queue.sql`,
   converged by `112_value_flow_refresh_producer_domains.sql`,
   `120_value_flow_refresh_code_function_summary_producer.sql`, and
   `465_cloudflare_cross_scope_completion_producers.sql`)
3. `fact_work_items_enforce_cross_scope_interest_unbounded`
   (`BEFORE UPDATE`, `382_cross_scope_completion_semantic_targeting.sql`)

Migration `529_drop_fact_work_item_leases_and_obsolete_triggers.sql` (`#13019`,
`03450baa94`) dropped the 4 obsolete rolling-upgrade triggers: `088`'s
`fact_work_items_container_image_identity_claim_epoch_advance` (historical
bootstrap DDL in `schema_container_image_identity_claim_epoch.go`; `ClaimBatch`
explicitly advances `container_image_identity_claim_epoch`) and `096`'s 3
triggers (`fact_work_items_require_provenance_edge_identity_insert`,
`fact_work_items_require_provenance_edge_identity_update`,
`fact_work_items_enforce_provenance_edge_identity_upgrade`), following `088`'s
earlier drop of `fact_work_items_container_image_identity_ack_guard`.

**Mixed-version trigger invariant:** All 3 live triggers remain on active
`fact_work_items` (never on `fact_work_items_history`). Workers execute claims,
heartbeats, ACKs, and failures in place, firing guards in alphabetical order
(`enforce_cross_scope_interest_unbounded` ->
`enforce_cross_scope_required_replay` -> `cross_scope_completion`) before
commit. Archival selects only committed terminal rows
(`succeeded`, `superseded`, `dead_letter`, `failed`) with
`cross_scope_replay_required = FALSE`,
`provenance_edge_identity_upgrade_required = FALSE`, and `updated_at` past the
grace interval. Reopen `INSERT` preserves active `container_image_identity_*`
columns and CHECK constraints with no `096` trigger needed.

**Zero runtime `LOCK TABLE fact_work_items IN EXCLUSIVE MODE` callers:**
`#12937` (`0d92befd39`) removed both production `LOCK TABLE ... EXCLUSIVE`
sites, leaving **0** live callers in `go/` (enforced by
`TestNoNewProductionLockTableExclusive` in
`go/internal/storage/postgres/sqlguard/lock_table_test.go`). Both fences now
take ordered `FOR NO KEY UPDATE` row locks (`ORDER BY work_item_id COLLATE "C"`),
exclusive per-scope transaction advisory locks
(`AcquireReducerWorkItemScopeFenceExclusiveLocks` on
`ReducerWorkItemScopeFenceLockNamespace` in
`go/internal/storage/postgres/lock/reducer_scope_fence.go`, paired with
`enqueue_scope_fence` shared locks in `reducer_queue.go`), and a second
row-lock pass:

1. **Repository retirements phase-1 fence** (`fenceLockWorkItemsQuery` in
   `go/internal/storage/postgres/repository_retirements_fence_sql.go`, executed
   in `repository_retirements_fence_attempt.go`, replacing retired
   `fenceLockTableQuery`):
   - `retirementScopeGrants` (`go/internal/core/admin/mutation/repository_retirements.go`)
     dropped table-level `DELETE` on `fact_work_items` in `#12937` (column
     `SELECT`/`UPDATE` authorize the row locks).
   - Under Stage 2, every history-to-active promotion CTE must take the shared
     per-scope advisory lock on `ReducerWorkItemScopeFenceLockNamespace`
     (ordered by `scope_id COLLATE "C"`) before inserting into
     `fact_work_items`, so the fence excludes concurrent promotions without
     reintroducing `LOCK TABLE`.
   - `fencePrecheckReducerRowsQuery`, `fenceReducerRowCountQuery`,
     `fenceUnderLockReducerRowsQuery`, and `fenceMarkReducerRowsQuery` cover
     active `fact_work_items` plus archived `dead_letter`/`failed` reducer rows
     in `fact_work_items_history` (folding `priorFailureWorkSQL` into
     `failure_details`).
2. **Refinalize / rebuild reset reducer claim fence**
   (`RefinalizeReducerClaimFenceQuery`, `AcquireReducerClaimFence`, and
   `AcquireReducerClaimFenceWithAdmission` in
   `go/internal/storage/postgres/rebuild/reset/claim_fence.go`, replacing
   `refinalizeReducerClaimFenceQuery`):
   - Holds ordered `FOR NO KEY UPDATE` row locks + exclusive per-scope advisory
     locks across enqueue, reset, and retirement; shared advisory locks on
     history promotions preserve the fence without `LOCK TABLE`.
   - `refinalizeGrants` (`go/internal/core/admin/mutation/refinalize.go`) keeps
     table-level `DELETE` on `fact_work_items` solely for deleting `succeeded`
     reducer rows (not `LOCK TABLE`). Inside the fenced tx,
     `refinalizeScopeProjectionsQuery`
     (`go/internal/storage/postgres/rebuild/reset/refinalize.go`) removes any
     archived `refinalize_<scope>_<gen>` row from `fact_work_items_history`
     (carrying `attempt_count` into `replay_attempt_baseline`, `#11185`) and
     deletes archived `succeeded` reducer rows for refinalized pairs so
     re-emitted intents are not suppressed by cross-table enqueue idempotency.

### 3. Cross-table contracts and `eshu-api` / `coreserve` alignment

#### Partitioned history schema and two-phase MVCC-safe archival

- `fact_work_items_history` mirrors `fact_work_items` columns plus
  `archived_at TIMESTAMPTZ NOT NULL`, partitioned by `RANGE (archived_at)` into
  monthly leaves (`fact_work_items_history_YYYY_MM`, no `DEFAULT`), with
  `PRIMARY KEY (archived_at, work_item_id)` and PG18 `ON ONLY` + `CONCURRENTLY`
  + `ATTACH PARTITION` secondary indexes on `(work_item_id)`,
  `(scope_id, generation_id, status, updated_at DESC)`, and partial
  `(scope_id, generation_id) WHERE status IN ('dead_letter', 'failed')`.
- **Two-phase archival prevents the `READ COMMITTED` enqueue race:** A single-tx
  `DELETE` + `INSERT` lets a concurrent `Enqueue` see `NOT EXISTS (history)`,
  wait on the active `DELETE`, and insert a duplicate after commit. Archival
  therefore runs in two transactions:
  1. **Phase 1 (Copy):** Serialize archivers under
     `pg_advisory_xact_lock(hashtextextended('eshu.fact_work_items_archive_phase1', 0))`
     and run `INSERT INTO fact_work_items_history (...) SELECT ... FROM
     fact_work_items w WHERE ... AND NOT EXISTS (SELECT 1 FROM
     fact_work_items_history h WHERE h.work_item_id = w.work_item_id)` for a
     bounded batch past the grace window, stamping `archived_at` and recording
     `work_item_id`, `updated_at`, and commit `xid8`. (`ON CONFLICT DO NOTHING`
     on `(archived_at, work_item_id)` cannot deduplicate concurrent archivers
     with distinct timestamps.)
  2. **Phase 2 (Prune):** Once `phase1_xid` is strictly older (`xid8`) than the
     oldest non-null `backend_xmin`/`backend_xid` in `pg_stat_activity`
     (excluding self) and `transaction` in `pg_prepared_xacts` (`NULL` from both
     passes; `pg_replication_slots` `xmin`/`catalog_xmin` pin read-only
     standbys/decoders that cannot execute primary `Enqueue` writes), delete the
     batch from `fact_work_items` with `FOR UPDATE SKIP LOCKED`, re-checking
     terminal `status` and `updated_at = $expected`.
     `pg_snapshot_xmin(pg_current_snapshot())` is unsafe: it ignores open
     `READ COMMITTED` virtual transactions whose `NOT EXISTS (history)` runs
     before `GetCurrentTransactionId()` (live PG18 Exp 5: `backend_xmin = 4399`
     with `pg_current_xact_id_if_assigned() IS NULL`, Phase 1 `xid8 = 4399`,
     `pg_snapshot_xmin = 4401`, so `'4399'::xid8 < '4401'::xid8` falsely
     evaluated `TRUE`).
- **Enqueue idempotency:** `enqueueReducerBatchPrefix`/`enqueueReducerBatchSuffix`
  (`go/internal/storage/postgres/reducer_queue.go`) and
  `enqueueProjectorWorkQuery`
  (`go/internal/storage/postgres/projector_queue_sql.go`) guard inserts with
  `WHERE NOT EXISTS (SELECT 1 FROM fact_work_items_history h WHERE h.work_item_id = v.work_item_id)`
  while keeping `ON CONFLICT (work_item_id) DO NOTHING` on `fact_work_items`.

#### Atomic reopen/replay promotion and query-surface contracts

Repo-wide census (`rg -n --glob '!**/*_test.go' '(UPDATE|INSERT\s+INTO|DELETE\s+FROM)\s+fact_work_items\b' go/`,
verified at `7ae0f7a8b3`, zero unlisted terminal write sites): every reopen or
replay promotion acquires the shared per-scope advisory lock
(`ReducerWorkItemScopeFenceLockNamespace`, ordered by `scope_id COLLATE "C"`),
locks and deletes matching history rows in ascending `work_item_id COLLATE "C"`
order (Lock-Order Rule L1), and upserts into `fact_work_items` via
`ON CONFLICT (work_item_id) DO UPDATE`, preserving `EvalPlanQual` status
rechecks. Every terminal read probe unions active + history (deduplicated on
`work_item_id`):

| Caller / surface | Verified file anchor | Stage 2 cross-table behavior |
| --- | --- | --- |
| `ReopenSucceeded`, `ReplayDomain`, `ReopenSucceededBatch`, `ReopenSucceededReducerWorkItems` | `reducer_queue_replay_schedule.go`, `reducer_queue_replay.go`, `ingestion_reopen_correlation.go` | Shared scope fence + ordered `COLLATE "C"` promote from history or in-place reopen (`ReopenSucceededReducerSetClause`, `EvalPlanQual`, `wake.NotifyReducerDomains`). |
| Cross-scope fanout, holder reopen, catalog retrigger, digest replay, retouch | `scope/completion/fanout.go` (`FanoutCrossScopeCompletionQuery`), `supply_chain_impact_fanout_reopen.go`, `service_catalog_runtime_retrigger.go`, `reducer_queue_digest_replay.go`, `reducer_queue_retouch.go` | Atomic `COLLATE "C"` promote of archived `succeeded` (plus eligible `dead_letter`/`failed` for supply-chain fanout and retouch) alongside active updates. |
| Completion wake, resolved-edge wake, drift trigger, projector recovery replay | `relationship_store_completion_wake.go`, `relationship_store_resolved.go`, `drift_runtime_trigger.go`, `projector_queue_recovery_replay.go` | Atomic promote of archived `succeeded`/`dead_letter`/`failed` rows while preserving `ScopeReplayFloorCTE` and recovery guards. |
| Activation wake (`wakeQuery`) | `activation/sql.go`, `activation/finalize.go` | Atomic `COLLATE "C"` promote of archived `dead_letter` `deployment_mapping` rows to `pending` (`attempt_count = 0`) alongside active updates so producer-activation settle never stalls. |
| `scheduleWorkloadMaterializationFencedReplayQuery` | `go/internal/storage/postgres/reducer_queue_ack.go` | Locks active row first; if absent, checks `fact_work_items_history` and promotes only when `repo_dependency_readiness_fence` differs (`#10972`). |
| `recoverWedgedActiveGenerationsQuery`, zombie heal, freshness reproject | `generation_liveness_sql.go`, `projector_queue_zombie_heal.go`, `generation_freshness_reproject.go` | Backlog `NOT EXISTS` and budget `MAX` reads cover active + history; canonical-projector upserts delete archived rows and carry `attempt_count`, `replay_attempt_baseline`, `liveness_recovery_attempts`, and reopen counters (`#11185`). |
| `RecoveryStore.ReplayFailedWorkItems`, `poison.RecoverDeadLettersQuery` | `recovery.go`, `poison/liveness_sql.go` | Bounded `COLLATE "C"` promote of `dead_letter`/`failed` across active + history; preserves `#7130` fence, `ExcludeFailureClasses`, `Limit`, `poison_recovery_attempts`, `container_image_identity_v2/v3` latch, projector `GREATEST(attempt_count, 1)`, and `#11615` telemetry. |
| Generation-supersede, retention sweep, rebuild reset | `projector_queue_marker_fence_sql.go`, `projector_queue_claim_sql.go`, `reducer_generation_filter_sql.go`, `generation_retention_chunk_query.go`, `rebuild/reset/reset.go` | Mark archived `dead_letter`/`failed` rows `superseded` on stale-generation retirement (and clear history on full rebuild reset) so stale failures never leak. |
| Terminal read probes, floored listings, admin pre-reads | `backfill/reopen_sql.go`, `reducer_waiting_store.go`, `generation_lifecycle_sql.go`, `reducer_queue_batch_query.go`, `query/admin/store/unsafe_replay.go` | Read active + history (deduplicated by `work_item_id`) for floored reopen listings, producer-terminal probes, lifecycle counts, `projector_done` gates, and unsafe-target pre-reads. |
| `QueueObserverStore` | `go/internal/storage/postgres/queue_observer.go` | Reads only hot `fact_work_items` (every depth/age query filters active statuses). |
| `StatusStore`, `activeWorkSummaryQuery` | `go/internal/storage/postgres/status.go`, `status_active_work_summary.go` | Active `backlog`/`blockage`/live counts stay on `fact_work_items`; `fact_work_history_counts`, `succeeded_count`, `total_count`, and `latestQueueFailureSelect` fold active + active-generation history (`#7009`). |

#### `eshu-api` / `go/coreserve` admin manifest alignment (`eshu-hq/eshu-api#69`)

Admin routes in `go/internal/query/admin/store/` (`postgres.go`, `queries.go`, `reader.go`,
`replay.go`, `reopen.go`, `deadletters.go`, `unsafe_replay.go`) run under
least-privilege roles in `go/internal/core/admin/mutation/` (re-exported by
`go/coreserve/` `mutation.go`, `reader.go`). Every affected operation updates
SQL and grants together:

- `dead_letter` (`go/internal/core/admin/mutation/dead_letter.go`): column `SELECT`/`UPDATE` on `fact_work_items_history` for archived `failed`/`dead_letter` rows.
- `skip` (`go/internal/core/admin/mutation/skip.go`): column `SELECT`/`UPDATE` on `fact_work_items_history` if legacy archived `failed` rows remain skippable; else active-only.
- `reopen` (`go/internal/core/admin/mutation/reopen.go`): column `INSERT` on `fact_work_items` + column `SELECT` and table `DELETE` on `fact_work_items_history`.
- `replay` (`go/internal/core/admin/mutation/replay.go`): column `INSERT` on `fact_work_items` + column `SELECT` and table `DELETE` on `fact_work_items_history` (preserving `fact_replay_events` audit insert and `#7130` fence).
- `refinalize` (`go/internal/core/admin/mutation/refinalize.go`, shared with `recover_generations`): keeps table `DELETE` on `fact_work_items` strictly for `succeeded`-reducer cleanup (`LOCK TABLE` removed in `#12937`); adds column `SELECT` + table `DELETE` on `fact_work_items_history`.
- `repository_retirements` (`go/internal/core/admin/mutation/repository_retirements.go`): no table `DELETE` on `fact_work_items` (dropped in `#12937` with the move to `FOR NO KEY UPDATE` row locks + per-scope advisory locks); adds column `SELECT`/`UPDATE` on `fact_work_items_history` (plus table `DELETE` if purge removes archived rows).
- Admin read surface (`go/internal/query/admin/store/reader.go`, `ListWorkItems`, `ListReplayEvents`, `go/coreserve/`): `ListWorkItems` unions active + bounded history (deduplicated on `work_item_id`); read-only manifests gain column `SELECT` on `fact_work_items_history`.

### 4. Bar #4 PG18 diagnostic results, post-Stage-5 pivots, and proof plan

**Bar #4 FAILED — DO NOT LOWER THE TARGETS (`> 90%` shared-buffer reduction,
`< 15 ms` median/p95).** Stage 2 DDL remains **DEFERRED**; revisit only if the
sole remaining external gate (Bar #1 QA `pg_stat_statements` reset/soak + Pivot
#2 heap-bloat census) confirms it is warranted.

- **QA standby ground truth (`2026-12-15`):** `133,008` rows (`2,882 MB` total:
  `660 MB` heap / `84,458` pages for `193 MB` live tuple data = `~3.4x` heap
  bloat; `1,817 MB` across `13` indexes); `6,113` active reducer rows (`4,906`
  pending, `1,178` retrying, `29` claimed) across `4,509` heap pages (`~1.36`
  rows/page) and `0` active projector rows; `jit = on`
  (`jit_above_cost = 100000`, `jit_optimize_above_cost = 500000`).
- **Exp 1–4 controlled PG18 diagnostic matrix (historical pre-Stage-5
  provenance, all 13 live QA indexes, verbatim pre-Stage-5 claim SQL):**
  - **Exp 4** (QA `(stage, status)` + `50p/10c` projector burst + `4,695`-page
    active scatter -> `710`-page split): `ClaimBatch` `26,260 -> 3,998` buffers
    (`84.8%`, misses `> 90%`) and `70.65 -> 56.30 ms` (misses `< 15 ms` — ~80%
    from redundant active scans + whole-backlog `Sort`/`WindowAgg` over `~6,100`
    active rows, invariant to archival); `Claim` `12,840 -> 1,896` buffers
    (`85.2%`) and `23.91 -> 16.79 ms`; `ProjectorClaim` `5,824 -> 5,957` buffers
    (`-2.3%`) and `226.78 -> 5.29 ms` (`43x` faster, avoiding a `21,187 x 50`
    Nested Loop + `+114.4 ms` JIT).
  - **Exp 1** (`1,200p/280c` projector burst): `ProjectorClaim` split regressed
    `606 -> 2,004 ms` when accurate split cost (`1,495,371`) crossed
    `jit_optimize_above_cost = 500,000` (`JIT Total = 1,646.8 ms` = `82.5%`;
    non-JIT fell `483.5 -> 348.1 ms`).
  - **Exp 2:** adding the 4 missing partial indexes (`043`, `378`, `433`, `483`)
    changed results by `< 0.2%`.

**Pivot status at `HEAD=7ae0f7a8b3`:**

| Pivot | Status | Merged PR / SHA and live PG 18.7 measurement |
| --- | --- | --- |
| **#1** Hoist `live_projector_leases` + `projector_source_inflight` | **MERGED** | `#13026` (`906cb58ce7`): hoisted live leases and per-source tally once in `claimProjectorWorkQuery` (`projector_queue_claim_sql.go`, `projector_queue_claim_pool_sql.go`), eliminating three repeated correlated probes. |
| **#1b** Collapse `oldest_ready_projector_work` subplan | **MERGED** | `#13028` (`442b808191`): single-pass `projector_pool_work`, hold-floor CTEs, and `DISTINCT ON (scope_id)` — `414.26 ms -> 7.03 ms` (`58.9x`), `-96.5%` shared hits, `330 -> 0` JIT funcs on active-only `1,200p/280c`, eliminating the Exp 1 JIT crossing. |
| **#1c** Anchor `supersedable_projector_generations` sweep | **MERGED** | `#13031` (`7ae0f7a8b3`): nested `EXISTS` on `scope_generations_scope_latest_lookup_idx` — `166.87 ms -> 30.46 ms` (`5.48x`) and `419,340 -> 15,417` shared hits (`-96.3%`) on `1,200p/280c` `100k`-terminal; `10.81 ms -> 1.53 ms` (`-95.4%` hits) on `50p/10c` `100k`-terminal. |
| **#3** Cut `ClaimBatch` floor, drop `LOCK TABLE EXCLUSIVE`, unify registries | **MERGED** | `#12937` (`0d92befd39`), `#12959` (`c2145975e0`), `#12968` (`10c3872431`), `#13025` (`4dcf797c80`, closed `#12919`), alongside `#13019` (`03450baa94`, closed `#12918`, migration `529`). |
| **#2 + Bar #1** QA `pg_stat_statements` reset/soak + heap-bloat census | **OPEN (sole gate)** | Measure isolated post-Stage-5 QA soak and `~3.4x` heap bloat (`660 MB` heap vs `193 MB` live rows) before revisiting Stage 2 DDL. |

If Stage 2 is revisited after Bar #1 + Pivot #2, a disposable PostgreSQL 18
proof suite must still pass both gates on post-Stage-5 SQL:

1. **Live PG18 `EXPLAIN (ANALYZE, BUFFERS)` performance gate** on a QA-shaped
   corpus (`~133,585` rows: `95%` terminal in `fact_work_items_history`, `5%`
   active in `fact_work_items`): `< 15 ms` claim `p95` across lanes and `> 90%`
   shared-buffer hit reduction on `ClaimBatch` and single-claim hot queries.
2. **Live PG18 `EvalPlanQual` + `-race` contention matrix** (zero `40P01`
   deadlocks, zero duplicate executions, zero duplicate live leases):
   - Concurrent `Enqueue` / `EnqueueBatch` vs two-phase archival (Phase 1 copy
     and Phase 2 prune across active-snapshot overlap);
   - Concurrent `ClaimBatch` and expired-lease reclaim vs terminal archival;
   - Concurrent `ReopenSucceeded`, `ReopenSucceededBatch`,
     `FanoutCrossScopeCompletionQuery`, holder reopen, catalog retrigger,
     digest replay, retouch, completion wake, and activation wake
     (`activation/sql.go`) vs Phase 1/Phase 2 archival;
   - Concurrent `RecoveryStore.ReplayFailedWorkItems`,
     `poison.RecoverDeadLettersQuery`, and admin `replay` vs archival
     (Lock-Order Rule L1 `COLLATE "C"`), plus floored reopen listings
     (`backfill/reopen_sql.go`) and unsafe-target pre-reads
     (`query/admin/store/unsafe_replay.go`);
   - `recoverWedgedActiveGenerationsQuery`, zombie heal
     (`projector_queue_zombie_heal.go`), and freshness reproject
     (`generation_freshness_reproject.go`) after archival of the canonical
     projector row (atomic history delete, zero duplicates, preserved counters);
   - Migration-188 single-FK `DROP CONSTRAINT` under concurrent queue writes and
     child fingerprint inserts (`lock_timeout`, `55P03` retry, zero `40P01`,
     zero-lock re-run no-op);
   - Concurrent `scheduleWorkloadMaterializationFencedReplayQuery` vs in-flight
     ACK and archival;
   - Concurrent `repository_retirements` per-scope row + advisory fence
     (`fenceLockWorkItemsQuery` + `ReducerWorkItemScopeFenceLockNamespace`) vs
     active claims, history promotions, and archival;
   - Concurrent `refinalize` per-scope row + advisory fence
     (`AcquireReducerClaimFence` + `ReducerWorkItemScopeFenceLockNamespace`) vs
     active claims and history promotions;
   - Monthly `ATTACH PARTITION` / `DETACH PARTITION CONCURRENTLY` / `DROP TABLE`
     retention vs active claims, `ListWorkItems`, and orphan fingerprint sweep.

## Consequences

### Good
- Hot `fact_work_items` heap/indexes shrink ~95% in steady state, aligning
  claim buffer reads with active queue depth.
- All 3 live cross-scope triggers and both per-scope row + advisory fences
  (`repository_retirements`, `refinalize`, with zero `LOCK TABLE ... EXCLUSIVE`)
  stay intact; `fact_work_item_leases` and the 4 obsolete `088`/`096` triggers
  are already retired (`529`).
- Cold retention shifts to lock-free monthly `DETACH PARTITION CONCURRENTLY` +
  `DROP TABLE`; `QueueObserverStore` reads only the hot table.

### Bad
- Enqueue, reopen, replay, recovery, liveness, status, and admin paths become
  cross-table aware (Lock-Order Rule L1, shared scope-advisory lock on
  promotions, and overlap deduplication).
- Decoupling 6 FKs moves fingerprint cleanup to app code + orphan sweep;
  `eshu-api` / `go/coreserve` role manifests require coordinated rollout.

## Implementation plan (Stage 2 follow-up, DEFERRED)

- **Pre-gates:** (1) Bar #1 + Pivot #2 (sole external gate): reset QA
  `pg_stat_statements`, run isolated post-Stage-5 soak + heap-bloat census;
  (2) Bar #4: re-run PG18 theory shim + `-race` 10-case matrix on post-Stage-5
  SQL only if that gate confirms Stage 2 is warranted.
- **Migrations (`go/internal/storage/postgres/migrations/`):**
  `fact_work_items_history` partitioned parent + monthly manager, app-level
  fingerprint cleanup + orphan census, 6 isolated lock-bounded FK-drop
  migrations (no `fact_work_item_leases` FK remains after `529`).
- **Stores (`go/internal/storage/postgres/`, `go/internal/query/admin/store/`,
  `go/internal/core/admin/mutation/`, `go/coreserve/`):** Flagged two-phase
  archival sweeper, enqueue `NOT EXISTS` guard, atomic promotion CTEs with
  shared `ReducerWorkItemScopeFenceLockNamespace` locks, updated
  `StatusStore`/`activeWorkSummaryQuery`/`ListWorkItems`, and role-grant proofs.
- **Telemetry:** Archive batch counts, Phase 1/2 lag and `xmin`-wait skips,
  promotions by requeue reason, orphan census counts, partition detach/drop.

## Acceptance criteria

- [ ] Bar #1 isolated post-Stage-5 QA soak + Pivot #2 heap-bloat census (sole
      remaining external gate) confirm Stage 2 is warranted after
      `pg_stat_statements` reset.
- [ ] Bar #4 PG18 `EXPLAIN (ANALYZE, BUFFERS)` proof demonstrates `< 15 ms`
      claim `p95` and `> 90%` buffer-hit reduction on a `95%` terminal corpus
      (**historically FAILED in Exp 1–4; targets not lowered; Stage 2 DEFERRED
      while Pivots #1, #1b, #1c, #3 are merged on `main`**).
- [ ] Bar #4 PG18 `-race` contention matrix passes all 10 scenarios with zero
      `40P01` deadlocks, zero duplicate executions, and zero duplicate live
      leases.
- [ ] All 6 remaining `ON DELETE CASCADE` FKs decouple via lock-bounded
      migrations with zero cascade loss of `fact_replay_events` or reopen
      fingerprints (`fact_work_item_leases` already dropped in `529`).
- [ ] All 3 live cross-scope triggers on `fact_work_items` pass mixed-version
      rolling-upgrade proofs, runtime `LOCK TABLE fact_work_items IN EXCLUSIVE
      MODE` remains at `0` callers (`sqlguard`), and both per-scope row +
      advisory fences (`repository_retirements`, `refinalize`) fence history
      promotions cleanly.
- [ ] Every affected `go/coreserve` / `go/internal/core/admin/mutation/`
      least-privilege role manifest passes live Postgres role-grant proofs.

<details>
<summary>Evidence and measurements</summary>

- QA standby (`2026-12-15`) & pre-Stage-5 PG18 Exp 1–5 provenance: `133,008`
  rows (`660 MB` heap / `84,458` pages for `193 MB` live = `~3.4x` bloat;
  `1,817 MB` / `13` indexes), `6,113` active reducer rows across `4,509` pages
  (`0` active projector); Exp 4 `ClaimBatch` `26,260 -> 3,998` (`84.8%`) /
  `70.65 -> 56.30 ms`, `Claim` `12,840 -> 1,896` (`85.2%`) / `23.91 -> 16.79 ms`,
  `ProjectorClaim` `5,824 -> 5,957` / `226.78 -> 5.29 ms`; Exp 1 `ProjectorClaim`
  `606 -> 2,004 ms` (`1,646.8 ms` JIT; non-JIT `483.5 -> 348.1 ms`); Exp 2
  `< 0.2%`; Exp 5 `pg_snapshot_xmin` falsification (`backend_xmin = 4399`,
  `pg_snapshot_xmin = 4401`).
- Shipped post-Stage-5 commits verified on `main` (`7ae0f7a8b3`): `#13019`
  (`03450baa94`, `#12918` closed, migration `529` after `#12944` `90ba976df3`);
  `#12937` (`0d92befd39`), `#12959` (`c2145975e0`), `#12968` (`10c3872431`),
  `#13025` (`4dcf797c80`, `#12919` closed); `#13026` (`906cb58ce7`, Pivot #1);
  `#13028` (`442b808191`, Pivot #1b: `414.26 -> 7.03 ms` / `58.9x`, `-96.5%`
  hits, `330 -> 0` JIT funcs on active-only `1,200p/280c`); `#13031`
  (`7ae0f7a8b3`, Pivot #1c: `166.87 -> 30.46 ms` / `5.48x`, `419,340 -> 15,417`
  hits `-96.3%` on `1,200p/280c` `100k`-terminal; `10.81 -> 1.53 ms` / `-95.4%`
  hits on `50p/10c` `100k`-terminal).
- Live inventories verified at `7ae0f7a8b3`:
  - Writes: `rg -n --glob '!**/*_test.go' '(UPDATE|INSERT\s+INTO|DELETE\s+FROM)\s+fact_work_items\b' go/` (zero unlisted terminal write sites).
  - Inbound FKs (`6` live `ON DELETE CASCADE`): `006`, `193`, `317`, `318`,
    `321` (2 tables); `322` (`fact_work_item_leases`) dropped by `529`.
  - Live triggers (`3`): `fact_work_items_enforce_cross_scope_required_replay`
    (`093`/`365`), `fact_work_items_cross_scope_completion`
    (`093`/`112`/`120`/`465`),
    `fact_work_items_enforce_cross_scope_interest_unbounded` (`382`).
  - Runtime `LOCK TABLE fact_work_items IN EXCLUSIVE MODE`: `0` callers in
    `go/`, pinned by `go/internal/storage/postgres/sqlguard/lock_table_test.go`;
    per-scope fences in `repository_retirements_fence_sql.go`,
    `repository_retirements_fence_attempt.go`, `rebuild/reset/claim_fence.go`,
    `lock/reducer_scope_fence.go`; grants in
    `core/admin/mutation/repository_retirements.go` (no `fact_work_items`
    `DELETE`) and `core/admin/mutation/refinalize.go` (`DELETE` retained for
    `succeeded`-reducer cleanup only).

</details>
