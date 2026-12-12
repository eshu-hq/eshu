# internal/reducer/intents/shared/worker

## Purpose

The shared-projection substrate: the generic partition worker, runner,
lease heartbeat, batch selection, readiness/presence gating, and
repo-refresh-fence machinery every generic shared-projection domain
(code_calls, repo_dependency, handles_route, runs_in, rationale,
inheritance, sql_relationships, shell_exec, documentation, codeowners,
submodule pins, workload_dependency, deployable_unit_edges) is drained
through (issue #6061).

It exists so this machinery can live outside the reducer root without
importing it. The root imports the families that need this substrate, so
this package staying in the root package was the single largest blocker to
splitting those families into subpackages: 23-plus domains and the dedicated
projection runners (code-call and repo-dependency) depend on it.

## Ownership boundary

**Owns:** `ProcessPartitionOnce` (claim lease, select batch, retract/write
edges, mark completed, release lease), `SelectPartitionBatch`,
`Runner` (the long-lived polling loop across domains and
partitions), the lease heartbeat, the indexed/legacy partition candidate
readers, batch dedup and authoritative-generation filtering, readiness and
property-keyed presence gating (`FilterRowsByReadiness`,
`filterRowsByTargetPresence`), the repo-wide-retract fence
(`PlanRepoWideRetractWork` and its helpers), the runner's env-var
configuration, and its telemetry.

**Does not own:** intent row shape and identity (`sharedintent`), readiness
phase/keyspace vocabulary and presence-key derivations (`gpphase`), the
Domain catalog (`contract`), or the dedicated projection runners that
drive it: `code/call/projection`, and the repo-dependency runner, which
still lives at the reducer root.

## Exported surface

See [doc.go](doc.go) for the full list. The headline entry points are
`ProcessPartitionOnce`, `SelectPartitionBatch`, `Runner`, and
`LoadConfig`. This package's own exported names drop the Shared/SharedProjection
prefix that stuttered against its own `intents/shared/worker` path (issue
#6061's naming pass): `Runner`, `RunnerConfig`, `LoadConfig`, `IntentReader`,
`PartitionCandidateReader`, `UnhashedCandidateReader`,
`SupersededGenerationReader`, `RefreshFenceLookup`,
`ReadinessPhase`, `Domains`, `AcceptanceTelemetry`, `AcceptanceLookupEvent`,
`RecordStepDurations`, `MaxIntentWaitSeconds`, `DefaultPollInterval`,
`DefaultLeaseOwnerPrefix`, `ReadinessKeyspace`, and
`GraphProjectionPhaseKeyForRow`. `LatestIntentsByRepoAndPartition` and
`FilterAuthoritativeIntents` do not stutter and keep their names. The
reducer root keeps a type alias or thin forwarder under its ORIGINAL
(pre-#6061) spelling only for the names that still have a caller outside
this package's own tests — e.g. `SharedProjectionRunner` aliases `Runner`,
`LoadSharedProjectionConfig` forwards to `LoadConfig`. The H5 root-remnant
fold (issue #6061 decision D12) deleted the root forwarders for
`SelectPartitionBatch`, `FilterRowsByReadiness`, `ReadinessPhase`,
`ReadinessKeyspace`, `RowUsesRefreshFence`, `PlanRepoWideRetractWork`, and
`GraphProjectionPhaseKeyForRow`: their only callers were the reducer
root's own tests and one production file
(`repo_dependency_projection_concurrency_proof.go`), so those now name
this package directly instead of going through a forwarder.

## Dependencies

`internal/reducer/sharedintent`, `internal/reducer/gpphase`,
`internal/reducer/contract`, `internal/reducer/payloadcore`,
`internal/reducer/inheritance` (one evidence-source constant),
`internal/cpubudget`, `internal/telemetry`, `go.opentelemetry.io/otel/{trace,metric}`,
and the standard library. **This package must never import
`internal/reducer`**, directly or transitively — that would recreate the
cycle this package exists to break.

## Telemetry

Registers no instruments of its own; it records through the
`*telemetry.Instruments` a caller supplies (`SharedProjectionIntentWaitDuration`,
`SharedProjectionProcessingDuration`, `SharedProjectionCycles`,
`CanonicalWriteDuration`, `SharedProjectionPartitionProcessingDuration`,
`SharedProjectionIntentsCompleted`, `SharedProjectionStepDuration`,
`SharedProjectionPartitionHeartbeatMissed`, `SharedAcceptanceLookupDuration`,
`SharedAcceptanceLookupErrors`, `SharedProjectionStaleIntents`, plus the
#7724 visit/backoff/prefetch family: `SharedProjectionPartitionVisits`,
`SharedProjectionPartitionBackoff`, `SharedProjectionCycleBackoff`,
`SharedProjectionPartitionsAtMaxBackoff`, `SharedProjectionPrefetchKeys`,
`SharedProjectionPrefetchQueries`, `SharedProjectionPrefetchRows`,
`SharedProjectionPrefetchCacheHits`, `SharedProjectionPrefetchDuration`,
`SharedProjectionSelectionRounds`).
`SharedProjectionStaleIntents` carries a closed `reason` attribute:
`acceptance_mismatch` or `generation_superseded` (#7121).

## Gotchas / invariants

**One-way import rule.** This package and `internal/reducer/intents/phase/repair`
must never import `internal/reducer`. `go list` should show no edge back to
the root; a `go list -f '{{join .Imports " "}}'` grep for the root import
path is the check.

**The heartbeat/release ordering is load-bearing.** `ProcessPartitionOnce`'s
`stopHeartbeat()` must run before `ReleasePartitionLease`. The claim,
heartbeat renewals, and release each run on a context that survives shutdown
cancellation, bounded at 10s, so a stalled database can delay shutdown by up
to 20s (10s claim + 10s release; #12560). `ReleasePartitionLease` begins its
transaction on the release context, so its `COMMIT` is bounded too. Every
claim error is followed by an owner-scoped release, because a claim can
commit before it errors — a release failure WARN carries `domain`,
`partition_id`, `partition_count`, `lease_owner`, and `release_trigger`
(`claim_error` with `claim_error`, or `cycle_exit`). A renewal still in
flight when the heartbeat stops runs to completion. A renewal error that
lands after stop is logged once at INFO
(`dropped late partition lease renewal error after heartbeat stop`, #12606)
and otherwise dropped: no error class proves the lease was lost and the
cycle's release follows, so it does not increment
`SharedProjectionPartitionHeartbeatMissed`, log an ERROR, or join the cycle's
error. A refusal is always reported, even after stop: it means another owner
holds the lease, so it increments the counter, logs an ERROR, and joins the
cycle's error. See the inline comment on `ProcessPartitionOnce`
before reordering this.

**Readiness-blocked intents of a superseded generation drain (#7121).** When
the `IntentReader` also implements `SupersededGenerationReader`,
`SelectPartitionBatch` runs the acceptance filter, dedupe, and readiness gate
first, then makes one bounded lookup over the distinct generation ids of the
BLOCKED rows only (skipped when nothing is blocked) and moves the blocked rows
whose scope generation is `superseded` and has no in-flight producer into
`StaleIDs`, out of `BlockedRows`. The reader reports a generation only when no
`fact_work_items` row of it and no `graph_projection_phase_repair_queue` row of
it can still publish the prerequisite phase: a reducer item that is
`claimed`/`running` (re-claimed when its lease expires), a projector item that is
`pending`/`retrying`/`claimed`/`running`, or a live phase-repair row (a failed
phase publish awaiting `repair.Repairer`). After the lookup, readiness is re-read
for only the rows about to drain (`drainSupersededBlockedRows`), so a producer
that published between the first readiness read and the lookup keeps its row: it
projects instead of draining. The re-check is one extra bounded round trip, only
when there are rows to drain. Both reducer
claim statements supersede unleased older-generation reducer rows instead of
claiming them, so superseded with no in-flight producer means the phase row is
never published and the gate would block those rows forever. A producer already
in flight when the successor activated (for example `workload_materialization`
mid-run) defers the drain: if it publishes, the row is ready and projects; if
it ends without publishing, a later pass drains it. This applies to every gated
domain this package serves, by `ReadinessPhase`: `runs_in`/`handles_route`
(`workload_materialization`), `invokes_cloud_action`/`inheritance_edges`/
`sql_relationships`/`shell_exec`/`rationale_edges` (`canonical_nodes`, produced
by the projector), and `documentation_edges` (`semantic_nodes`); `code_calls`
selects through its own runner and is not drained. Ready rows (phase row published) and terminal rows
on a superseded generation are NOT drained and still project: a delta
successor (`scope_generations.is_delta`) carries only changed-file facts and a
file-scoped retract, so it never re-emits an untouched file's edge, and
draining a ready row would lose that edge permanently. Drained rows count as
progress, so a window full of orphans returns a batch instead of widening the
scan toward the cap. The predicate is the terminal
`superseded` status, not "not the active generation": a pending generation's
intents are selectable before it activates and must not be dropped. A reader
without the port keeps the old behavior; a lookup error fails the selection.
`PartitionBatchResult.SupersededGenerationCount` and
`PartitionProcessResult.SupersededGenerationIntents` carry the subset of the
stale count that came from this drain. Because the drained rows leave
`BlockedRows`, `blocked_count` and `blocked_intent_wait_seconds` describe only
generations that are not superseded, so a large blocked wait is a real
prerequisite-phase stall; a row deferred for an in-flight producer stays in those
metrics. Accepted residuals that can still lose a drained edge: a reducer claim
whose snapshot predates the successor's activation committing after the lookup
(one claim statement, delta successor only); admin projector replay of a
superseded generation, which has no generation fence (#7130); and Ack
re-activating a superseded generation, because the SQL does not enforce that
`superseded` is terminal on every writer (#7130).

**The repo-wide-retract fence only engages for the fenced domain set**
(`sharedintent.DomainHasRepoWideRetract`). A domain added to that set without
a matching change in `internal/storage/cypher`'s `wholeScopeRetractDomains`
table gets the #6166 over-delete.

**Prefetches batch; readiness caches across rounds; acceptance never does
(#7724).** The storage prefetches resolve one UNNEST/JOIN query per 1000
distinct keys. Within one `SelectPartitionBatch` call the readiness
answers cache across widen rounds (delta-only re-queries). Acceptance is
re-queried fresh every round, and the #7121 drain re-read bypasses the
cache — a stale cached answer on either path can complete a live row as
stale and lose its edge permanently. Widening still runs to the cap with
no early stop.

**Per-partition backoff paces idle cells; the global loop does not pin on
blocked rows (#7724).** Each `(domain, partition)` cell gets K=2
full-cadence unproductive visits, then `min(poll*2^(n-K), T_max)` with
`T_max` defaulting to 30s (`ESHU_SHARED_PROJECTION_PARTITION_BACKOFF_MAX`,
hard cap 5m). Any completion resets the cell; lease-miss and error visits
hold it. The global poll interval doubles on consecutive zero-completion
cycles regardless of blocked counts. `Runner.BackoffState()` is the debug
API; `blocked_count` / `blocked_intent_wait_seconds` stay the
stall signals, distinct from backoff.

## Related docs

- `go/internal/reducer/README.md` — the root package and its subpackage inventory
- `go/internal/reducer/sharedintent/README.md` — the intent row shape and ports this package drains
- `go/internal/reducer/gpphase/README.md` — the readiness phase/keyspace vocabulary and presence-key derivations
