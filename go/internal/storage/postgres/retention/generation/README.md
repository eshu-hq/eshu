# postgres/retention/generation

Superseded-generation retention pass over Postgres: selects drainable
generations, predrains over-limit chunks, records retention events, and
deletes pruned generations with their facts and key sidecars.

| Symbol | Purpose |
|---|---|
| `GenerationRetentionStore` | Runs `PruneSupersededGenerations`; the only writer that deletes superseded generation rows. Construct with `NewGenerationRetentionStore`. |
| `GenerationRetentionPolicy` | Bounds each pass (batch limits, age cutoffs, hard ceilings). `DefaultGenerationRetentionPolicy` is the shipped default. |
| `GenerationRetentionResult` | Per-pass outcome returned by `PruneSupersededGenerations`. |
| `SelectExpiredGenerations` | Lists expired generations for reporting without deleting. |
| `RowCountsQuery`, `KeyIndexesQuery` | Shared row-count and key-index statements pinned by parent-package guards. |
| `DeleteScopeGenerationsForRetentionQuery`, `PruneContent*ForGenerationsQuery` | Shared delete statements pinned by parent-package guards. |
| `RetentionHashID` | Stable hex identity digest shared with the changed-since ledger. |
| `ExecRowsAffected` | Runs one retention statement and returns its affected row count. |

## Gotchas / invariants

- **Guard-pinned SQL:** the parent `postgres` package pins these statements
  byte-for-byte (terms foreign-key guard, fact delete-key guard, row-count
  and hygiene schema tests). Change a statement only with its guard.
- **Lock order:** the work-row lock runs immediately before the
  `scope_generations` delete in `work_item_id` order; see
  `prune_lock_order_test.go`. Failed-class chunk predrain batches lock
  `scope_generations` `FOR UPDATE SKIP LOCKED` (while keeping
  `ingestion_scopes` `FOR NO KEY UPDATE SKIP LOCKED`) via
  `ChunkPredrainFailedLockQuery` so concurrent FK `FOR KEY SHARE` inserts into
  `fact_work_items` cannot slip past the post-lock work recheck before Batch 1
  commits `status = 'superseded'`.
- **Fact-key indexes required:** the pass refuses the cycle unless the
  retention key indexes are valid; without them each probe scans
  `fact_records` once per candidate key.
- **No upward imports:** this package imports only `db`, sibling `retention`
  leaves, `facts/keys`, `freshness/links`, `coordination`, and contract
  packages — never the parent `postgres` package.
