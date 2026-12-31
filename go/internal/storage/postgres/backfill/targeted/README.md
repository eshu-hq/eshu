# Targeted deferred maintenance

This package runs the partition-scoped counterpart of deferred relationship
backfill. `Store` receives the parent's database, clock, worker settings,
phase check, memo gate, queue reopen, and correlation domains. The root
`IngestionStore` keeps the public entry point and builds this store.

The pass derives bounded queries once from shipped whole-pass SQL in
`backfill`. A missing or repeated marker fails at initialization. Inbound
closure discovery streams matched facts one `(scope_id, generation_id)`
partition at a time via `backfill.StreamAnchorScopedRelationshipFactsByPartition`
with `backfill.WithExcludedPartitions`, excluding already-loaded owed partitions (and memo-skipped
owed repository partitions already in `load`) before v3 hydration so a
monorepo's self-matching rows never exhaust `InboundBudget`, resolving ArgoCD
generator config repos per partition and enforcing `InboundBudget` per partition
rather than cumulatively across the fleet while recording total scanned inbound
rows and bytes for
`eshu_dp_deferred_backfill_targeted_inbound_{rows,bytes}_total`. Evidence
writes preserve the backfill batch and fan-in paths. Reopen starts one
transaction, processes relationship and correlation domains, and commits once.
`deployable_unit_correlation`, `workload_materialization`,
`service_catalog_correlation`, `container_image_identity`,
`kubernetes_correlation_materialization`, `kubernetes_topology_materialization`
(both epoch-gated), and
`aws_cloud_runtime_drift` reopen through derived partition-scoped changed-evidence
listings (`DeriveQueryAtMarker`) and report `skipped_unchanged` on unchanged work;
the pass runs under repository catalog churn without refusing and writes memos
only for contributing affected partitions, leaving stale untouched memos for
the sharded backstop (`go/internal/reducer/maintenance/backstop`).
Callbacks use the supplied database or transaction handle. The full pass
rejects a missing phase, gate, or reopen callback, blank reopen query, or
blank/duplicate correlation domain before starting a span or database read.
The exported reopen entrypoint checks its transaction and reopen collaborators
before `Begin`; an empty affected set remains a no-op. The root supplies the
domain list and all production collaborators.

The pass owes its reopen replays the way the whole pass does (family
1b). The root store sets `Backfill.RecordReopenOwed`, so each evidence batch
records the partitions it inserted rows under (site B). Before the memo
publish, the pass revises its memo-hit set with the inserted rows and records
every other contributing partition (site A). The reopen transaction then
deletes, per relationship domain and after that domain's items, the owed rows
of the affected partitions it did not gate out. A failed reopen, a failed
later batch, or a crash after the memo commits leaves the rows owed, and the
next whole pass's bounded wave replays them. The completion line
`deferred_backfill_targeted_completed` and the pass span carry
`owed_recorded` (site A partitions) and `owed_seconds` (site A wall time).

The reopen transaction takes its locks in the whole pass's order, because the
two transactions update the same rows and can run at the same time. Every
domain's items (both relationship and correlation domains) are updated in work
item id order through ordered set-based `ReopenSucceededBatch` (`500`-item
`COLLATE "C"` ascending `FOR NO KEY UPDATE` chunks Stage 2A; hand-built
stores may supply single-row `ReopenSucceeded` instead), matching the whole
pass's bounded wave and `reopenCorrelationDomain`. The listing returns them in `updated_at`
order, and two shared rows updated in opposite orders under flipped snapshots
would deadlock (40P01). After each relationship domain's updates comes that
domain's owed delete. The rules are named L1 to L3 in the root
`ingestion_reopen_owed.go`.

Clearing an owed row must not lose the replay of an item that was mid-run
when the evidence changed. Before each relationship domain's
succeeded listing, `FlagInFlightReplay` sets `cross_scope_replay_required` on
that domain's claimed or running items in the ungated partitions, locked in
work item id `COLLATE "C"` order (L1). The migration 093/365 trigger turns
such an item's succeeded ACK back into `pending` (`cross_scope_replay`). An
ACK that commits while the flag waits on its row drops out of the flag and is
reopened by the listing that follows. `FlagInFlightReplay` is required
whenever `ClearReopenOwed` is set.

Terraform remote state is resolved here, not in
`relationships.DiscoverEvidence`. The pass loads the canonical reader and
owner index once (`backfill.Store.LoadTerraformRemoteState`, required).
`remoteStateClosureReaders` adds each reader whose read resolves to an owed
repository's state key, so an owner that activates after its reader still
writes the edge under the reader's generation. The closure loads the partition
the index observed each read in (`remoteStateReaderPartitions`), not the
reader's current active one: a reader that advanced since the index load then
shows two generations of one scope to the snapshot, which skips it.
`remoteStateAffectedEvidence` emits evidence only for affected readers and
refuses a read observed in a different generation than the one it writes under.
The snapshot guard is built whenever any partition is affected, with or
without catalog anchors. The completion line and span carry
`remote_state_evidence_facts`; `deferred_backfill_terraform_remote_state`
logs the per-direction tallies with `pass=targeted`.
`remote_state_live_test.go` is the live differential for both orders, two
owners, a variable-default owner bucket, a reader that drops the read, and a
reader that advances between the index load and the closure's generation read.

Retraction: `remoteStateClosureReaders` also adds a reader whose key
has several owners when any of them is owed, and `loadStoredRemoteStateReaders`
adds a reader whose stored `TERRAFORM_REMOTE_STATE` evidence, under the
generation the index observed it in, targets an owed repository. The second
query rides `relationship_evidence_generation_idx`; kind and type are bound
from the Go constants. The pass then plans remote-state retraction for affected
readers only (`backfill.TerraformRemoteStateRetractionFor`).
`remote_state_retraction_live_test.go` is the live differential for an owner
that drops the key, an owner that moves it, a second owner that makes it
ambiguous, an idempotent repeat, and a reader superseded mid-pass.

Module-source retraction (#13678): when catalog anchors exist (`hasAnchors`),
the pass also installs `backfill.WithTerraformModuleSourceRetraction` over
`closure.load` minus budget-parked partitions and partitions skipped by the
fact loader's own memo gate (`loadSkipped`, independent of secondary reopen
skip-set lookup failures over `affected \ load`). For each planned partition,
the batch writer deletes stale `TERRAFORM_MODULE_SOURCE` `USES_MODULE` rows
outside the current discovered set, counts deleted rows as changed so
`deployment_mapping` reopens, logs
`deferred_backfill_terraform_module_source_retracted`, and increments
`eshu_dp_relationship_generation_retractions_total{kind="terraform_module_source_evidence_deleted"}`.

Live differentials call the actual root whole and targeted entry points
against isolated PostgreSQL schemas. Shared schema, seed, snapshot, and
comparison logic lives in `postgres/testfixtures`. The proofs cover closure,
SQL rows, outcomes, interleavings, collision losers, and unchanged memo hits.

No metric name, log key, span name, worker setting, lock order, transaction
boundary, or retry behavior changed in the move. The targeted pass still
passes nil instruments to the memo gate.

Per-partition park: a partition whose closure or main fact load
breaches the fact-load budget (the inbound byte budget on the streaming
loader, or the deferred loader's 120s statement timeout — both surface as
`backfill.ErrRelationshipFactLoadBudgetExceeded`) is parked alone: it is not
re-queried later in the pass, its scope leaves the pass snapshot (so the batch
and fan-in guards skip it), the module-source retraction plan, the reopen
skip-set, and the reopen/owed-clear affected list (withholding
`FlagInFlightReplay`, item reopens, and `ClearReopenOwed`), it publishes no
phase and no memo row, and the result reports it in `Parked`. Healthy closure siblings commit and publish in the
same pass. `TargetedMaintenanceReason` classifies the raw budget sentinel
as `fact_load_budget_exceeded`, and when an owed applicable partition is
parked the pass returns `ErrTargetedMaintenanceFactLoadBudgetExceeded` so
`ActivationMaintainer` maps it to `obligation.Hold("fact_load_budget_exceeded", ...)`:
retryable at lease cadence, never a fatal maintenance failure. Every
non-budget error keeps the existing fatal path.

## Verification notes

The review fixes have fresh affected-path race proof: 14 selected top-level
tests passed with zero failures or skips and both root/child package terminals
passed. The six live child proofs include whole-versus-targeted differentials,
interleavings, outcomes, collision losers, closure, and shipped bounded reads.
The run also covers child configuration and tagged telemetry plus root wiring
and reopen telemetry. Its 21 differential fixtures had zero whole-only,
targeted-only, or outside-target changes, with 17 checked evidence additions
and 132 reopened items. The original 21-test run remains historical evidence;
the review-fix run does not claim to rerun all 21 top-level tests.
