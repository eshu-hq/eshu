# `go/internal/storage/postgres/backfill/domain/family`

Resumable sequential physical-block (`ctid`) online backfill for `fact_records.domain_family` (`#11944`, `#12911`).

## Contract

- **Entry point:** `RunPass(ctx, database, opts)` executes one bounded pass under the caller's session advisory lock `(5318, 11944)`.
- **Fast path:** Returns `AlreadyReady: true, Ready: true` in one query when `fact_records_domain_family_v1` is already stamped in `fact_records_domain_family_backfill_markers`.
- **Sequential heap scan:** Reads `BlocksPerBatch` (default `512`, 4 MB of 8 KB heap blocks) via PostgreSQL `Tid Range Scan` (`ctid > $1::tid AND ctid < ($2,1)::tid AND domain_family IS NULL ORDER BY ctid ASC LIMIT $3`), updating matched rows by direct `Tid Scan` (`f.ctid = v.row_ctid AND f.fact_id = v.fact_id AND f.domain_family IS NULL AND f.fact_kind = v.fact_kind`).
- **Fail-closed mapping:** Resolves every scanned `fact_kind` in Go via `facts.DomainFamilyForFactKind`; any unknown kind rolls back the batch without moving the cursor.
- **Durable cursor & legacy upgrade:** Persists `"ctid:(block,offset)"` in `fact_records_domain_family_backfill_progress.cursor_fact_id` (no schema change). Any legacy hex `fact_id` cursor restarts cleanly at `ctid:(0,0)` on the current sweep so already-backfilled blocks are skipped sequentially while preserving the two-sweep clean-verify invariant.
- **Two-sweep completion:** Reaching EOF with `sweep_rows_updated > 0` resets the cursor to `ctid:(0,0)` and increments `sweep_number`; only a full `ctid:(0,0) -> EOF` sweep observing zero `NULL` rows stamps `fact_records_domain_family_v1`. On a partitioned `fact_records` (`relkind = 'p'`) or empty table (`0` blocks), the sweep completes immediately without scanning.
