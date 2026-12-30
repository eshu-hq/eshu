# Reducer background maintenance

The resolution engine starts background maintenance loops beside its hosted queue drain in
`go/internal/app/reducer/run.go`. They use the signal context and stop before the
Postgres pool closes. Setting `ESHU_REDUCER_MAINTENANCE_ENABLED=false` on a
domain-restricted lane skips the general startup loops (`package_manifest_backfill`,
`argocd_manifest_scope_index`, `relationship_maintenance_backstop`, `iac_reachability`, `id_anchor_census`, `search_document_sweeper`, `config_state_drift_catchup_sweeper`,
`stale_generation_sweeper`, and `waiting_auditor`) and logs a startup `WARN`; at least
one reducer lane in production must keep `ESHU_REDUCER_MAINTENANCE_ENABLED=true` so
generation retention, liveness sweep, poison recovery, and status-summary maintenance
keep running. Setting `ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_ENABLED=false` skips the winners
maintainer lane.

## Lock-session transactions

The package-consumption and ArgoCD scope-index loops hold a session advisory
lock on one dedicated connection and run their transactions on it,
through `packageManifestBackfillConn.Begin`. Those transactions do not inherit the
pass context's cancellation: `database/sql` would roll a cancelled transaction
back from its own goroutine and, with pgx, close the connection while the
deferred unlock uses it, which panics. Statements still take the pass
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
= 60s; rolling back cleanly on the caller's goroutine if `SET LOCAL` fails). Every lock-session loop therefore carries a server-side bound on both
statement execution and `COMMIT` execution time; the ArgoCD loop still
overrides `SET LOCAL statement_timeout` per operation after `Begin`,
and package consumption still adds `lock_timeout` on top of the 60s
`statement_timeout`. A `statement_timeout` limits only server-side work: in
every loop, a stalled network or dead peer remains bounded only by TCP failure
detection and the orchestrator's termination grace period, which ends in
`SIGKILL`. The server ends a killed process's session once it notices the
closed connection, and that releases the advisory lock.

### Shared maintenance gate

`run` constructs one shared `*gate.Gate`
(`go/internal/reducer/maintenance/gate`) with the reducer instruments and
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
| `argocd_manifest_scope_index` | yes | backfill batches and parity audit scans |
| `relationship_maintenance_backstop` | yes | sharded corpus window scans and repairs |
| `search_document_sweeper` | yes | pending-scope scan and enqueue |
| `config_state_drift_catchup_sweeper` | yes | active-scope scan and enqueue |
| `secret_lines_repair` | yes, rebuild polls only | side-table rebuild; ready polls never acquire |
| `content_search_index_finalize` | yes, build polls only | deferred content substring (`pg_trgm`) index build; ready and waiting polls never acquire |
| `cloud_resource_origin_backfill` | yes | origin materialize walks |
| `changed_since_link` | yes | journal and backlog link scans (service-side runner) |
| `infra_inventory_reconcile` | yes | read-model reconcile walk (service-side runner) |
| `config_artifact_walker` | yes | dirty-join repair and backfill walk (service-side runner) |
| `graph_orphan_sweep` | yes | orphan graph sweep under its partition lease (service-side runner); the gate is acquired before the lease claim |
| `code_value_flow_stale_cleanup` | yes | stale value-flow evidence scan under its partition lease (service-side runner); the gate is acquired before the lease claim |
| `search_vector_build` | yes | pending-scope scan and vector builds (service-side runner) |
| `collector_evidence_summary` | yes | collector evidence summary full resweep and incremental refresh under its partition lease (service-side runner); the gate is acquired before the lease claim |
| `iac_reachability` | yes | corpus-wide streaming IaC reachability materialization under advisory lock `(5318, 13460)`; the gate is acquired before the election |
| `id_anchor_census` | no | Neo4j `AllNodesScan`; does not compete for Postgres IOPS, and gating it on Postgres health would blind the census during a Postgres incident |
| `stale_generation_sweeper` | no | queue liveness; must never stall behind a backfill |
| `waiting_auditor` | no | queue liveness; reopens parked waits |
| generation liveness, poison, retention, status-summary loops | no | queue-liveness and safety loops owned by the service side runners |

## IaC reachability refresh

`startIaCReachabilityRefresh` (`iac_reachability_refresh.go`) keeps the
`iac_reachability_rows` read model fresh on hosted reducer deployments. It
passes once at startup, then every `ESHU_IAC_REACHABILITY_REFRESH_INTERVAL`
(default `15m`; an unparsable or non-positive value fails reducer startup).
Each pass acquires the shared `*maintgate.Gate` as `iac_reachability`
(retrying after `maintgate`'s fast/idle pause backoff rather than sleeping
the full refresh interval), then
elects one replica with the session advisory lock `(5318, 13460)`
(`withAdvisoryLeadership`), then calls
`IngestionStore.MaterializeIaCReachability`, which streams active IaC
content through `iacreachability.StreamAnalyzer` in two passes (path-only
discovery, then Compose-first content rows) without retaining file bodies
in RAM. The lock session comes from a dedicated one-connection pool
(`openIaCReachabilityLockPool`, `MaxOpenConns=1`, `MaxIdleConns=0`), never
the shared pool — the lock is pinned for the whole pass while the
materializer queries, so a shared `MaxOpenConns=1` pool would self-deadlock;
the loop refuses to start without that distinct pool. Each pass is also
bounded by a 10-minute timeout (`defaultIaCReachabilityPassTimeout`) so a
wedged database can never pin its maintgate slot indefinitely. A paused
gate retries after `maintgate`'s fast/idle pause backoff; a contended
lock skips the tick; a failed pass logs
`iac reachability refresh pass failed` and the loop continues on its
interval. The materializer's own `iac reachability materialized` log,
`eshu_dp_iac_reachability_materialization_duration_seconds`, and
`eshu_dp_iac_reachability_rows_total{outcome}` report each completed pass.
Shutdown cancels the loop and waits for it inside
`waitGeneralMaintenance()`, before the database closes.

## Search-document catch-up

`startSearchDocumentSweeper` (design 430) runs curated search-document
projection catch-up at a 30-second default interval. Its enqueue is
idempotent by domain, scope, and generation, so replicas need no lease.

## Config-state-drift catch-up

`startConfigStateDriftCatchUpSweeper` scans active
`state_snapshot:*` scopes and re-enqueues `config_state_drift` reducer
intents every five minutes by default. It closes the gap when the ingester's
post-commit Ack trigger fails to enqueue. Enqueue is idempotent by domain,
scope, and generation. The sweeper does not inspect per-item outcomes or
re-run a handler that already has a `fact_work_items` row. It is separate
from the earlier ledger-backed redrive (since removed); see
`ConfigStateDriftRuntimeTrigger` and `go/cmd/reducer/README.md` before
changing either path.

## Package-consumption sidecar repair

`startPackageManifestConsumptionKeyBackfill` runs the consumption-key repair loop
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

## Secret-lines side table repair

`startSecretLinesRepair` (`run.go`) runs `lines.Repairer` from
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

## Content search index finalizer

`startContentSearchIndexFinalize` (`run.go`, `content_search_index_finalize_wiring.go`) runs `contentsearch.Finalizer` from
`internal/storage/postgres/contentsearch`. A deferred bootstrap
(`ESHU_DEFER_CONTENT_SEARCH_INDEXES=true`, as local Compose's `db-migrate` runs
it) omits the four `pg_trgm` indexes on `content_files` and `content_entities`
and leaves `content_substring_index_state.state = 'not_built'`, so guarded
substring reads (`eshu_require_content_substring_indexes_ready()`) fail closed
with `503` until something publishes `ready`. In deployments that never run
`bootstrap-index`, the reducer finalizer closes that gap.

Every `ESHU_CONTENT_SEARCH_INDEX_FINALIZE_POLL_INTERVAL` (default `30s`, min
`1s`) the finalizer first reads the singleton `content_substring_index_state`
row. A `ready` state, or no row, ends the poll immediately without touching the
queue or acquiring the shared maintenance gate. A `not_built` or `failed`
state, or a `building` claim older than 15 minutes (abandoned claim; fresh
`building` rows are left to their live finalizer), then checks that
`content_files` is non-empty and the queue is drained (`total_work > 0`,
`open_work = 0`, `completed_projector_work >= 1`, `open_shared_work = 0`) on
two consecutive polls (any unmet poll resets the debounce count).

Once the trigger holds, the pass acquires the shared `*maintgate.Gate` under
loop name `content_search_index_finalize` (skipping with `outcome=skipped`,
`reason=gate_paused` on pause or probe error) and calls
`postgres.TryEnsureContentSearchIndexes`. Unlike `EnsureContentSearchIndexes`,
each phase takes the transaction-scoped finalizer advisory lock with
`pg_try_advisory_xact_lock`, so a poll never queues behind a build another
session (`bootstrap-index` or another reducer replica) is running
(`outcome=skipped`, `reason=lock_busy`). On error the next poll backs off
exponentially from the poll interval up to 1 h and resets on any other outcome.
The loop is enabled by default (`ESHU_CONTENT_SEARCH_INDEX_FINALIZE_ENABLED=true`)
and is intentionally independent of `ESHU_DEFER_CONTENT_SEARCH_INDEXES`.
Shutdown cancels its context and waits for the loop to exit before the database
pool closes.

Signals: `eshu_dp_content_search_index_finalize_runs_total{outcome}`
(`success`, `skipped`, `error`, `canceled`),
`eshu_dp_content_search_index_finalize_duration_seconds{outcome}`,
`eshu_dp_content_search_index_finalize_last_success_unixtime`, the
`content_search_index.finalize` span (one per build attempt), and
`content_search_index_finalize.*` structured logs.

## Id-anchor census

`startIDAnchorCensus` runs only on Neo4j, because the labeled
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

## Supply-chain impact known_exploited fill

The online `known_exploited` fill (`startKnownExploitedFillIfEnabled` /
`runSupplyChainImpactKnownExploitedFill`) is what remains of the
supports-backfill loop: it steps the typed-column fill under its own marker
(`supply_chain_impact_known_exploited_fill_v1`), gated on `winnersEnabled`
at startup and on the shared `*maintgate.Gate` per step, and idles once its
marker completes. The Gen-1 supports backfill, its readiness gate, and the
old-writer dirty-fence drain were deleted (migration 358
write-stops finding facts, so no new support can be owed a backfill); the
marker table stays for the live fills. The stable-key fill, the key-presence
fill, the standalone v1 owner-scope fill, the fact write-stop poll, and the
supply-chain impact winners audit loop (`StagedAuditor` /
`supply_chain_impact_winners_audit_sweep`) were deleted as completed or
retired paths. Migration 545 then dropped the
retired tables `supply_chain_impact_winners_audit_sweep` and
`supply_chain_impact_finding_supports_dirty`, the two `fact_records`
dirty triggers, and `supply_chain_impact_finding_supports_mark_dirty()`. The Stage 2B-1 asset-index backfill
(`ESHU_SUPPLY_CHAIN_IMPACT_ASSET_INDEX_BACKFILL_ENABLED`, `BackfillRunner`,
which also steps `supply_chain_impact_owner_scope_fill_v2`) still runs from
`startSupplyChainImpactStage2Loops`; all three Stage 2B-1 flags default on
(explicit `=false` opts out for rollback), and cutover still
fails closed until the backfill markers converge. The finding-fact write-stop gate
(`SupplyChainImpactFactWriteStopWatch.Armed`, on-demand `pg_trigger` probe
lazily on first call, cached 30s TTL, no background poller, exporting
`eshu_dp_supply_chain_impact_fact_write_stop_armed` on each fresh read)
remains live, as do the asset dirty-trigger consumer and the cutover-gated
legacy retraction sweep.
