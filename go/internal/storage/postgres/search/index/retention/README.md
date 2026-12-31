# Search index retention pre-delete

## Purpose

Deletes a superseded generation's `eshu_search_index_terms` and
`eshu_search_index_documents` rows in small committed batches before
generation retention prunes the generation. The retention prune
then deletes the `scope_generations` row with the search index already empty,
so the foreign-key cascade it runs under the scope row lock has nothing to
remove for those tables.

It also takes the orphan census and runs the orphan sweep: it
finds search index `(scope_id, generation_id)` pairs whose
`scope_generations` row is gone and deletes their rows with the same batch
loop. Migration 191 dropped the terms generation foreign key,
so the census and sweep are what remove terms rows a late writer leaves for
a pruned generation; the documents key stays, so its census reads 0.

It also runs the flagged superseded sweep: it lists still-existing
superseded generations the fact-history hold keeps and deletes their terms,
documents, and stats rows with fail-closed batches, oldest first, without
changing the hold. The sweep runs only when the retention runner's
`SearchIndexSupersededSweepEnabled` policy is set (off by default); see
`SweepSuperseded` and the runbook section below.

## Ownership boundary

This leaf owns the batch loop, its SQL, and the per-generation advisory lock
class. It does not choose candidates, decide eligibility policy, or prune
generations: `storage/postgres` (the retention store) reads the candidates,
calls `Pass.Run` before it opens its prune transaction, admits only drained
generations, and calls `TryLockGenerations` inside that transaction. It never
writes search index rows; the reducer projection writer
(`internal/reducer/eshusearch`) does.

## Flow

```mermaid
sequenceDiagram
    participant Store as retention store
    participant Pass as indexretention.Pass
    participant PG as Postgres
    Store->>PG: candidate read (FOR NO KEY UPDATE SKIP LOCKED), ROLLBACK
    loop each candidate, oldest first, within the budget
        loop terms, then documents
            Pass->>PG: BEGIN; try advisory lock; keyset batch DELETE; COMMIT
        end
        Pass->>PG: from-start re-sweep until a page is empty
    end
    Store->>PG: BEGIN prune; select; try advisory locks; re-lock; prune; COMMIT
```

## Exported surface

- `Drain(ctx, db.Beginner, Generation, *Budget) (Report, error)`
- `Pass`, `NewPass`, `(*Pass).Run`, `Drained`, `Report`, `Totals`, `Ran`
- `Budget` (`RowCap`, `Deadline`, `Exhausted`, `Batches`, `Rows`)
- `SweepSuperseded(ctx, Database, deadline, rowCap, logger)
  (SupersededSweep, error)`, `SupersededSweep` (`Candidates`, `RowsSwept` by
  table including `eshu_search_index_stats`, `Batches`, `Unswept`),
  `NewSupersededPass`, `SupersededSweepRowCap` (2,000,000),
  `SupersededSweepCandidateLimit` (1,000), `StatsTable`
- `Generation`, `Report`, `Outcome` and its closed constants
- `TryLockGenerations(ctx, db.Queryer, ids)` for the prune transaction
- `DeleteTermsBatchQuery` and `DeleteDocumentsBatchQuery` (shipped pre-delete
  batch SQL text for live EXPLAIN proofs)
- `BatchRows` (20,000) and `LockClass` (7427)
- Orphans: `TakeCensus(ctx, db.Queryer) (Census, error)`,
  `SweepOrphan(ctx, db.Beginner, Generation, *Budget)`,
  `SweepOrphans(ctx, Database, deadline, rowCap, logger) (OrphanSweep, error)`,
  `NewOrphanPass`, `Database`, `TermsTable`, `DocumentsTable`,
  `OrphanListLimit` (1,000 per relation), `OrphanSweepRowCap` (2,000,000,
  the fallback when the caller's row cap is not positive; the retention
  runner passes the policy's `SearchIndexPredeleteRowCap`, so one cap bounds
  the pre-delete and the sweep). `OrphanSweep.Unswept` adds
  `Census.Unlisted`, the orphans counted past the list limit.
- Size census & online PK reindex:
  `TakePartitionSizeCensus`, `PartitionSize` (`IndexBytesPerRow`),
  `ReindexPartition(ctx, ConnOpener, ReindexRequest) (ReindexReport, error)`,
  `ConnOpener`, `ReindexReport` (carries `CleanupErr` if post-failure cleanup
  fails on both primary and fallback connections), `ReindexOutcome` (`reindexed`,
  `skipped_lock_held`, `skipped_advisory_busy`, `skipped_stale_stats`,
  `failed`), `DefaultReindexTimeout` (`30m`), `DefaultReindexCooldown` (`24h`),
  `DefaultReindexMinIndexBytes` (`4 GiB`),
  `DefaultReindexMaxIndexBytes` (`256 GiB`),
  `DefaultReindexMinIndexBytesPerRow` (`8 KiB`).

See `doc.go` for the contract.

## Dependencies

- `internal/storage/postgres/db` for `Beginner`, `Queryer`, `Rows`.
- `internal/telemetry` for the log keys and phase attribute.
- `github.com/jackc/pgx/v5/pgconn` to classify lock-timeout and deadlock
  errors.
- Tests only: `internal/storage/postgres` (`ApplyBootstrap`) and
  `internal/testutil/postgresproof` for the live proofs.

## Orphan census and sweep

```mermaid
sequenceDiagram
    participant Runner as retention runner
    participant Sweep as indexretention.SweepOrphans
    participant PG as Postgres
    Runner->>Sweep: after the pass, at most once per poll interval
    loop each terms leaf, then documents
        Sweep->>PG: loose index scan over (scope_id, generation_id), anti-join scope_generations
    end
    loop each listed orphan, within the budget
        Sweep->>PG: BEGIN; try advisory lock; keyset batch DELETE if the pair is still missing; COMMIT
    end
```

- The census walks each relation's primary-key prefix with a recursive
  seek, one index descent per pair. A `SELECT DISTINCT` over the table
  read the whole 10M-row leaf (104,476 buffers, 26 s); the shipped walk read
  2,443 buffers on that leaf once vacuumed, and 365,199-486,545 buffers over
  all 64 leaves and the documents table at 31,021 pairs
- Dead index entries a pre-delete left (before VACUUM) are walked once per
  census: 2,800,330 heap fetches on the first walk, then 33,141 buffers for
  the shipped census statement on that leaf once their kill bits are set.
- A sweep batch deletes only while the pair is absent from
  `scope_generations` and the scope's active pointer does not name it,
  re-checked in the batch's snapshot. A generation that exists, in any
  status, loses no row.

## Telemetry

- Logs: `generation retention search index pre-delete completed` per
  generation (scope_id, generation_id, outcome, drained, batches, rows per
  table, duration, sweep seconds); info when rows were deleted or the
  generation did not drain, debug for an empty drained generation.
- Logs: `generation retention search index orphan generation swept` per
  orphan generation, same fields.
- Logs: `generation retention search index superseded batch committed` per
  committed batch (scope_id, generation_id, table, batch_rows_deleted),
  `generation retention search index superseded generation swept` per
  generation, same fields as the pre-delete line plus the stats rows.
- Metrics are emitted by the retention runner from the store's result:
  phases `predelete_search_index` and `sweep_search_index` on
  `eshu_dp_generation_retention_phase_duration_seconds`, rows on
  `eshu_dp_generation_retention_rows_pruned_total{table}`, skip reasons
  `search_index_undrained` and `advisory_lock_busy` on
  `eshu_dp_generation_retention_skipped_total`, and
  `eshu_dp_generation_retention_search_index_batches`. The orphan sweep's
  signals are `eshu_dp_search_index_orphan_generations{table}`,
  `eshu_dp_search_index_orphan_rows_swept_total{table}` and phases
  `census_search_index_orphans` and `sweep_search_index_orphans`.

## Gotchas / invariants

- Every batch statement filters on `scope_id = $1` and `generation_id = $2`
  in both the page and the DELETE. The ctid match is valid only because
  `scope_id` prunes both to one hash leaf; never drop either predicate.
- The terms walk measured Index Scan on the leaf primary key, Index
  Searches 1, and runtime pruning (Subplans Removed: 63) under a generic plan;
  the first and a late batch cost the same.
- A generation is drained only when a from-start page returns no row. A short
  page is not enough: the re-sweep catches a row inserted behind the cursor.
- Every batch is wait-free: before it holds any search row it takes
  `FOR KEY SHARE SKIP LOCKED` on the generation row — the lock its cache
  invalidation needs, taken up front so on upgraded installs the batch's
  lock order matches the repository purge's scope cascade (generation row,
  then search rows) — and
  every page (terms, documents, and the superseded sweep's stats pick) locks
  the rows it deletes `FOR UPDATE SKIP LOCKED`. The purge locks the same
  rows in the opposite order without taking the per-generation advisory
  lock, so this is what keeps the batch out of a lock cycle with it. A held
  generation row, or a short page settled by a lock-free held probe in the
  same transaction, ends the generation `rows_held` (never drained) and a
  later pass retries it; batches that deleted free rows still commit.
  `lock_timeout` (500 ms) is only a backstop for a relation-level lock
  (DDL, `VACUUM FULL`), not the deadlock defence. Live proof:
  `TestDrainSkipsRowsHeldByAnotherSessionLive`,
  `TestSweepSupersededSkipsAHeldStatsRowLive`, and
  `TestPurgeAndDrainInBothArrivalOrdersLive` in `purge_arrival_live_test.go`.
  PostgreSQL fires the `ingestion_scopes` cascade triggers by name, which is
  foreign key creation order, and the baseline squash changed that order: an
  upgraded install (ledger adoption, no DDL replay) cascades the generations
  rows first, so a purge holds the generation row before it reaches the search
  rows; a fresh install cascades the search index tables first. The batch's
  generation-row lock is deadlock-free under both. The live test runs both
  orders (`cascade_order_fixture_test.go` rebuilds the foreign keys and asserts the
  order). Under the fresh order a purge that arrives first parks on the
  documents rows before reaching terms; the drain batch deletes the terms
  pages it can lock and ends `rows_held` with the documents and stats rows
  still in place until the purge is released.
- Never run a batch inside the retention prune transaction or under its scope
  locks.
- Accepted residual (review): the batch eligibility re-check covers
  status, `superseded_at`, the active pointer and live work, not the
  delta-base or uncovered-writer flags. The store filters
  both once, at the candidate read. A generation that flips to protected or
  uncovered mid-drain can lose its search index rows to batches that already
  committed, and the prune then skips it. No answer changes: every search
  index reader joins `ingestion_scopes.active_generation_id`
  (`TestSearchIndexReadersJoinTheActiveGeneration`), a superseded generation
  is never active again, and neither protection reads search index rows (see
  the evidence note). Same class as the re-lock's accepted residual: a flip
  that commits after its snapshot still reaches the prune.
- No terms statement runs under the retention scope lock: migration 191
   dropped the terms generation foreign key, whose cascade walked
  the whole hash leaf. The pre-delete and the sweep are the only removers of
  a pruned generation's terms, so never admit an undrained generation to the
  prune. The documents and stats keys stay. Orphan tests drop the documents
  key only inside their isolated test schema.
- The census interpolates a relation name; it comes only from
  `pg_inherits` as regclass text (PostgreSQL quotes it) or a fixed table
  name, never from input. `ReindexPartition` validates the leaf against
  `eshu_search_index_terms` in `pg_inherits` and resolves the valid PK and any
  invalid `_ccnew`/`_ccold` indexes from catalogs, quoting `"schema"."relname"`.
- `ReindexPartition` always executes `REINDEX INDEX CONCURRENTLY` and cleanup
  `DROP INDEX CONCURRENTLY IF EXISTS` with `lock_timeout = '0'` on a
  dedicated `*sql.Conn`, resets `lock_timeout`/`statement_timeout` to `'0'`
  before returning the connection, and taints ambiguous sessions with
  `driver.ErrBadConn`.
