# Generation Retention Row Count Cache (`storage/postgres/retention/cache`)

## Purpose

Eliminates repeated 48-arm multi-table scans in `GenerationRetentionStore.countRows`
(#11937) by caching per-generation counts of closed-mutator generation-owned
tables in `generation_retention_row_count_cache` (migration 402), while querying
volatile externally-mutated tables live in a compact `VolatileQuery` so every
call preserves exact `EXCEPT ALL = 0/0` parity with the full oracle
`generationRetentionRowCountsQuery`.

## Architecture

- **Fail-closed derivation (`derive.go`):** `NewQueries` / `DeriveQueries`
  derives four disjoint queries directly from the shipped
  `generationRetentionRowCountsQuery` string at initialization:
  1. `OwnedQuery` (25 closed-mutator cacheable tables) + `SchemaVersion`
     (deterministic positive `int64 >= 2` fingerprint of `OwnedQuery`),
  2. `VolatileQuery` (18 externally-mutated live-queried tables, never cached),
  3. `DoomedFilesQuery` (3 file-content tables),
  4. `DoomedEntitiesQuery` (2 entity-content tables).
  Derivation fails closed on merged/malformed `UNION ALL` arms, duplicate table
  names, missing required arms, or arm-count mismatch.
- **Out-of-band epoch-fenced caching (`store.go`):**
  - Only terminal generations (`status IN ('superseded', 'failed')`) are read
    from or populated into `generation_retention_row_count_cache`.
  - Reads run on the caller's read-only `tx` (zero cache write locks held across
    the outer prune transaction).
  - Non-zero cacheable table counts plus `__complete = Queries.SchemaVersion`
    and non-zero `__live_file_facts` / `__live_entity_facts` flags are written
    out-of-band on `cacheFillDB` in a short self-committing transaction with
    `SET LOCAL lock_timeout = '100ms'`; lock contention (`55P03` / `40P01`) or
    a local fill timeout skips cache population cleanly while still returning
    exact freshly computed counts.
  - Cache population locks `scope_generations` (`FOR KEY SHARE SKIP LOCKED`,
    `ORDER BY generation_id COLLATE "C"`) first and `__epoch` (`FOR UPDATE SKIP
    LOCKED`, `ORDER BY generation_id COLLATE "C"`) second, matching migration
    403's `AFTER DELETE ON scope_generations` trigger lock order.
  - Mutating pre-delete batches (`predrainChunkBatch` and `search/index/retention`)
    call `Invalidate(ctx, tx, generationID)`, atomically incrementing `__epoch`
    and deleting every cached table row for that generation in one statement.
- **Content-attribution fast path:** When no generation in the batch holds live
  `file` facts (or `content_entity` facts), the corresponding `doomed_files`
  (or `doomed_entities`) scan is skipped with exact zero counts.

## Verification

```bash
cd go && go test -race ./internal/storage/postgres/retention/cache -count=1
```
