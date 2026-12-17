# advisory/rollup

Postgres storage layer for the precomputed advisory catalog read model
(`advisory_catalog_rollup`, migration 375, #11492).

## Ownership

This package owns:

- The shared SQL CTE fragments (`cte.go`) used by both the live catalog reader
  (`go/internal/query/supply/chain/advisory/catalog_sql.go`) and the rollup
  recompute queries (`sql.go`), guaranteeing byte-identical catalog columns.
- `Store` (`store.go`, `dirty.go`, `sweep.go`) for maintaining
  `advisory_catalog_rollup`, `advisory_catalog_rollup_packages`,
  `advisory_catalog_rollup_scope_keys`, `advisory_catalog_rollup_state`, and
  draining `advisory_catalog_dirty_scopes`.
- `IsReady` for gating rollup reads against `advisory_catalog_rollup_state`
  (`contract_version = ContractVersion AND backfill_complete = TRUE` and no
  higher contract version present, treating SQLSTATE `42P01` as unready).

## Write safety and lock order

- Every write batch takes a transaction-local `SET LOCAL statement_timeout` and
  a non-blocking `pg_try_advisory_xact_lock` on `RollupWriteAdvisoryLockKey`
  underneath the reducer maintainer's cluster-wide `IntentStore` partition lease.
- Upserts write in ascending `advisory_key` order with an `IS DISTINCT FROM`
  guard so unchanged rows avoid heap churn.
- `DrainDirtyScopes` reads a bounded window of `seq` values ordered by `seq ASC`,
  expands one hop across active GHSA facts and rollup rows for touched
  `advisory_norm` values (handling `advisory_id`/`ghsa_id` vs `cve_id` key
  flips), commits bounded sorted key batches, and deletes only the exact
  observed `seq` values after commit so concurrent uncommitted `BIGSERIAL` rows
  are never dropped.
- `RunFullSweep` streams active grouped rows after the persisted `sweep_cursor`,
  commits bounded sorted key batches while advancing `sweep_cursor`, deletes
  stale keys in each committed range and tail, and flips
  `backfill_complete = TRUE` on completion.

## Invalidation contract and freshness bound

- Dirty-scope capture runs only on `ingestion_scopes` (`active_generation_id`
  updates and deletes) and `scope_generations` (`status` transitions), with zero
  triggers on `fact_records` to avoid hot-path write amplification. Migration
  426 (#12104) widens both capture functions so any scope kind carrying
  `vulnerability.cve`, `vulnerability.affected_package`, or
  `vulnerability.known_exploited` facts (or holding existing keys in
  `advisory_catalog_rollup_scope_keys`) is marked dirty on activation,
  rotation, retirement, and deletion, while `scope_kind =
  'vulnerability_intelligence'` keeps its zero-probe fast path.
- This relies on per-generation immutability for vulnerability-intelligence
  producers (`vulnerability.cve`, `vulnerability.affected_package`,
  `vulnerability.known_exploited`): normal collector publishes activate a new
  generation and rotate `active_generation_id`.
- Any out-of-band same-generation in-place payload overwrite via
  `ON CONFLICT (domain_family, fact_id) DO UPDATE` that does not rotate the active generation
  or transition generation status is reconciled within the maintainer's
  periodic 6-hour full resweep (`RunFullSweep`).

## Telemetry

Storage methods return typed `DrainResult` and `SweepResult` counts; the owning
reducer maintainer (`go/internal/reducer/advisory/rollup`) emits metrics, spans,
and structured logs.
