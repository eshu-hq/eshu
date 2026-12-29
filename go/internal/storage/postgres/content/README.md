# storage/postgres/content

Package `content` persists repository content materializations into the
Postgres content tables. The parent `postgres` package keeps
compatibility aliases for existing callers; content search index
lifecycle stays in the parent package with the schema lane.

## Ownership boundary

This package owns the write path: `ContentWriter.Write` and its batch,
upsert, fingerprint, reap, reference, repository-ref, metadata-only
update, delete-batch, outcome-sampling, and SQL files; the single-row
batch twin in `store.go` and `store_writes.go`; per-ref delta bases in
`ref_deltas.go`; and the content-policy raw-row gauge in
`policy_raw_rows.go`. It is a leaf package with no upward or
parent-package imports.

## Write contract

- One materialization writes as guarded upserts: an unchanged replay
  whose only difference is `indexed_at` leaves the stored row version,
  the secret-line side table, and the content-version fence untouched,
  while any guarded column change (NULL-safe, content included) still
  updates the row.
- Full-snapshot writes reap stale entities, paths, references, and
  fingerprints that the new snapshot no longer carries; delta writes
  only upsert and delete the paths they carry.
- File batches classify each row's upsert outcome (inserted, updated,
  unchanged, metadata-only) with sampled instrumentation, retry
  metadata-only conflicts once, and derive infra inventory and config
  artifacts only after a successful write.
- Ref delta bases let later scans skip refs whose head and file hashes
  are unchanged; tombstones retract a ref's remaining deltas.

## Failure behavior

A missing database handle, repository id, path, or hash fails the write
before any statement runs. Statement errors wrap with the failing
operation so retry classification downstream keeps the cause. Concurrent
batch workers record through the shared fake-safe paths; a failed batch
aborts the materialization rather than persisting a partial snapshot
silently.
