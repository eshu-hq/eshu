# AGENTS.md — targeted backfill

Read the root and `backfill/AGENTS.md` first. Keep this package parent-free:
it may import `backfill` and lower-level contracts, never `postgres`.

Preserve exact shipped SQL derivations, batch sizing, worker count, lock order,
fan-in behavior, one reopen transaction, and all outcome and telemetry strings.
Parent callbacks must use the supplied database or transaction and must not
begin or commit their own transaction. Keep correlation domains root-owned.

Engine proofs belong here. Use real root entry points through external
`targeted_test` for whole-versus-scoped comparisons. Keep fixture SQL and
comparison logic in one parent-free implementation. Do not replace the whole
arm with a direct backfill engine call.

A hand-built `Store` must supply DB, Beginner, PhaseCommitted, GateReopen,
ReopenSucceededBatch (preferred) or ReopenSucceeded, all three nonblank narrowed
queries, and a nonempty list of unique, nonblank correlation domains. The full pass rejects missing values
before span or database work. Standalone reopen needs Beginner, reopen
callbacks, queries, and domains; empty affected input returns before validation.
Keep the domain membership list in the root constructor, not in this child.

Owed rows (#11728 family 1b): no memo row of this pass is published before its
partitions' maintenance reopen owed rows commit. Keep site A
(`RecordReopenOwedBeforeFanIn`) in `writeTargetedMaintenanceEvidence`, after
the skip-set revision and before `PublishDeferredBackfillPartitions`, and stop
the pass on its error. Keep the reopen's `ClearReopenOwed` per relationship
domain, after that domain's `ReopenSucceededBatch` (or fallback `ReopenSucceeded`)
reopen updates, over the affected
partitions outside the skip-set only; never send an owed insert from the
reopen and never clear a gated-out partition (the whole pass replays it). A
store that sets `Backfill.RecordReopenOwed` must set `ClearReopenOwed`
(`validatePassConfig`). Proofs: `reopen_owed_test.go`,
`reopen_owed_order_test.go`, and the root
`ingestion_reopen_targeted_owed_test.go`.

Lock order: the reopen transaction updates the same `fact_work_items` and owed
rows as the whole pass's reopen transaction, so it must keep the whole pass's
lock order. The rules L1 to L3 are defined on `runMaintenanceReopenWave` and
`maintenanceReopenOwedDomains` in the root `ingestion_reopen_owed.go`. Reopen
every domain's items — both relationship domains' gate output and correlation
domains' listed ids — in work item id order (L1, via `sortedWorkItemIDs`,
matching the whole pass's `planMaintenanceReopenWave` and
`reopenCorrelationDomain`), never in listing (`updated_at`) order. Keep the
domain order (L2) and the owed delete as each relationship domain's last
statement. Proofs: `reopen_lock_order_test.go` and the root
`ingestion_reopen_owed_targeted_interleave_live_test.go`.
