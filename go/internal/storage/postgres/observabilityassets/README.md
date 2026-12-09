# Observability assets Postgres store

## Purpose

Persists current-state observability asset rows into
`observability_assets_current` (migration `474_observability_pagerduty_read_models.sql`)
for fleet search across dashboards, folders, datasources, alert/recording rules,
contact points, active alerts, scrape targets, log streams, traced services, and
service-graph edges.

## Ownership boundary

Owns transactional SQL persistence, deduplication, deterministic batch ordering,
monotonic fencing, tombstones, and complete-generation pruning for
`observability_assets_current`. Decoding `observability.*` fact payloads and
building allowlisted rows belong to `internal/reducer/obscoverage/assets`.

## Exported surface

- `Store`, `NewStore` — transactional store over `db.ExecQueryer`
- `Store.ReplaceScopeGeneration` — single-transaction batched upsert, tombstone
  delete, and complete-generation stale-row prune
- `Asset`, `Deletion`, `GenerationWrite`, `WriteResult` — write/result contracts
- `ErrTransactionRequired` — sentinel returned when the DB handle cannot open a
  transaction
- `PruneStatus*`, `PruneFenceSource*` — closed outcome/fence labels

See `doc.go` for the full contract.

## Dependencies

Depends on `internal/storage/postgres/array` and `internal/storage/postgres/db`.
Must not import reducer, projector, or query packages.

## Telemetry

Emits no metrics directly; callers (`internal/reducer/obscoverage/assets`)
record `eshu_dp_observability_assets_rows_total{outcome}` and completion logs
from `WriteResult`.

## Gotchas / invariants

- Uses `pg_advisory_xact_lock(hashtextextended('observability_assets_current|' || $1, 0))`
  (never `md5()`) so concurrent writers for one scope serialize without deadlock.
- Upserts, tombstones, and prunes enforce monotonic `(fencing_token, observed_at)`
  ordering so stale retries never regress newer state.
- Only complete generations prune absent rows; partial generations stay additive.
- `scope_id` references `ingestion_scopes(scope_id) ON DELETE CASCADE`
  (retirement census phase 3).

- Known limitation (#12436): pruning runs only when the domain's reducer
  intent fires, and intents are fact-triggered. A later generation in the
  same scope that commits with zero facts for this domain produces no
  intent, so prior rows stay — with their original `generation_id` and
  `observed_at` visible — until the next non-empty generation in that
  scope prunes them. Empty generations do not prune today.

## Related docs

- [Postgres migrations](../migrations/README.md)
- [Observability asset projector](../../../reducer/obscoverage/assets/README.md)
