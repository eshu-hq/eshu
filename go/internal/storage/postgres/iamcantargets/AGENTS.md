# AGENTS.md — internal/storage/postgres/iamcantargets

Scoped instructions for this package. The root `AGENTS.md`
still applies.

- Keep every read bounded by the request: account, requested region (or
  account-wide for regionless S3), and exact ARN. Never widen it to a scan of
  an account's facts or of another account. The owner decision for #6785 forbids
  a whole-graph scan.
- Sample scope readiness before loading facts, and pin each load to the
  generation id the sample returned. Reversing that order reintroduces the
  #5875-class TOCTOU.
- Keep `batchedTargetFactsQuery` batched across matched active `(scope_id,
  active_generation_id)` pairs so account-wide S3 lookups across regions and
  service slices stay a single round trip instead of N+1 (#12027).
- Return an error, never an empty snapshot, when the database cannot answer.
  The handler reads an empty snapshot as "settled, unresolved".
- `candidateScopesQuery` and `batchedTargetFactsQuery` are Postgres SQL on a
  readiness path. Changing them needs a fresh `EXPLAIN (ANALYZE, BUFFERS)` at a
  representative scope count, per the root Prove-The-Theory-First rule, and the
  numbers in README.md updated.
- This package imports `internal/facts`, `reducer/iamcan`, `postgres/db`,
  `postgres/array`, and `postgres/backfill` only. It must not import the parent
  `postgres` package.
