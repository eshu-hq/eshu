// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

# AGENTS.md — backfill guidance for LLM assistants

## Read first

1. `go/internal/storage/postgres/backfill/doc.go` — engine contract and the
   `Store` seam
2. `go/internal/storage/postgres/backfill/store.go` — `Store` fields, the
   root-supplied constructors, and the post-commit phase wake seam
3. `go/internal/storage/postgres/backfill/engine.go` — pass shape
   (`RunAllRelationshipEvidence`, batch walk, fan-in)
4. `go/internal/storage/postgres/ingestion_backfill_seam.go` — root side of
   the seam (`backfillStore`, post-commit tx, skip orchestration)
5. `go/internal/storage/postgres/README.md` and `AGENTS.md` — parent package
   invariants (idempotency, lock order, dedupe fencing)

## Invariants this package enforces

- **No parent import** — the engine imports `db`, `facts`,
  `relationships`, `scope`, `telemetry`, never the parent
  postgres package. Root-owned behavior arrives through `Store`
  constructors.
- **Post-commit phase wake (#11104)** — `publishDeferredBackfillPartition`
  calls `Store.WakePhaseWaitsAfterCommit` once, after its transaction
  commits, with exactly the readiness row it published; never before the
  commit, never for a skipped or failed partition
  (`TestFanInPostCommitWakeRunsAfterCommitOnly`). The seam returns nothing:
  the root logs and meters a failure because the publication already
  committed. Do not move the re-wake into the transaction: the in-tx exact
  wake already runs there, and a waiter that parks inside the open window is
  reopened only by the post-commit call.
- **Post-commit hook (#11624)** — a `PhaseStore` that also implements
  `PostCommitHook` gets `AfterCommit` once, after the partition's commit
  succeeded (`TestFanInPostCommitHookRunsAfterCommitOnly`). The root phase
  store holds its waiting-wake requeue counts until then, so a rolled-back
  partition never counts. Call it only after `Commit`.
- **Partition-keyed publication** — one readiness row and one memo row per
  distinct (scope, generation) partition, never per repository or per
  batch. The hermetic dupkey tests pin this without a database; the live
  proof pins it against real `ON CONFLICT` semantics.
- **Differentials derive, never copy** — root proofs bind the shipped
  constants and exported arg builders. Do not freeze SQL by hand.
- **Test placement** — fake-driven engine tests stay `package backfill`
  with local doubles (`fakes_test.go`); targeted engine proofs live in the `targeted` child package. External
  child tests may call root `IngestionStore` entry points.

- **Successor guard sizing is like for like (#8750)** — `DecideSuccessor`
  compares a full successor with the prior's collector rows only and sizes a
  git delta by its file-level union against its anchor. Do not feed it a
  count that includes `reducer_`-prefixed rows, and do not size a delta by
  its own stream. The zero-query lower bound may only send a delta to the
  probe, never refuse it. The prior is the larger of the duplicate-check
  candidate and the scope's active generation (#8750 F1), chosen in the
  root's `successorPriorForGuard`; keep `DecideSuccessor` pure and never
  size the prior on a pending generation alone. The root re-reads and, on a
  change, re-sizes that prior on the commit transaction after the scope row
  lock (#8750 window, `recheckSuccessorPrior`); `DecideSuccessor` must not
  read anything itself. Add a rule by extending the closed
  `telemetry.SuccessorGuardRule*` set (and the coverage doc) in the same
  change.
- **Block telemetry is a closed set** — the `Block*` constants in
  `block_telemetry.go` are the nine blocks of #8082. A failed block ends its
  span with the error, emits one `deferred_backfill_block_failed` line, and
  records no histogram sample; a non-fatal degrade (the memo gate falling back
  to a full load) ends the block with `EndDegraded`: span Error with
  `fallback=true`, one `deferred_backfill_block_degraded` line, histogram
  sample kept, and never a failed line. Never put a scope or
  repository ID on a block. The pass tracer reaches helpers through the
  context (`withBlockTelemetry`), so helpers called from the targeted pass
  stay silent.

- **Unchanged partitions are not republished** (#8082) — the whole-pass fan-in
  skips a partition only when it was a start-of-pass memo hit, got no inserted
  evidence row, its scope is still on that generation, and it still has its
  readiness row. Keep all four conditions; a moved generation must reach the
  locked path so it keeps `generation_advanced_since_batch`.
  Keep `PublishDeferredBackfillPartitions` (the partition-scoped pass's entry)
  publishing every partition. A failed readiness check must fall back to
  publishing all partitions, never to skipping them.
- **No memo before its owed rows (#11728 F2)** — in a whole pass, no memo
  row is published before its partition's maintenance reopen owed rows
  commit. `RecordReopenOwedBeforeFanIn` (site A) runs on the autocommit
  handle after the batches and before `publishChangedDeferredBackfillPartitions`,
  and its error stops the fan-in; `recordReopenOwedInBatch` (site B) is the
  last statement of each evidence batch transaction. Both only insert, in
  sorted order. Never move them after the fan-in or into a fan-in
  transaction, and never swallow their error. `Store.RecordReopenOwed` is
  set only by the root `RunDeferredRelationshipMaintenance`, deliberately not
  in `backfillStore` (`TestBackfillWithoutOwedConsumerSendsNoOwedStatements`).
  The periodic pass never hands the reopen a nil skip-set
  (`RunDeferredRelationshipMaintenance` turns the engine's nil, from a memo
  lookup error, zero partitions, or no anchor, into an empty non-nil set,
  #11593), so the bounded wave applies to those passes too
  (`TestMaintenanceReopenMemoGateLookupErrorRunsBoundedWave`). Only
  bootstrap-index's `Reopen*` phases pass nil.
  The targeted pass holds the same invariant (#11728 family 1b): the root
  `targetedStore()` sets the seam on its own copy, `targeted/write.go` calls
  site A before `PublishDeferredBackfillPartitions`, and its reopen deletes
  only the owed rows it replayed (`targeted/AGENTS.md`). bootstrap-index
  does NOT: it has the memo-then-reopen window, recovered by its retry's nil
  skip-set (`TestBootstrapRetryReplaysAfterFailedReopen`), and the
  bootstrap-then-periodic window is accepted as bounded by that rerun. Do
  not add owed wiring there without a new ruling.

## Change guidance

- Keep `Store` fields behind the seam: a new durable collaborator needs a
  constructor field, a recording fake in `fakes_test.go`, and root wiring
  in `backfillStore`.
- A behavior change needs a failing test first; a refactor needs proof the
  existing contract holds (hermetic suite plus the root suite).
- Exported SQL or arg surface changes must keep the root differentials
  green; they assert on the shipped text.
- New files carry the MIT SPDX header. Keep every file under 500 lines;
  the parent directory is over the dirgate cap, so a new file
  there needs a `Dirgate-Growth:` trailer (`go/cmd/dirgate`).
- Run `go test ./internal/storage/postgres/backfill/ ./internal/storage/postgres/`
  from `go/` before handing off.
