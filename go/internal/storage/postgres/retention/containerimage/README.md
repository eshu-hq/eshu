# storage/postgres/retention/containerimage

Package `containerimageretention` garbage-collects unreferenced
`container_image_identity_support_sets` rows and their child
`container_image_identity_supports` rows in bounded, wait-free committed
batches (#12152). The reducer generation retention runner calls it after the
relationship retention sweep, outside the prune transaction, through the
`ContainerImageSupportSweeper` port in `reducer/maintenance/retention`.

## Eligibility contract

A support set `s` is eligible for deletion only when all three predicates hold
both at census time and again at write time inside every delete CTE:

1. `s.created_at < now() - grace` (default grace window: `1h`),
2. `NOT EXISTS (SELECT 1 FROM container_image_identity_scope_state st WHERE st.active_set_id = s.set_id)`,
3. `NOT EXISTS (SELECT 1 FROM container_image_identity_scope_state st WHERE st.last_set_id = s.set_id)`.

Both `active_set_id` and `last_set_id` are protected because activation resets
`active_set_id` to `NULL` while preserving `last_set_id` for semantic-diff
comparisons (#8284, #11920) and warning-held prior support loads. Migration 425
adds `container_image_identity_scope_state_last_set_idx` alongside the existing
`active_set_id` partial index so both anti-joins stay index-backed.

## What it does

| Function | Role |
| --- | --- |
| `TakeCensus` | Lists unreferenced support sets older than the grace window in one read-only transaction under a 60 s local `statement_timeout` (saturating at `CensusListLimit = 5000`). |
| `Sweep` | Runs `TakeCensus`; when `Options.Deletes` is true, deletes child `container_image_identity_supports` rows in bounded transactions (`<= 10,000` rows/tx) before deleting empty `container_image_identity_support_sets` rows. |

`Options.Deletes` defaults to `false`. With deletes off, `Sweep` runs only the
read-only census and sends no `DELETE`.

## Batch and lock doctrine

One transaction per batch of up to `BatchSets` (50) sets:

1. `SELECT set_config('lock_timeout', '500ms', true)` — bounds relation-level
   waits (DDL / `VACUUM FULL`); never zero.
2. Per-set `pg_try_advisory_xact_lock(12152, hashtext(set_id_hex))` (`LockClass = 12152`)
   so concurrent reducer replicas never contend on the same support set.
3. Classification locks eligible `container_image_identity_support_sets` rows
   `FOR UPDATE OF s SKIP LOCKED` inside a materialized CTE.
4. Child delete picks up to `BatchRows` (`<= 10,000`) `container_image_identity_supports`
   rows `FOR UPDATE OF sup SKIP LOCKED` inside a materialized CTE with
   write-time grace and `NOT EXISTS` (`active_set_id` and `last_set_id`)
   rechecks, then deletes exactly those picked rows.
5. Parent delete picks empty `container_image_identity_support_sets` rows
   `FOR UPDATE OF s SKIP LOCKED` inside a materialized CTE re-asserting grace,
   `NOT EXISTS(active_set_id)`, `NOT EXISTS(last_set_id)`, and
   `NOT EXISTS(child supports)`.
6. Settle read identifies claimed sets that still have rows: if the child
   delete hit `BatchRows`, those sets continue in subsequent bounded
   transactions inside the same pass; otherwise another session holds them and
   they are counted `lock_busy`.

A `55P03` (`lock_timeout`) rolls back the batch, counts every set in the batch
as `lock_timeout`, and continues with the next batch. Any other error
(including `40P01` deadlock) aborts the pass visibly.

## Telemetry

The retention runner records `eshu_dp_retention_container_image_support_*`
metrics and pass logs. This package owns the pass span
`generation_retention.container_image_support_sweep`, the
`generation_retention.container_image_support_batch` span event, and per-batch
structured log lines. No set or scope identifier is ever a metric label.
