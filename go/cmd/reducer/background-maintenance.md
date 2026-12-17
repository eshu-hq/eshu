# Reducer background maintenance

The resolution engine starts background maintenance loops beside its hosted queue drain in
`go/cmd/reducer/run.go`. They use the signal context and stop before the
Postgres pool closes. Setting `ESHU_REDUCER_MAINTENANCE_ENABLED=false` on a
domain-restricted lane skips the general startup loops (`package_manifest_backfill`,
`security_alert_key_backfill`, `relationship_reference_key_backfill`, `fact_records_domain_family_backfill`, `fact_records_partition_shadow_backfill`, `argocd_manifest_scope_index`, `relationship_maintenance_backstop`, `id_anchor_census`, `search_document_sweeper`, `config_state_drift_catchup_sweeper`,
`stale_generation_sweeper`, and `waiting_auditor`) and logs a startup `WARN`; at least
one reducer lane in production must keep `ESHU_REDUCER_MAINTENANCE_ENABLED=true` so
generation retention, liveness sweep, poison recovery, and status-summary maintenance
keep running. Setting `ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_ENABLED=false` skips
`startSupplyChainImpactSupportsBackfill` (#10792).

## Lock-session transactions

The package-consumption, security-alert key, relationship reference key,
`fact_records.domain_family`, shadow-partition, and ArgoCD scope-index loops hold a session
advisory lock on one dedicated connection and run their transactions on it,
through `packageManifestBackfillConn.Begin`. Those transactions do not inherit the
pass context's cancellation: `database/sql` would roll a cancelled transaction
back from its own goroutine and, with pgx, close the connection while the
deferred unlock uses it, which panics (#12525). Statements still take the pass
context, and a cancelled pass cannot begin or commit. `Commit` rolls back by
itself when the pass context is done; otherwise the loop ends the transaction
with `Commit` or `Rollback`. An unlock that fails, or that finds the lock not
held, still discards the session.

### Shutdown bound

Neither a cancel nor a deadline interrupts an in-flight `BEGIN`, `COMMIT` or
`ROLLBACK` on a lock session, and shutdown waits for these loops with no
deadline of its own. The reducer sets no server timeout for `BEGIN` itself,
but immediately after `BEGIN` `packageManifestBackfillConn.Begin` executes
`SET LOCAL statement_timeout = '60000ms'` (`defaultLockSessionStatementTimeout`
= 60s; rolling back cleanly on the caller's goroutine if `SET LOCAL` fails,
#12922). Every lock-session loop therefore carries a server-side bound on both
statement execution and `COMMIT` execution time; the ArgoCD loop still
overrides `SET LOCAL statement_timeout` per operation after `Begin`,
`fact_records_partition_shadow_backfill`'s whole-table DDL units
(`CREATE INDEX`, `ANALYZE`, and `VALIDATE CONSTRAINT`) explicitly clear
`SET LOCAL statement_timeout = 0` so multi-minute index/validation builds do
not livelock while its bounded copy/delta/verify pages keep the 60s default,
and package consumption still adds `lock_timeout` on top of the 60s
`statement_timeout`. A `statement_timeout` limits only server-side work: in
every loop, a stalled network or dead peer remains bounded only by TCP failure
detection and the orchestrator's termination grace period, which ends in
`SIGKILL`. The server ends a killed process's session once it notices the
closed connection, and that releases the advisory lock.

### Shared maintenance gate

`run` constructs one shared `*maintgate.Gate`
(`go/internal/reducer/maintgate`, #12922) with the reducer instruments and
passes that one instance to every heavy PostgreSQL scan or backfill loop.
Before each pass, a gated loop calls `Gate.Acquire(ctx, loopName)` and
releases the slot when the pass ends (never deferred across loop iterations):

- A non-blocking concurrency semaphore (`MaxConcurrent = 2`) caps how many
  gated loops execute concurrently on one reducer process; contending loops
  skip the tick (`reason=concurrency_limit`) and retry on their poll interval
  without blocking on a neighbor.
- `postgres.StableKeyFillProbe` checks `pg_stat_progress_create_index` and
  `pg_stat_replication` max `replay_lag` (`MaxReplayLag = 60s`,
  `MinFreeDiskBytes = 0`). Active index builds (`reason=index_build`), replay
  lag above 60s (`reason=replay_lag`), and probe failures
  (`reason=probe_error`, fail-closed) release the slot immediately, emit a
  structured `slog` pause record
  (`event_name=reducer.maintenance_gate.paused`), increment
  `eshu_dp_reducer_maintenance_gate_pauses_total{loop,reason}`, and back off
  before retrying. Alert on a sustained `reason="probe_error"` rate: it means
  maintenance is stalled because its health probe cannot be trusted.

| Loop | Gated | Reason |
|---|---|---|
| `package_manifest_backfill` | yes | heavy fact scan and sidecar rebuild |
| `security_alert_key_backfill` | yes | heavy fact scan |
| `relationship_reference_key_backfill` | yes | heavy fact scan |
| `fact_records_domain_family_backfill` | yes | whole-heap scan |
| `fact_records_partition_shadow_backfill` | yes | whole-table copy and DDL |
| `argocd_manifest_scope_index` | yes | backfill batches and parity audit scans |
| `relationship_maintenance_backstop` | yes | sharded corpus window scans and repairs |
| `search_document_sweeper` | yes | pending-scope scan and enqueue |
| `config_state_drift_catchup_sweeper` | yes | active-scope scan and enqueue |
| `secret_lines_repair` | yes, rebuild polls only | side-table rebuild; ready polls never acquire |
| `infra_resource_entity_backfill` | yes | read-model backfill scan |
| `cloud_resource_stamp_backfill` | yes | stamp backfill and repair walks |
| `cloud_resource_origin_backfill` | yes | origin materialize walks |
| `id_anchor_census` | no | Neo4j `AllNodesScan`; does not compete for Postgres IOPS, and gating it on Postgres health would blind the census during a Postgres incident |
| `stale_generation_sweeper` | no | queue liveness; must never stall behind a backfill |
| `waiting_auditor` | no | queue liveness; reopens parked waits |
| generation liveness, poison, retention, status-summary loops | no | queue-liveness and safety loops owned by the service side runners |

## Search-document catch-up

`startSearchDocumentSweeper` (design 430) runs curated search-document
projection catch-up at a 30-second default interval. Its enqueue is
idempotent by domain, scope, and generation, so replicas need no lease.

## Config-state-drift catch-up

`startConfigStateDriftCatchUpSweeper` (issue #5593) scans active
`state_snapshot:*` scopes and re-enqueues `config_state_drift` reducer
intents every five minutes by default. It closes the gap when the ingester's
post-commit Ack trigger fails to enqueue. Enqueue is idempotent by domain,
scope, and generation. The sweeper does not inspect per-item outcomes or
re-run a handler that already has a `fact_work_items` row. It is separate
from the ledger-backed redrive removed during #5593 review; see
`ConfigStateDriftRuntimeTrigger` and `go/cmd/reducer/README.md` before
changing either path.

## Package-consumption sidecar repair

`startPackageManifestConsumptionKeyBackfill` runs the #7088 repair loop
immediately, then every second while the initial build remains incomplete.
After the sidecars are ready, contended, or a pass fails, it retries every
30 seconds. The reducer owns this derived read model
because registry and manifest facts can arrive from different collectors.
Each pass competes for a distinct session-level PostgreSQL advisory lock on
a dedicated connection. A contending replica skips that pass. The owner
rebuilds in bounded, scope-first transactions; retries are periodic after a
failure, and a stopped owner releases its session lock. Shutdown cancels the
loop and waits for it before closing the database.

The storage backfill establishes a versioned marker after both manifest and
registry identity keys are complete. Old-writer changes mark affected scopes
dirty; the API readiness reader reports the package-consumption family as
unavailable until the scope repair commits and the dirty fence clears. Once
the marker exists, periodic passes repair only dirty scopes. Operators can use
`eshu_dp_package_manifest_backfill_passes_total` by `outcome` to separate contention, failure, incomplete work, and readiness;
`eshu_dp_package_manifest_backfill_duration_seconds` measures each election
and pass. `eshu_dp_package_manifest_backfill_last_success_unixtime` gives
pass age. `eshu_dp_package_manifest_backfill_cursor_updated_unixtime` shows
initial-scope progress, and the capped dirty-scope gauge shows 0..26, where 26
means at least two 25-scope passes remain. Both gauges are sampled after each
successful elected pass, not during Prometheus scrapes. Structured reducer pass logs and storage key=value per-scope process logs
retain detailed context; the reader's unavailable
reason distinguishes missing initial backfill from a fresh old-writer mutation.

Once the v2 marker exists, the same loop runs the additive sbt key repair
(#8961) in 100-scope passes, polling every second while it is pending and
reporting `sbt_repair_pending`, `sbt_repair_inserted_rows`, and
`sbt_repair_cursor` in the pass log. It never writes a dirty row, so readiness
does not flip; its own marker row records completion.

## Security-alert reconciliation key backfill

`startSecurityAlertKeyBackfill` (`security_alert_key_backfill.go`, #12012) runs
inside `startGeneralMaintenanceLoops` under session advisory lock `(5318, 12012)`
on a dedicated connection. Each bounded pass calls
`postgres.RunSecurityAlertReconciliationKeyBackfillPass`: if
`security_alert_reconciliation_keys_v1` is already present it returns without
scanning; otherwise it runs `SecurityAlertReconciliationKeyBackfill.Run` over
the two partial-indexed security-alert fact kinds
(`security_alert.repository_alert` and `reducer_package_consumption_correlation`),
keyset-paged by `fact_id` within `batchesPerPass`, `pageSize`, and a 1-minute
wall-clock pass budget (never scanning `content`/`file` rows), verifies zero
orphans in `security_alert_reconciliation_keys` (cleaning and re-verifying any
reported orphan generations first), and stamps the ready marker only when both
rebuild completion and the 0-orphan census hold. Signals:
`eshu_dp_security_alert_key_backfill_{passes_total,duration_seconds,ready,orphans,last_success_unixtime}`.

## Relationship reference candidate key backfill

`startRelationshipReferenceKeyBackfill` (`relationship_reference_key_backfill.go`,
#12019, #12533) runs inside `startGeneralMaintenanceLoops` under session advisory
lock `(5318, 12019)` on a dedicated connection. Each bounded pass calls
`postgres.RunRelationshipReferenceCandidateKeyBackfillPass` within
`batchesPerPass`, `pageSize`, and a 1-minute wall-clock pass budget across four
resumable passes: Pass 1 upgrades `keys_version < 3` rows (`v0`, `v1`, and `v2`)
to version 3 (populating deduplicated exact `reference_tokens TEXT[]`) via
`relationship_reference_candidate_keys_pre_v3_idx` (deleting
missing/tombstoned/ineligible rows and guarding upserts with `WHERE EXISTS`
against live `fact_records`), Pass 2 sweeps active/latest partitions via
`fact_records_scope_generation_keyset_idx` for active non-tombstone rows missing
a version-3 key until a clean full sweep sees zero missing rows, Pass 3
cursor-walks `relationship_reference_candidate_keys_partition_idx` in bounded
batches probing `fact_records_pkey` to clean orphans and re-verify zero
remaining orphans, and Pass 4 stamps `relationship_reference_candidate_keys_v3`
only when all three passes read zero residue so both Query A (keyed `um_*`) and
Query B (keyed `reference_tokens && $1::text[]` via
`relationship_reference_candidate_keys_tokens_gin_idx`) activate. While v3
backfills, an existing `relationship_reference_candidate_keys_v2` marker keeps
Query A keyed and Query B on the legacy `LIKE ANY` arm. Once ready, each idle
pass still probes the partial `keys_version < 3` index; if a rollback or
rolling-deploy pod writes pre-v3 rows after cutover, the runner revokes the v3
marker (failing Query B back to v2/legacy), logs `WARN`
`event_name=relationship_reference_candidate_keys.readiness_marker_revoked`,
records `outcome="revoked"`, and immediately re-runs Pass 1–4 before re-stamping.
Signals:
`eshu_dp_relationship_reference_key_backfill_{passes_total,duration_seconds,ready,orphans,last_success_unixtime}`.

## `fact_records.domain_family` online backfill

`startFactRecordsDomainFamilyBackfill` (`fact_records_domain_family_backfill.go`,
#11944 Stage 2B PR2b, #12911) runs inside `startGeneralMaintenanceLoops` under
session advisory lock `(5318, 11944)` on a dedicated connection. Each bounded
pass calls `postgres.RunFactRecordsDomainFamilyBackfillPass` (delegating to `family.RunPass` in `go/internal/storage/postgres/backfill/domain/family`)
with `batchesPerPass=25`, `pageSize=1000`, `blocksPerBatch=512` (4 MB sequential
heap blocks), and a `1m` pass budget: when `fact_records_domain_family_v1` is
already present it returns without scanning `fact_records`; otherwise each short
transaction reads and locks the persistent `"ctid:(block,offset)"` cursor in
`fact_records_domain_family_backfill_progress` (restarting legacy hex `fact_id`
cursors from `ctid:(0,0)`), scans sequential heap page ranges via `Tid Range Scan`
(`ctid > $cursor AND ctid < ($endBlock,1) AND domain_family IS NULL`), resolves
each `fact_kind` fail-closed via `facts.DomainFamilyForFactKind` (rolling back
without advancing the cursor on an unmapped kind), executes a direct `Tid Scan`
`unnest` `UPDATE` (`f.ctid = v.row_ctid AND f.fact_id = v.fact_id AND f.domain_family IS NULL AND f.fact_kind = v.fact_kind`),
and updates the cursor in the same transaction. Two-sweep completion: hitting
EOF with `sweep_rows_updated > 0` resets the cursor to `ctid:(0,0)` and
`sweep_rows_updated=0`, increments `sweep_number`, and sleeps at
`IdlePollInterval` before running a clean verification sweep; only a full sweep
from `ctid:(0,0)` to EOF with `sweep_rows_updated == 0` stamps
`fact_records_domain_family_v1`. Once
`eshu_dp_fact_records_domain_family_backfill_ready == 1`, re-run
`eshu-bootstrap-data-plane` (or the next deploy/PreSync) so deferred migrations
`515`, `516`, `517`, and `517b` apply and record their receipts. Signals:
`eshu_dp_fact_records_domain_family_backfill_passes_total`,
`eshu_dp_fact_records_domain_family_backfill_duration_seconds`,
`eshu_dp_fact_records_domain_family_backfill_ready`,
`eshu_dp_fact_records_domain_family_backfill_rows_updated_total`, and
`eshu_dp_fact_records_domain_family_backfill_last_success_unixtime`.

## `fact_records` shadow-partition online backfill

`startFactRecordsPartitionShadowBackfill`
(`fact_records_partition_shadow_backfill.go`, #11944 Stage 2B PR4a part 2)
runs inside `startGeneralMaintenanceLoops` under session advisory lock
`(5318, 11945)` on a dedicated connection. It is off by default
(`ESHU_FACT_RECORDS_PARTITION_SHADOW_BACKFILL_ENABLED=false`): the operator
enables it only after migration 516 has landed everywhere. Each bounded pass
calls `partitionbackfill.RunPass` with `maxBatches=25`, `batchSize=1000`, and
`deltaBatchSize=1000`: when `fact_records_partition_shadow_ready_v1` is
already present it returns without scanning the shadow; otherwise it advances
one phase (`copy` → `indexes` → `delta_drain` → `validate_fks` → `verify`),
copying live rows into migration 517's shadow LIST-partition parent,
rebuilding secondary indexes, replaying the delta-capture table, validating
both outbound FKs, and equivalence-sweeping before stamping the marker. Every
phase is idempotent and every work unit is one short transaction, so retries
and concurrent passes converge. Signals: structured `slog` pass records
(`fact_records shadow-partition backfill pass/failed/contended/ready marker
stamped` with phase, rows, indexes, deltas, verify counts, and
`duration_seconds`); no dedicated OTEL instruments.

## Secret-lines side table repair

`startSecretLinesRepair` (`run.go`, #8833) runs `lines.Repairer` from
`internal/storage/postgres/secret/lines`. Every
`ESHU_SECRET_LINES_REPAIR_POLL_INTERVAL` (default 30 s) it reads
`content_file_secret_lines_state`. A `ready` state is a no-op. Any other state
(`not_built` after a migration that changes the derivation function, or a
`failed` or abandoned bootstrap finalize) gets two non-waiting tries on a
dedicated connection: `pg_try_advisory_lock(5318,1)`, the run lock, then
`pg_try_advisory_lock(5318,2)`, which is free only while no bootstrap-index
connection is alive (every one holds it shared). When either is taken the poll
skips (`skipped_locked`, `reason=locked|deferred_writers`). When both are
granted, the Repairer re-reads the state and runs `lines.Finalize` for the
current epoch, then releases both. The locks come before the claim because the
claim is not single-flight; without them two replicas collide on the side
table's primary key, and without `(5318,2)` a bootstrap-index whose pinned
lock connection died would be published over while its other connections still
write.

The lock connection comes from its own pool (`openSecretLinesLockPool`: the
runtime opener, then `SetMaxOpenConns(1)`, `SetMaxIdleConns(0)`), never the
shared one. A rebuild pins a connection for its whole length while `Finalize`
needs the shared pool, so with `ESHU_POSTGRES_MAX_OPEN_CONNS=1` taking the lock
from the shared pool left `Finalize` waiting for the connection the lock held.
The cost is one extra connection: the reducer opens up
to `ESHU_POSTGRES_MAX_OPEN_CONNS` + 1. The lock pool opens it for the startup
ping, for each poll that finds the side table not ready (a try that may skip),
and for the whole rebuild; a ready side table opens none. A pinned session sends `SELECT 1` every
30 s so an `idle_session_timeout` does not end it. A failed poll backs off,
doubling up to 1 h; a poll cut short by shutdown counts `outcome=cancelled` and
logs a Warn. The loop is on by default; `ESHU_SECRET_LINES_REPAIR_ENABLED=false`
is for diagnostics only and leaves reads on the legacy scan. Shutdown cancels it,
waits for it, and then closes the lock pool, all before the database closes.
Signals: `eshu_dp_secret_lines_repair_runs_total{outcome}` and the
`secret_lines.repair_*` logs.

## Id-anchor census

`startIDAnchorCensus` (issue #7212) runs only on Neo4j, because the labeled
entity-context anchor it measures is a Neo4j statement. It takes one pass at
startup, so the startup log line carries the count, then one pass per
`ESHU_ID_ANCHOR_CENSUS_POLL_INTERVAL` (default one hour). Each pass is one
read-only `AllNodesScan` through the reducer's raw graph session runner (not the
differential-capture decorator, so a golden-corpus capture never records it)
under a `ESHU_ID_ANCHOR_CENSUS_TIMEOUT` deadline (default two minutes): about 1.95 s
over 1,130,424 nodes on the QA graph (image sha-57167b0, 2026-10-08). The scan is
read-only and idempotent, so replicas need no lease; each reports its own
snapshot, read at its own time, so alert on the maximum across replicas. The
result is recorded after the pass, never during a scrape.

`eshu_dp_graph_id_anchor_unreachable_nodes` is the count of nodes with an id the
anchor cannot reach. It is a snapshot of one read transaction, not a point in
time, and a failed pass leaves it at its last good value while
`eshu_dp_graph_id_anchor_census_last_success_unixtime` ages. The same pass
records `eshu_dp_graph_id_anchor_id_bearing_nodes`, the count of nodes that carry
an id, because an empty graph also reads zero unreachable nodes: the healthy
reading is unreachable `0` with id-bearing above `0`, both from `/metrics`. Passes are counted
by `outcome` (`ok`, `failed`) in `eshu_dp_graph_id_anchor_census_passes_total`.
The pass log line is `id anchor census` with `snapshot=true`, the counts, and
`first_pass=true` on the startup pass; a nonzero residual logs at WARN. Shutdown
cancels the loop and waits for it before the graph driver closes.

## Supply-chain impact supports backfill

`startSupplyChainImpactSupportsBackfill` (#10880 PR-B1) fills
`supply_chain_impact_finding_supports` for finding facts written before the
impact writer maintained it, and drains the old-writer fence. One session-level
advisory lock elects a single sweeper across replicas; a replica that loses the
election waits for the next poll. Each step first drains the oldest dirty scope
(a scope a writer without the maintainer touched), then walks the live finding
facts in bounded chunks, each under the writer's own conflict-domain lock. After
the last chunk it verifies in bounded, resumable slices (#10880 decision 6): each
step checks one key interval of supports and live findings in one snapshot and
stores the interval's end in the marker row, so a restarted reducer continues
from it. A missing support restarts the sweep; an orphan support is removed under
its pair's lock; the last clean slice sets the marker. The loop keeps running after the marker `supply_chain_impact_finding_supports_v1`
is complete, polling every 30 seconds, because a rolling upgrade can mark a scope
dirty at any time. No reader serves from the table in B1.

Operators watch `eshu_dp_supply_chain_impact_supports_backfill_ready` (1 when the
marker is complete, no higher-version marker exists, and the fence is empty),
`..._dirty_scopes`, `..._backfill_steps_total` by `outcome`,
`..._backfill_step_duration_seconds`,
`..._backfill_last_success_timestamp_seconds`, and the verification slices
`..._backfill_verify_slices_total` and `..._backfill_verify_slice_duration_seconds`
by `outcome`. The ready and dirty gauges are set
only by the elected leader, so a replica that lost the election keeps its last
value: read the maximum, or the leader's series. See
[Supply-Chain Impact Supports](../../../docs/public/reference/telemetry/supply-chain-impact-supports.md).
