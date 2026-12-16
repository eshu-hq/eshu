# internal/storage/postgres/partitionbackfill

Resumable online backfill that copies live `fact_records` into migration
517's shadow `PARTITION BY LIST (domain_family)` parent and stamps
`fact_records_partition_shadow_ready_v1` once the shadow is indexed,
delta-drained, and equivalence-verified (#11944 Stage 2B PR4a part 2).

## Exported surface

- `Config` -- per-pass bounds (`BatchSize`, `MaxBatches`, `DeltaBatchSize`)
  plus a `Logger`; zero values select `DefaultBatchSize` (1000),
  `DefaultMaxBatches` (25), `DefaultDeltaBatchSize` (1000).
- `Report` -- per-pass outcome: end `Phase`, `RowsCopied`, `IndexesBuilt`,
  `DeltasReplayed`, `VerifyChunks`, `VerifyMismatches`, `Ready`,
  `AlreadyReady`, `MarkedReady`, `CursorFactID`.
- `RunPass(ctx, db, cfg)` -- one bounded pass of the backfill; `db` must
  also satisfy `db.Beginner`. Fails closed when migration 517/517b has not
  applied or live `fact_records` is already partitioned.
- `ShadowReady(ctx, q)` -- whether the ready marker is stamped.
- `ReadyMarker` (`fact_records_partition_shadow_ready_v1`) and
  `ContractVersion` (`1`) -- the marker row identity.

## Phase contract

| Phase | Work units | Exit |
| --- | --- | --- |
| `copy` | Keyset `INSERT ... ON CONFLICT (domain_family, fact_id) DO NOTHING` batches over `fact_records` ordered by `fact_id` | Exhausted scan advances to `indexes` |
| `indexes` | One secondary-index build per unit from `pg_index` + `pg_get_indexdef` (parent-attached for the 3 kind-less globals, leaf-local otherwise), then both outbound FKs `NOT VALID` under `lock_timeout = '5s'`, then parent `ANALYZE` | Advances to `delta_drain` without validating |
| `delta_drain` | Seq-ordered delta batches reconciled against live truth (upsert present, delete absent); deletes exactly the replayed `seq = ANY(...)` set | Empty delta table advances to `validate_fks` |
| `validate_fks` | `VALIDATE CONSTRAINT` on both outbound FKs after the drain reports zero pending deltas | Both validated advances to `verify`; a `23503` routes back to `delta_drain` |
| `verify` | Bounded `fact_id` chunks compared by `COUNT(*)` plus deterministic row hash in one snapshot; chunks with active deltas route to `delta_drain`, mismatches re-copy once then fail closed | Exhausted sweep with zero pending deltas and zero tail shadow rows stamps the marker |

Verify returning to `delta_drain` restarts the sweep from the empty cursor
(the drain's return path resets it). Every phase transition and every work
unit is idempotent, so retries and concurrent passes converge through the
`fact_records_partition_backfill_progress` row `FOR UPDATE`.

## Invariants

- Fail closed: an unmapped `fact_kind` literal in a live index predicate,
  an unexpected kind-less index, a non-PK unique index, a truncated index
  name collision, or a verify mismatch that a chunk re-copy cannot repair
  aborts the pass instead of stamping ready.
- Never stamp ready while tail orphans exist: the sweep finish deletes
  shadow rows past the cursor that are absent on live and routes back to
  `delta_drain` for a full re-sweep.
- Leadership serializes on advisory lock `(5318, 11945)`; the pass itself
  never takes it and stays `MaxOpenConns=1`-safe.
