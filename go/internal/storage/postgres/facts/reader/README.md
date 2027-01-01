# storage/postgres/facts/reader

The generic fact read port for declarative rule packs: one narrow interface,
two reads, no per-domain SQL.

## Purpose

A rule pack names fact kinds and gets envelopes. Before this package every new
cross-scope read needed its own SQL file and its own partial index on
`fact_records`. `FactReader` serves both same-scope and cross-scope reads from
one partitioned partial index, `fact_records_active_fact_kind_idx`
(`fact_kind, scope_id, generation_id, observed_at, fact_id WHERE is_tombstone
= FALSE AND domain_family IN (...)`, rebuilt in migrations `018`–`028`).
Leading on `fact_kind` prevents PostgreSQL 18 `btcostestimate` from treating
every partition leaf as `correlation = 1.0` and keeps keyset order on the
8-family fallback, while keeping the closed 8-family `domain_family IN` check
in the partial predicate prevents legacy queries without a `domain_family`
filter from selecting this index under stale statistics.

## Ownership boundary

This package owns:

- `FactReader` and its Postgres implementation `Reader` (`reader.go`).
- `ListActiveFactsByKinds`, the cross-scope read: keyset pages per kind over the
  active generation of every scope, delta-base fold through `facts/overlay`,
  deterministic result order (`active.go`, `pages.go`).
- `ListFactsByKind`, the same-scope read: keyset pages per kind of one scope
  generation (`scope.go`).
- The three page statements and their partition-pruning literal (`query.go`).
- `DeltaBaseRefusedError` and `RowLimitExceededError` (`refusal.go`).

It does not own `FactStore`, the per-domain loaders in `facts/active`, or the
delta machinery in `facts/overlay`.

## Exported surface

- `FactReader` — the port: `ListFactsByKind`, `ListActiveFactsByKinds`.
- `Reader`, `New`, `Env` — the Postgres implementation and its dependencies;
  `Env.PageSize` bounds each keyset page and `Env.MaxRows` (default
  `DefaultMaxRows`, 100,000) bounds total materialized rows per call.
- `Reader.WithSnapshot` — binds a `FactReader` to one `overlay.Snapshot`: one
  read-only repeatable-read transaction shared by every read made through it.
  The bound `FactReader` must be called serially from one goroutine.
- `DeltaBaseRefusedError`, `DeltaBaseRefusalFailureClass` — delta-base refusal.
- `DefaultMaxRows`, `RowLimitExceededError`, `RowLimitExceededFailureClass` —
  fail-closed row-cap refusal.

See `doc.go` for the full godoc contract.

## Dependencies

- `go/internal/storage/postgres/facts/overlay` — snapshot, delta targets, base fold
- `go/internal/storage/postgres/internal/pgshared` — family literal, page size
- `go/internal/storage/postgres/backfill` — `facts.Envelope` row scanning
- `go/internal/storage/postgres/db` — queryer contracts
- `go/internal/facts`, `go/internal/telemetry` — envelopes and instruments

The package never imports the `storage/postgres` root or an upward runtime
package; `layering_port_test.go` enforces it.

## Telemetry

- Spans: one `fact_reader.active_read` event on the caller's span per
  cross-scope read (`kinds`, `pages`, `active_rows`, `returned_rows`,
  `duration_ms`), `fact_reader.row_limit_exceeded` (`read`, `row_limit`) when
  `Env.MaxRows` is exceeded, and the overlay's `fact_reader.delta_union` event
  with per-outcome counts.
- Logs: the overlay's refusal WARN names the scope and generation of a delta
  base it could not resolve; row-cap exhaustion emits a WARN with `read` and
  `row_limit`.
- Metrics: none of its own; the overlay counter is unset for this reader.

## Gotchas / invariants

- Both reads exclude tombstones. Same-scope reads here differ from
  `FactStore.ListFactsByKind`, which returns them.
- Kinds are trimmed, deduplicated and read in sorted order, one statement per
  kind. Results are ordered by `fact_kind`, then the keyset
  (`scope_id, generation_id, observed_at, fact_id` cross-scope;
  `observed_at, fact_id` same-scope).
- Every statement bakes a single-family `domain_family` literal. A bound
  `domain_family = ANY($n)` does not prune on generic plans. A kind with no
  registered family binds all eight families rather than dropping rows.
- The first page binds an empty sentinel cursor so every page runs one
  statement and the row-compare bound is always an index condition.
- Statements run with `overlay.QueryExecMode` so each execution gets a custom
  plan. `plan_live_test.go` also proves the forced-generic plan.
- Inside `WithSnapshot` the delta-target lookup runs once for every input. A
  standalone call opens its own snapshot. The snapshot-bound `FactReader`
  shares one `REPEATABLE READ` transaction and `overlay.Snapshot` and must be
  called serially from one goroutine.
- A delta-active scope whose base is missing, pruned or unconfirmed fails the
  read; callers never see a scope's delta rows alone. That check runs for
  every delta-active target that needs a base, including scopes whose
  requested kinds have zero live rows.
- Migrations `018`–`028` drop the v1 `domain_family`-led index (`018`), create
  the v2 parent `ON ONLY` (`019`), build each leaf with `CREATE INDEX
  CONCURRENTLY` (`020`–`027`), and attach the leaves (`028`). Concurrent leaf
  builds do not block that leaf's writers.
- Both reads fail closed with `*RowLimitExceededError` once more than
  `Env.MaxRows` (default `DefaultMaxRows` = 100,000) live rows are encountered
  across all requested kinds and keyset pages, bounding each page `LIMIT` to
  `min(PageSize, remaining+1)` so paging stops immediately on overflow.
- Keep `doc.go` and this `README.md` aligned with the exported contract.

## Related docs

- `go/internal/storage/postgres/facts/overlay/README.md`
- `go/internal/storage/postgres/migrations/README.md`
- `docs/internal/design/ecosystem-scaling-architecture.md`
