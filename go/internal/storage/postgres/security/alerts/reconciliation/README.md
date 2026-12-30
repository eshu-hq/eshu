# internal/storage/postgres/security/alerts/reconciliation

Postgres persistence store for the reducer-maintained
`security_alert_reconciliations_current` scalar read model
(`004_security_alert_reconciliations_current.sql`).

## Purpose

Maintains compact, indexed scalar rows for active `reducer_security_alert_reconciliation`
decisions so `/api/v0/supply-chain/security-alerts/reconciliations/count` and
`/inventory` serve directly from `security_alert_reconciliations_current`
without per-scope LATERAL probes or TOASTed `fact_records.payload` extraction.

## Exported surface

- `Store` / `NewStore` — transaction-safe writer over `db.ExecQueryer` (requires `db.Beginner`).
- `Store.UpsertGenerationRows` — validates, normalizes, deduplicates, groups by `(scope_id, generation_id)` in deterministic scope order, batch-upserts in 500-row `UNNEST` chunks, and prunes superseded generations for active scopes.
- `Store.PruneSupersededGenerations` — prunes superseded generations for an empty active generation under the same per-scope advisory lock and active-generation check.
- `Row` — typed scalar read-model row matching `security_alert_reconciliations_current`.
- `WriteResult` — counts of upserted rows, pruned superseded rows, and skipped superseded scopes.
- `ErrTransactionRequired` — returned when `Store.DB` does not implement `db.Beginner`.

## Dependencies

- `internal/storage/postgres/array` — PostgreSQL text array bindings for `UNNEST`.
- `internal/storage/postgres/db` — `ExecQueryer`, `Beginner`, `Transaction`, `Queryer`, `Executor`, and `WithQuerySummary`.

## Telemetry

Queries carry explicit `db.WithQuerySummary` tags (`security_alert_reconciliations.upsert_generation_rows` and `security_alert_reconciliations.prune_superseded_generations`), recorded through the shared `eshu_dp_postgres_query_duration_seconds` histogram and Postgres query spans when backed by `InstrumentedDB`.

## Invariants

- Each write transaction holds at most one per-scope advisory lock (`security_alert_reconciliations_current|<scope_id>`), preventing lock-order deadlocks across concurrent workers and multi-scope batches.
- Inside the lock, `ingestion_scopes.active_generation_id` is checked: if another generation is active, the write is skipped (`SupersededScopes++`) so late retries never overwrite or prune a newer generation.
- Superseded-generation pruning deletes strictly `WHERE scope_id = $1 AND generation_id <> $2` only when `active_generation_id == generationID`, preserving concurrent partitions and incremental ready writes within the same `(scope_id, generation_id)`.
- `cve_ids` and `ghsa_ids` are trimmed, deduplicated, and sorted deterministically before persistence.

## Verification

```bash
(cd go && go test -race -count=1 ./internal/storage/postgres/security/alerts/reconciliation/...)
```
