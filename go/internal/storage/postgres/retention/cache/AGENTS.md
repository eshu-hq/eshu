# AGENTS.md — storage/postgres/retention/cache

## Read first

1. `README.md` and `doc.go` in this directory.
2. `../statements/row_count_cache.go` for the SQL statements and sentinel keys.
3. `../../generation_retention_row_counts_sql.go` for the authoritative oracle
   query that `derive.go` derives from.

## Invariants

- Never import the parent `postgres` package; `postgres` imports this leaf.
- Never hand-copy oracle arms. `DeriveQueries` / `NewQueries` must derive
  `OwnedQuery`, `VolatileQuery`, `DoomedFilesQuery`, `DoomedEntitiesQuery`,
  `OwnedTables`, `VolatileTables`, and `SchemaVersion` directly from
  `generationRetentionRowCountsQuery` and fail closed on malformed or duplicate
  arms.
- Never cache volatile externally-mutated tables (`VolatileTables()`) or the
  five batch-dependent content-attribution tables (`ContentTables()`).
- Never acquire cache write locks inside the caller's outer retention
  transaction `tx`; cache fill runs out-of-band on `cacheFillDB` with a short
  `lock_timeout` and best-effort skip on `55P03` / `40P01`.
- Lock order across every cache writer and migration 403 trigger must stay
  `scope_generations (COLLATE "C") -> cache.__epoch (COLLATE "C") -> cache.* (COLLATE "C")`.
- Require `__complete == Queries.SchemaVersion` for cache hits and filter
  hydrated table keys to `Queries.IsOwnedTable`.
- Every pre-delete mutator (`predrainChunkBatch` and `search/index/retention`)
  must call `Invalidate` inside its committing transaction whenever rows are
  deleted.

## Verification

```bash
cd go && go test -race ./internal/storage/postgres/retention/cache -count=1
```
