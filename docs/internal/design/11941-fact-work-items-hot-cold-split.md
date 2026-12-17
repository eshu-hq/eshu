# Split fact_work_items into active queue and partitioned history (#11941)

Status: Proposed — **Stage 2 DDL DEFERRED (Bar #4 FAILED in live PG18 diagnostic testing;
do not lower targets).** Design record under #11941; does not execute schema
migration, DDL changes, or production cutover.

**Split `fact_work_items` into a small hot active table (retaining all live
claim paths, `fact_work_item_leases`, and all 7 live triggers) and a monthly
`RANGE (archived_at)`-partitioned `fact_work_items_history` archive for
terminal rows (`succeeded`, `superseded`, `dead_letter`, legacy `failed`),
using lock-bounded decoupling of the 6 non-lease `ON DELETE CASCADE` foreign
keys, two-phase MVCC-safe archival, atomic Lock-Order Rule L1 reopen/replay
promotion, and aligned `eshu-api` / `go/coreserve` least-privilege role
manifests. Stage 2 DDL remains DEFERRED: Bar #4 failed its `> 90%` buffer and
`< 15 ms` latency targets on QA-shaped PG18 corpora; revisit the hot/cold split
only after Bar #1 (`pg_stat_statements` reset and isolated post-Stage-1 soak),
active-backlog claim-floor reduction, and the heap-bloat census complete.**

## Context

`fact_work_items` (`go/internal/storage/postgres/migrations/005_fact_work_items.sql`)
holds every projector and reducer work item in a single unpartitioned relation.
Terminal rows remain in the hot queue table until generation retention prunes
their `scope_generations` parent, so hot claim, heartbeat, and observer scans
traverse index trees dominated by cold history.

Measured QA environment telemetry from `2026-12-14` quantifies the pressure:

- **Row and storage skew:** `fact_work_items` holds `133,585` rows, of which
  `95.0%` are terminal (`111,677` `succeeded`, `14,868` `superseded`, `360`
  `dead_letter`) and only `5.0%` are active (`pending`, `claimed`, `running`,
  `retrying`). Total relation size is `2,882 MB` (`660 MB` heap, `1,817 MB`
  indexes — a `2.75x` index-to-heap ratio — and `405 MB` TOAST and relation
  overhead) despite `1,592` healthy autovacuum runs.
- **Claim tail latency:** Observed `1h` claim `p95` sits at `104–865 ms` across
  lanes (`7–58x` above the `< 15 ms` claim target).
- **Bar #1 soak gate:** Stage 1 shipped materialized `domain_readiness_gates`
  (migrations `415_domain_readiness_gates.sql` and
  `416_domain_readiness_gates_backfill.sql`) and `LISTEN`/`NOTIFY` push-wake
  (`go/internal/storage/postgres/wake/listener.go`). Because
  `pg_stat_statements` `stats_reset` (`2026-11-26`) predates Stage 1, the
  isolated post-Stage-1 buffer-hit delta is not yet measured; Bar #1 remains an
  explicit precondition before any Stage 2 DDL executes.
- **Admin API ownership settled:** `eshu-hq/eshu-api#69` closed `2026-12-07`,
  anchoring the operator mutation and read contracts in `go/coreserve/`
  (`mutation.go`, `reader.go`), `go/internal/core/admin/mutation/`, and
  `go/internal/query/admin/store/`.

## Options

| Option | Cost and operational risk | Verdict |
| --- | --- | --- |
| Keep single-table `fact_work_items` with more partial indexes | Zero migration work; terminal rows still bloat heap, primary key, `fact_work_items_scope_generation_idx`, `fact_work_items_generation_idx`, and cross-scope source indexes, leaving `2.75x` index-to-heap amplification intact. | Rejected if Bar #1 soak still exceeds `< 15 ms` claim `p95`. |
| Partition `fact_work_items` in place by `LIST (status)` | Every status transition (`pending -> claimed -> succeeded`) triggers PostgreSQL cross-partition row movement (`DELETE` + `INSERT` across leaves), breaks `PRIMARY KEY (work_item_id)` uniqueness without `(status, work_item_id)`, and requires full-table shadow swap under `ACCESS EXCLUSIVE`. | Rejected — high write amplification and PK breakage on every claim/ACK. |
| Archive terminal rows directly inside worker `Ack`/`Fail` | Coupling archival to worker `UPDATE` bypasses or complicates rolling-upgrade `BEFORE`/`AFTER UPDATE` triggers (`093`, `096`, `365`, `382`, `465`) and adds `fact_work_items_history` write latency and lock ordering to the hot ACK path. | Rejected — unsafe under mixed-version rolling upgrades. |
| **Hot active `fact_work_items` + monthly `RANGE (archived_at)` `fact_work_items_history` via two-phase sweeper** | Decouples 6 non-lease FKs, adds bounded cross-table checks on enqueue/reopen/admin paths, and updates `coreserve` manifests. Keeps active heap and indexes ~20x smaller, preserves all 7 triggers and `fact_work_item_leases` on active rows, and expires cold history via `DETACH PARTITION CONCURRENTLY` + `DROP TABLE`. | **Chosen (gated by Bar #1 and Bar #4).** |

```mermaid
flowchart TD
    Enq["Enqueue / EnqueueBatch"] --> Guard{"Exists in active or history?"}
    Guard -->|yes| Skip["No-op (idempotent)"]
    Guard -->|no| Active["fact_work_items (hot active + 7 triggers + leases FK)"]
    Active --> Claim["Claim / Heartbeat / Ack / Fail (in-place UPDATE)"]
    Claim -->|committed terminal + grace elapsed| Copy["Phase 1: INSERT INTO fact_work_items_history"]
    Copy --> Wait["Wait older snapshots (xmin barrier)"]
    Wait --> Prune["Phase 2: DELETE FROM fact_work_items (SKIP LOCKED)"]
    Prune --> Hist["fact_work_items_history (RANGE archived_at monthly leaves)"]
    Hist -->|Reopen / Replay / Poison| Promo["Atomic CTE: DELETE history + UPSERT active"]
    Promo --> Active
    Hist -->|retention horizon| Drop["DETACH PARTITION CONCURRENTLY + DROP TABLE"]
```

## Decision

### 1. Rolling-safe FK decoupling and retention lifecycle

`fact_work_items(work_item_id)` currently has **7** inbound `ON DELETE CASCADE`
foreign keys (verified at HEAD):

| # | Child table | Migration | Stage 2 disposition |
| --- | --- | --- | --- |
| 1 | `fact_replay_events` | `006_fact_work_item_audit.sql` | Decouple `work_item_id` FK; retain `scope_id`/`generation_id` FKs. |
| 2 | `deployable_unit_reopen_fingerprints` | `193_deployable_unit_reopen_fingerprints.sql` | Decouple FK; explicit retire/prune + orphan sweep. |
| 3 | `aws_drift_reopen_fingerprints` | `317_aws_drift_reopen_fingerprints.sql` | Decouple FK; explicit retire/prune + orphan sweep. |
| 4 | `container_identity_reopen_epochs` | `318_container_identity_reopen_epochs.sql` | Decouple FK; explicit retire/prune + orphan sweep. |
| 5 | `workload_materialization_reopen_fingerprints` | `321_corpus_narrow_fingerprints.sql` | Decouple FK; explicit retire/prune + orphan sweep. |
| 6 | `service_catalog_correlation_reopen_fingerprints` | `321_corpus_narrow_fingerprints.sql` | Decouple FK; explicit retire/prune + orphan sweep. |
| 7 | `fact_work_item_leases` | `322_fact_work_item_leases.sql` | **Keep FK anchored ONLY to active `fact_work_items`.** |

`fact_work_item_leases` remains anchored to active `fact_work_items` because
terminal rows hold no live leases (worker ACK, fail, supersede, and retirement
paths clear lease mirror rows atomically on terminal transition).

Leaving any of the 6 non-lease `ON DELETE CASCADE` FKs attached when archival
deletes a terminal row from `fact_work_items` would silently cascade-delete
replay audit history (`fact_replay_events`) and changed-evidence reopen
fingerprints (causing fleet-wide false reopens). Unlike FK creation (which takes
`SHARE ROW EXCLUSIVE` on `fact_work_items`), `ALTER TABLE <child> DROP CONSTRAINT`
acquires `ACCESS EXCLUSIVE` on **both** the child table and `fact_work_items`. A
plain `ALTER` locks the child table first and waits on `fact_work_items`,
deadlocking live writers (`40P01`, non-retried) or queuing `ACCESS EXCLUSIVE`
behind long writers and stalling claims (documented by migration
`188_relationship_reference_candidate_keys_drop_fact_fk.sql`). Decoupling
therefore executes in three phases:

1. **Phase A (App-level lifecycle + orphan census):** Deploy explicit cleanup of
   the 5 fingerprint tables on scope retirement and generation deletion (never
   on archival), plus a read-only orphan census counting child rows whose
   `work_item_id` appears in neither `fact_work_items` nor
   `fact_work_items_history` (and verifying `fact_replay_events` against
   `scope_generations`).
2. **Phase B (Migration-188 lock-order single-FK drops):** Drop the 6
   `work_item_id` FK constraints in 6 separate migrations (one constraint per
   migration, never mixed with bulk DML), adopting the migration `188` pattern:
   query `pg_constraint` first so re-runs take zero locks; acquire
   `LOCK TABLE fact_work_items IN ACCESS EXCLUSIVE MODE` first (bounded by the
   runner's `lock_timeout`); acquire `LOCK TABLE <child> IN ACCESS EXCLUSIVE MODE NOWAIT`
   second (failing fast with `55P03` for runner retry instead of holding
   `fact_work_items` while waiting); then execute
   `ALTER TABLE <child> DROP CONSTRAINT IF EXISTS <conname>`. Archival stays
   disabled behind a feature gate until all 6 FKs are absent on the target DB.
3. **Phase C (`scope_generations` / `generation_retention` + partition drop):**
   - Active `fact_work_items` keeps `REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE`,
     `REFERENCES scope_generations(generation_id) ON DELETE CASCADE`
     (`005_fact_work_items.sql`), and `fact_work_items_generation_idx`
     (`294_fact_work_items_generation_idx.sql`, `#10525`). Consequently,
     `lockPrunedGenerationWorkItemsQuery`
     (`go/internal/storage/postgres/generation_retention_sql.go`) and
     `GenerationRetentionPhaseDeleteGenerations`
     (`go/internal/storage/postgres/generation_retention.go`) continue to lock
     and cascade-delete only the tiny active slice in `work_item_id COLLATE "C"`
     order.
   - `fact_work_items_history` carries **no** FK to `scope_generations` or
     `ingestion_scopes` (a cascade FK on a partitioned history table would force
     cross-partition cascade scans on every retention batch and block lock-free
     partition detach). Cold history expires exclusively by pre-creating future
     monthly leaves (`fact_work_items_history_YYYY_MM`) and retiring expired
     months with `ALTER TABLE fact_work_items_history DETACH PARTITION ... CONCURRENTLY`
     followed by `DROP TABLE`.
   - A bounded background orphan sweep deletes stale rows from the 5 fingerprint
     tables whose `work_item_id` is absent from both `fact_work_items` and
     `fact_work_items_history` (with a safety age floor). `fact_replay_events`
     retains its `scope_id` and `generation_id` `ON DELETE CASCADE` FKs from
     `006_fact_work_item_audit.sql`, so generation retention continues to prune
     audit rows cleanly without scanning `fact_work_items_history`.

### 2. Rolling mixed-version trigger and table-lock safety

`fact_work_items` carries **7** live triggers (verified at HEAD; `088` already
dropped `fact_work_items_container_image_identity_ack_guard`):

1. `fact_work_items_container_image_identity_claim_epoch_advance`
   (`BEFORE UPDATE OF last_attempt_at, container_image_identity_claim_epoch`,
   `088_container_image_identity_cutover_guard.sql`,
   `schema_container_image_identity_claim_epoch.go`)
2. `fact_work_items_require_provenance_edge_identity_insert`
   (`BEFORE INSERT`, `096_provenance_edge_identity_upgrade_seed.sql`)
3. `fact_work_items_require_provenance_edge_identity_update`
   (`BEFORE UPDATE OF status, domain, stage`,
   `096_provenance_edge_identity_upgrade_seed.sql`)
4. `fact_work_items_enforce_provenance_edge_identity_upgrade`
   (`BEFORE UPDATE OF status`, `096_provenance_edge_identity_upgrade_seed.sql`)
5. `fact_work_items_enforce_cross_scope_required_replay`
   (`BEFORE UPDATE OF status`, `093_cross_scope_completion_queue.sql`,
   function converged by `365_cross_scope_ack_trigger_requeue_reason.sql`)
6. `fact_work_items_cross_scope_completion`
   (`AFTER UPDATE OF status`, `093_cross_scope_completion_queue.sql`,
   converged by `112_value_flow_refresh_producer_domains.sql`,
   `120_value_flow_refresh_code_function_summary_producer.sql`, and
   `465_cloudflare_cross_scope_completion_producers.sql`)
7. `fact_work_items_enforce_cross_scope_interest_unbounded`
   (`BEFORE UPDATE`, `382_cross_scope_completion_semantic_targeting.sql`)

**Mixed-version trigger invariant:** All 7 triggers remain intact on active
`fact_work_items` and are **not** installed on `fact_work_items_history`.
Workers continue to execute claims, heartbeats, ACKs, and failures in place on
`fact_work_items`, so every rolling-upgrade capability guard fires in PostgreSQL
alphabetical trigger order (`enforce_cross_scope_interest_unbounded` ->
`enforce_cross_scope_required_replay` -> `enforce_provenance_edge_identity_upgrade`
-> `cross_scope_completion`) before a row can commit as terminal. The archival
sweeper selects only rows that have **already committed** with
`status IN ('succeeded', 'superseded', 'dead_letter', 'failed')`,
`cross_scope_replay_required = FALSE`,
`provenance_edge_identity_upgrade_required = FALSE`, and `updated_at` older than
a bounded grace interval. Promoting a history row back to `fact_work_items` via
`INSERT` fires `fact_work_items_require_provenance_edge_identity_insert` and
re-applies `container_image_identity_v2/v3_authorized_status` identically to an
in-place reopen.

**Both `LOCK TABLE fact_work_items IN EXCLUSIVE MODE` callers remain the single
lock root:**

1. **Repository retirements phase-1 fence**
   (`fenceLockTableQuery` in
   `go/internal/storage/postgres/repository_retirements_fence_sql.go`,
   authorized by the table-level `DELETE` grant in `retirementScopeGrants` at
   `go/internal/core/admin/mutation/repository_retirements.go`):
   - Every reopen or replay promotion from `fact_work_items_history` must
     `INSERT` into `fact_work_items` (requiring `ROW EXCLUSIVE` on
     `fact_work_items`), so `LOCK TABLE fact_work_items IN EXCLUSIVE MODE`
     continues to fence both new claims and history-to-active promotions
     without taking a second table lock on `fact_work_items_history`.
   - Under that lock, `fencePrecheckReducerRowsQuery`,
     `fenceReducerRowCountQuery`, `fenceUnderLockReducerRowsQuery`, and
     `fenceMarkReducerRowsQuery` cover both active `fact_work_items` and
     archived `dead_letter`/`failed` reducer rows in `fact_work_items_history`
     (folding `priorFailureWorkSQL` into `failure_details` when marking rows
     `superseded`).
2. **Refinalize / rebuild reset reducer claim fence**
   (`refinalizeReducerClaimFenceQuery`, `AcquireReducerClaimFence`, and
   `AcquireReducerClaimFenceWithAdmission` in
   `go/internal/storage/postgres/rebuild/reset/claim_fence.go`, authorized by
   the table-level `DELETE` grant in `refinalizeGrants` at
   `go/internal/core/admin/mutation/refinalize.go`):
   - Continues to hold `LOCK TABLE fact_work_items IN EXCLUSIVE MODE` across
     enqueue, reset, and retirement.
   - Inside the fenced transaction, `refinalizeScopeProjectionsQuery`
     (`go/internal/storage/postgres/rebuild/reset/refinalize.go`) removes any
     archived `refinalize_<scope>_<gen>` row from `fact_work_items_history`
     while carrying its `attempt_count` into `replay_attempt_baseline`
     (`#11185`), and deletes archived `succeeded` reducer rows for the
     refinalized `(scope_id, generation_id)` pairs from
     `fact_work_items_history` so re-emitted intents are not suppressed by
     cross-table enqueue idempotency.

### 3. Cross-table contracts and `eshu-api` / `coreserve` alignment

#### Partitioned history schema and two-phase MVCC-safe archival

- `fact_work_items_history` mirrors `fact_work_items`'s payload and metadata
  columns plus `archived_at TIMESTAMPTZ NOT NULL`, partitioned by
  `RANGE (archived_at)` into monthly leaves (`fact_work_items_history_YYYY_MM`,
  no `DEFAULT` partition), with `PRIMARY KEY (archived_at, work_item_id)` and
  PG18 `ON ONLY` + `CONCURRENTLY` + `ATTACH PARTITION` secondary indexes on
  `(work_item_id)`, `(scope_id, generation_id, status, updated_at DESC)`, and
  partial `(scope_id, generation_id) WHERE status IN ('dead_letter', 'failed')`.
- **Two-phase archival prevents the `READ COMMITTED` enqueue race:** A single-tx
  `DELETE` from `fact_work_items` + `INSERT` into `fact_work_items_history`
  would allow a concurrent `Enqueue` (whose snapshot started before commit) to
  evaluate `NOT EXISTS (... fact_work_items_history)` as true, wait on the
  active-table `DELETE`, and then insert a duplicate work item after commit.
  Archival therefore runs in two distinct transactions:
  1. **Phase 1 (Copy):** Serialize archivers under
     `pg_advisory_xact_lock(hashtextextended('eshu.fact_work_items_archive_phase1', 0))`
     and execute a single-statement
     `INSERT INTO fact_work_items_history (...) SELECT ... FROM fact_work_items w WHERE ... AND NOT EXISTS (SELECT 1 FROM fact_work_items_history h WHERE h.work_item_id = w.work_item_id)`
     for a bounded batch of committed terminal rows past the grace window,
     stamping `archived_at` and recording the batch's `work_item_id`,
     `updated_at`, and commit `xid8`. Because `archived_at` is part of
     `PRIMARY KEY (archived_at, work_item_id)`, `ON CONFLICT (archived_at, work_item_id) DO NOTHING`
     alone cannot prevent two concurrent archivers with different `archived_at`
     values from inserting duplicate `work_item_id` rows.
  2. **Phase 2 (Prune):** Only after `phase1_xid` is strictly older (compared
     in `xid8` space) than the oldest non-null `backend_xmin` / `backend_xid`
     in `pg_stat_activity` (excluding self) and strictly older than the oldest
     `transaction` in `pg_prepared_xacts` (a `NULL` horizon from both primary
     writer views passes; `pg_replication_slots` `xmin`/`catalog_xmin` pin
     vacuum for read-only standbys and decoders that cannot execute primary
     `Enqueue` writes), delete the batch from `fact_work_items` with
     `FOR UPDATE SKIP LOCKED`, re-checking
     `status IN ('succeeded', 'superseded', 'dead_letter', 'failed') AND updated_at = $expected`.
     If a concurrent reopen modified the active row between Phase 1 and Phase 2,
     Phase 2 skips it cleanly. `pg_snapshot_xmin(pg_current_snapshot())` is
     unsafe here: it tracks only assigned write XIDs and ignores open
     `READ COMMITTED` virtual-transaction snapshots whose
     `SELECT ... WHERE NOT EXISTS (history)` runs before
     `GetCurrentTransactionId()` (live PG18 Exp 5 reproduction:
     `backend_xmin = 4399` with `pg_current_xact_id_if_assigned() IS NULL`,
     Phase 1 commit `xid8 = 4399`, `pg_snapshot_xmin` returned `4401`, so
     `'4399'::xid8 < '4401'::xid8` falsely evaluated `TRUE`).
- **Enqueue idempotency:** `enqueueReducerBatchPrefix`/`enqueueReducerBatchSuffix`
  (`go/internal/storage/postgres/reducer_queue.go`) and
  `enqueueProjectorWorkQuery`
  (`go/internal/storage/postgres/projector_queue_sql.go`) guard inserts with
  `WHERE NOT EXISTS (SELECT 1 FROM fact_work_items_history h WHERE h.work_item_id = v.work_item_id)`
  while retaining `ON CONFLICT (work_item_id) DO NOTHING` on `fact_work_items`.

#### Atomic reopen/replay promotion and query-surface contracts

Repo-wide census (`rg -n --glob '!**/*_test.go' '(UPDATE|INSERT\s+INTO|DELETE\s+FROM)\s+fact_work_items\b' go/`,
verified at base `73138c7e8f` with zero unlisted terminal `fact_work_items`
write sites): every reopen or replay promotion locks and deletes matching rows
from `fact_work_items_history` in ascending `work_item_id COLLATE "C"` order
(Lock-Order Rule L1) and upserts them into `fact_work_items` via
`INSERT INTO fact_work_items ... ON CONFLICT (work_item_id) DO UPDATE` in a
single statement (also updating any matching unarchived terminal rows still in
`fact_work_items`), preserving Read Committed `EvalPlanQual` status rechecks.
Every terminal-row read probe unions active + history (deduplicated on
`work_item_id`):

| Caller / surface | Verified file anchor | Stage 2 cross-table behavior |
| --- | --- | --- |
| `ReopenSucceeded`, `ReplayDomain`, `ReopenSucceededBatch`, `ReopenSucceededReducerWorkItems` | `reducer_queue_replay_schedule.go`, `reducer_queue_replay.go`, `ingestion_reopen_correlation.go` | Ordered `COLLATE "C"` promote from history or in-place reopen on active (`ReopenSucceededReducerSetClause`, `EvalPlanQual` recheck, `wake.NotifyReducerDomains`). |
| Cross-scope fanout, holder reopen, catalog retrigger, digest replay, retouch | `scope/completion/fanout.go` (`FanoutCrossScopeCompletionQuery`), `supply_chain_impact_fanout_reopen.go`, `service_catalog_runtime_retrigger.go`, `reducer_queue_digest_replay.go`, `reducer_queue_retouch.go` | Atomic `COLLATE "C"` promote of archived `succeeded` (plus eligible `dead_letter`/`failed` for supply-chain fanout and retouch) rows alongside in-place active updates. |
| Completion wake, resolved-edge wake, drift trigger, projector recovery replay | `relationship_store_completion_wake.go`, `relationship_store_resolved.go`, `drift_runtime_trigger.go`, `projector_queue_recovery_replay.go` | Atomic promote of archived `succeeded`/`dead_letter`/`failed` rows while preserving `ScopeReplayFloorCTE` and recovery guards. |
| `scheduleWorkloadMaterializationFencedReplayQuery` | `go/internal/storage/postgres/reducer_queue_ack.go` | Locks active row first; if absent, checks `fact_work_items_history` and promotes only when `repo_dependency_readiness_fence` differs (`#10972`). |
| `recoverWedgedActiveGenerationsQuery`, zombie heal, and freshness reproject | `generation_liveness_sql.go`, `projector_queue_zombie_heal.go`, `generation_freshness_reproject.go` | Backlog `NOT EXISTS` and budget `MAX` reads cover active + history; all three canonical-projector `ON CONFLICT (work_item_id) DO UPDATE` upserts atomically delete any archived row from `fact_work_items_history` and carry `attempt_count`, `replay_attempt_baseline`, `liveness_recovery_attempts`, and monotonic reopen counters into the promoted active row (mirroring refinalize `#11185`), preventing duplicate history rows and budget resets across the archival grace window. |
| `RecoveryStore.ReplayFailedWorkItems`, `poison.RecoverDeadLettersQuery` | `recovery.go`, `poison/liveness_sql.go` | Bounded `COLLATE "C"` promote of `dead_letter`/`failed` across active + history; preserves `#7130` fence, `ExcludeFailureClasses`, `Limit`, `poison_recovery_attempts`, `container_image_identity_v2/v3` latch, projector `GREATEST(attempt_count, 1)`, and `#11615` telemetry. |
| Generation-supersede, retention sweep, and rebuild reset | `projector_queue_marker_fence_sql.go`, `projector_queue_claim_sql.go`, `reducer_generation_filter_sql.go`, `generation_retention_chunk_query.go`, `rebuild/reset/reset.go` | Mark archived `dead_letter`/`failed` rows `superseded` on stale-generation retirement (and clear archived rows on full rebuild reset) so stale failures never leak into status or admin lists. |
| Terminal read probes, floored listings, and admin pre-reads | `backfill/reopen_sql.go`, `reducer_waiting_store.go`, `generation_lifecycle_sql.go`, `reducer_queue_batch_query.go`, `query/admin/store/unsafe_replay.go` | Read active + history (deduplicated by `work_item_id`) for floored reopen listings, producer-terminal probes, lifecycle counts, `projector_done` gates, and unsafe-target eligibility pre-reads. |
| `QueueObserverStore` | `go/internal/storage/postgres/queue_observer.go` | Reads **only** hot `fact_work_items` (every depth/age query filters within the active status set). |
| `StatusStore`, `activeWorkSummaryQuery` | `go/internal/storage/postgres/status.go`, `status_active_work_summary.go` | Active `backlog`/`blockage`/live counts stay on hot `fact_work_items`; `fact_work_history_counts`, `succeeded_count`, `total_count`, and `latestQueueFailureSelect` (`dead_letter`/`failed`) fold active + active-generation history (matching `#7009`'s two-half split). |

#### `eshu-api` / `go/coreserve` admin manifest alignment (`eshu-hq/eshu-api#69`)

Admin routes in `go/internal/query/admin/store/` (`queries.go`, `reader.go`,
`replay.go`, `reopen.go`, `deadletters.go`, `unsafe_replay.go`) execute under
least-privilege roles defined in `go/internal/core/admin/mutation/` and
re-exported by `go/coreserve/` (`mutation.go`, `reader.go`). Every affected
operation updates its SQL and grant manifest in lockstep:

- `dead_letter` (`go/internal/core/admin/mutation/dead_letter.go`): column `SELECT`/`UPDATE` on `fact_work_items_history` for archived `failed`/`dead_letter` rows.
- `skip` (`go/internal/core/admin/mutation/skip.go`): column `SELECT`/`UPDATE` on `fact_work_items_history` if legacy archived `failed` rows remain skippable; else active-only.
- `reopen` (`go/internal/core/admin/mutation/reopen.go`): column `INSERT` on `fact_work_items` plus column `SELECT` and table `DELETE` on `fact_work_items_history`.
- `replay` (`go/internal/core/admin/mutation/replay.go`): column `INSERT` on `fact_work_items` plus column `SELECT` and table `DELETE` on `fact_work_items_history` (preserving `fact_replay_events` audit insert and `#7130` fence).
- `refinalize` (`go/internal/core/admin/mutation/refinalize.go`, shared with `recover_generations`): keeps table `DELETE` on `fact_work_items` (`LOCK TABLE`); adds column `SELECT` + table `DELETE` on `fact_work_items_history`.
- `repository_retirements` (`go/internal/core/admin/mutation/repository_retirements.go`): keeps table `DELETE` on `fact_work_items` (`LOCK TABLE`); adds column `SELECT`/`UPDATE` on `fact_work_items_history` (plus table `DELETE` if purge removes archived rows).
- Admin read surface (`go/internal/query/admin/store/reader.go`, `ListWorkItems`, `ListReplayEvents`, `go/coreserve/`): `ListWorkItems` unions active + bounded history for terminal/unfiltered listings (deduplicated on `work_item_id`); read-only manifests gain column `SELECT` on `fact_work_items_history`.

### 4. Bar #4 PG18 diagnostic results (partial falsification) and proof plan

**Bar #4 FAILED — DO NOT LOWER THE TARGETS (`> 90%` shared-buffer reduction,
`< 15 ms` median/p95).** Stage 2 DDL remains **DEFERRED**; revisit the hot/cold
split only after the active-backlog claim floor drops and the bloat census
completes.

- **QA standby ground truth (read-only snapshot, `2026-12-15`):** `133,008` rows
  (`2,882 MB` total: `660 MB` heap / `84,458` pages for `193 MB` live tuple data
  -> `~3.4x` heap bloat; `1,817 MB` across `13` indexes); `6,113` active reducer
  rows (`4,906` pending, `1,178` retrying, `29` claimed) scattered across
  `4,509` distinct heap pages (`~1.36` rows/page) and `0` active projector rows;
  `jit = on` (`jit_above_cost = 100000`, `jit_optimize_above_cost = 500000`).
- **Exp 1–4 controlled PG18 diagnostic matrix** (all 13 live QA indexes,
  verbatim production claim queries):
  - **Exp 4** (real QA `(stage, status)` + `50` pending / `10` claimed projector
    burst + realistic payloads + synthetic `4,695`-page active scatter ->
    `710`-page split): `ClaimBatch` `26,260 -> 3,998` buffers (`84.8%`, misses `> 90%`) and
    `70.65 -> 56.30 ms` (misses `< 15 ms` — ~80% of the `56.30 ms` floor is 4
    redundant active scans + 3 full-backlog `Sort`/`WindowAgg` passes over
    `~6,100` active rows in `reps_ranked`, `reps`, and `source_heads`, invariant
    to terminal archival); `Claim` `12,840 -> 1,896` buffers (`85.2%`) and
    `23.91 -> 16.79 ms`; `ProjectorClaim` `5,824 -> 5,957` buffers (`-2.3%`) and
    `226.78 -> 5.29 ms` (`43x` faster by avoiding a `21,187 x 50` Cartesian
    Nested Loop on `projector_scope_claim_fences` + `+114.4 ms` JIT).
  - **Exp 1** (`1,200` pending / `280` claimed projector burst): `ProjectorClaim`
    split regressed `606 -> 2,004 ms` solely because accurate split cost
    (`1,495,371`) crossed `jit_optimize_above_cost = 500,000`
    (`JIT Total = 1,646.8 ms` = `82.5%` of runtime; non-JIT fell from `483.5 ms`
    to `348.1 ms`, `28%` faster than baseline). This LLVM JIT crossing is an **open risk requiring
    its own A/B test** (no JIT setting change authorized on this evidence).
  - **Exp 2:** adding the 4 missing partial indexes (`043`, `378`, `433`, `483`)
    changed results by `< 0.2%`.
- **Named future pivots (explicitly NOT authorized before Bar #1 post-Stage-1
  soak + bloat census):**
  1. Hoisting `projector_source_inflight_count` in `candidate_pool`
     (`go/internal/storage/postgres/projector_queue_claim_pool_sql.go`) to one
     materialized per-`source_system` tally (future proof bar: unsplit PG18
     `EXPLAIN (ANALYZE, BUFFERS)`, `EXCEPT ALL 0/0`, `-race` contention, and
     `jit` on/off pair).
  2. Evaluating `~3.4x` heap bloat repair (`660 MB` heap vs `193 MB` live rows)
     alongside Bar #1's post-Stage-1 soak before any new split attempt.
  3. Addressing `ClaimBatch`'s `~56 ms` whole-backlog ranking floor
     (`go/internal/storage/postgres/reducer_queue_batch_query.go`) only once
     fresh post-Stage-1 soak data confirms priority.

If Stage 2 is revisited after those prerequisites, a disposable PostgreSQL 18
proof suite must still pass both gates:

1. **Live PG18 `EXPLAIN (ANALYZE, BUFFERS)` performance gate** on a QA-shaped
   corpus (`~133,585` rows: `95%` terminal in `fact_work_items_history`, `5%`
   active in `fact_work_items`): `< 15 ms` claim `p95` across lanes and `> 90%`
   shared-buffer hit reduction on `ClaimBatch` and single-claim hot queries.
2. **Live PG18 `EvalPlanQual` + `-race` contention matrix** (zero `40P01`
   deadlocks, zero duplicate executions, zero orphaned leases):
   - Concurrent `Enqueue` / `EnqueueBatch` vs two-phase archival (Phase 1 copy
     and Phase 2 prune across active-snapshot overlap);
   - Concurrent `ClaimBatch` and expired-lease reclaim vs terminal archival;
   - Concurrent `ReopenSucceeded`, `ReopenSucceededBatch`,
     `FanoutCrossScopeCompletionQuery`, holder reopen, catalog retrigger,
     digest replay, retouch, and completion wake vs Phase 1/Phase 2 archival
     (`EvalPlanQual` status recheck on active and history);
   - Concurrent `RecoveryStore.ReplayFailedWorkItems`,
     `poison.RecoverDeadLettersQuery`, and admin `replay` vs archival
     (Lock-Order Rule L1 `COLLATE "C"` verification), plus floored reopen
     listings (`backfill/reopen_sql.go`) and unsafe-target eligibility pre-reads
     (`query/admin/store/unsafe_replay.go`) across active + history overlap;
   - `recoverWedgedActiveGenerationsQuery`, zombie heal
     (`projector_queue_zombie_heal.go`), and freshness reproject
     (`generation_freshness_reproject.go`) running after archival of the
     canonical active-generation projector row, verifying atomic history delete,
     zero duplicate active+history rows, and preserved `attempt_count`,
     `replay_attempt_baseline`, `liveness_recovery_attempts`, and monotonic
     reopen counters;
   - Migration-188 single-FK `DROP CONSTRAINT` under concurrent `fact_work_items`
     claims/writes and child fingerprint inserts, proving bounded `lock_timeout`,
     `55P03` `NOWAIT` retry, zero `40P01` deadlocks, and zero-lock catalog
     no-op on re-run;
   - Concurrent `scheduleWorkloadMaterializationFencedReplayQuery` vs in-flight
     ACK and archival;
   - Concurrent `repository_retirements` fence
     (`LOCK TABLE fact_work_items IN EXCLUSIVE MODE`) vs active claims, history
     reopens, and archival;
   - Concurrent `refinalize` (`AcquireReducerClaimFence`) vs active claims and
     history promotions;
   - Monthly `ATTACH PARTITION` / `DETACH PARTITION CONCURRENTLY` / `DROP TABLE`
     retention vs active claims, `ListWorkItems`, and background orphan
     fingerprint sweep.

## Consequences

### Good
- Hot `fact_work_items` heap/indexes shrink ~95% in steady state, aligning
  claim buffer reads with active queue depth.
- All 7 live rolling-upgrade triggers, `fact_work_item_leases`, and both
  `LOCK TABLE fact_work_items IN EXCLUSIVE MODE` fences stay intact.
- Cold retention shifts to lock-free monthly `DETACH PARTITION CONCURRENTLY` +
  `DROP TABLE`; `QueueObserverStore` reads only the hot table.

### Bad
- Enqueue, reopen, replay, recovery, liveness, status, and admin paths become
  cross-table aware (strict Lock-Order Rule L1 + overlap deduplication).
- Decoupling 6 FKs moves fingerprint cleanup to app code + orphan sweep;
  `eshu-api` / `go/coreserve` role manifests require coordinated rollout.

## Implementation plan (Stage 2 follow-up, DEFERRED)

- **Pre-gates:** (1) Bar #1: reset `pg_stat_statements` in QA, run isolated
  post-Stage-1 soak + bloat census; (2) Bar #4: re-run PG18 theory shim + `-race`
  10-case contention matrix only if prerequisites warrant Stage 2.
- **Migrations (`go/internal/storage/postgres/migrations/`):**
  `fact_work_items_history` partitioned parent + monthly manager, app-level
  fingerprint cleanup + orphan census, 6 isolated lock-bounded FK-drop
  migrations (keeping `fact_work_item_leases` FK intact).
- **Stores (`go/internal/storage/postgres/`, `go/internal/query/admin/store/`,
  `go/internal/core/admin/mutation/`, `go/coreserve/`):** Flagged two-phase
  archival sweeper, enqueue `NOT EXISTS` guard, atomic promotion CTEs, updated
  `StatusStore`/`activeWorkSummaryQuery`/`ListWorkItems`, and role-grant proofs.
- **Telemetry:** Archive batch counts, Phase 1/2 lag and `xmin`-wait skips,
  promotions by requeue reason, orphan census counts, partition detach/drop.

## Acceptance criteria

- [ ] Bar #1 isolated post-Stage-1 QA soak + heap bloat census confirm Stage 2
      is warranted after `pg_stat_statements` reset.
- [ ] Bar #4 PG18 `EXPLAIN (ANALYZE, BUFFERS)` proof demonstrates `< 15 ms`
      claim `p95` and `> 90%` buffer-hit reduction on a `95%` terminal corpus
      (**currently FAILED in Exp 1–4; targets not lowered; Stage 2 DEFERRED**).
- [ ] Bar #4 PG18 `-race` contention matrix passes all 10 concurrent scenarios
      with zero `40P01` deadlocks, zero duplicate work executions, and zero
      orphaned leases.
- [ ] All 6 non-lease FKs decouple via lock-bounded migrations with zero
      cascade loss of `fact_replay_events` or reopen fingerprints;
      `fact_work_item_leases` FK remains enforced on `fact_work_items`.
- [ ] All 7 live triggers on `fact_work_items` pass mixed-version rolling
      upgrade proofs and both `LOCK TABLE fact_work_items IN EXCLUSIVE MODE`
      callers fence history promotions cleanly.
- [ ] Every affected `go/coreserve` / `go/internal/core/admin/mutation/`
      least-privilege role manifest passes live Postgres role-grant proofs.

<details>
<summary>Evidence and measurements</summary>

- QA standby ground truth (`2026-12-15`, one day after the `2026-12-14`
  `133,585`-row Context snapshot due to normal queue churn) & PG18 Exp 1–5
  diagnostic runs: `133,008` rows (`660 MB` heap / `84,458` pages for `193 MB`
  live data = `~3.4x` bloat; `1,817 MB` across `13` indexes), `6,113` active
  reducer rows across `4,509` pages (`0` active projector rows); Exp 4
  `ClaimBatch` `26,260 -> 3,998` buffers (`84.8%`) and `70.65 -> 56.30 ms`,
  `Claim` `12,840 -> 1,896` buffers (`85.2%`) and `23.91 -> 16.79 ms`,
  `ProjectorClaim` `5,824 -> 5,957` buffers and `226.78 -> 5.29 ms`; Exp 1
  `ProjectorClaim` `606 -> 2,004 ms` on `jit_optimize_above_cost = 500000`
  (`1,646.8 ms` JIT; non-JIT `483.5 -> 348.1 ms`); Exp 2 `< 0.2%` delta;
  Exp 5 `pg_snapshot_xmin` falsification (`backend_xmin = 4399`,
  `pg_snapshot_xmin = 4401`).
- Terminal `UPDATE`/`INSERT`/`DELETE` census verified at base `73138c7e8f`
  via `rg -n --glob '!**/*_test.go' '(UPDATE|INSERT\s+INTO|DELETE\s+FROM)\s+fact_work_items\b' go/`
  (zero unlisted terminal `fact_work_items` write sites).
- Inbound FK inventory (`7` `ON DELETE CASCADE` FKs) verified at base
  `73138c7e8f` via `rg "REFERENCES fact_work_items" go/internal/storage/postgres/migrations/`
  across `006`, `193`, `317`, `318`, `321` (2 tables), and `322`.
- Live trigger inventory (`7` active triggers) verified at base `73138c7e8f`
  across `088` (`schema_container_image_identity_claim_epoch.go`),
  `093`/`112`/`120`/`365`/`465`, `096` (3 triggers), and `382`.
- `LOCK TABLE fact_work_items IN EXCLUSIVE MODE` callers verified at base
  `73138c7e8f` in `go/internal/storage/postgres/repository_retirements_fence_sql.go`
  and `go/internal/storage/postgres/rebuild/reset/claim_fence.go`, with
  least-privilege `DELETE` grants in
  `go/internal/core/admin/mutation/repository_retirements.go` and
  `go/internal/core/admin/mutation/refinalize.go`.
- Admin ownership (`eshu-hq/eshu-api#69`, closed `2026-12-07`) and least-privilege
  manifests verified in `go/coreserve/mutation.go`, `go/coreserve/reader.go`,
  `go/internal/core/admin/mutation/`, and `go/internal/query/admin/store/`.

</details>
