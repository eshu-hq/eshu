# Postgres Delta Chain (`go/internal/storage/postgres/deltachain`)

## Ownership

`deltachain` is the leaf package under `go/internal/storage/postgres/` that owns
the shared SQL statements, types, retention probes, read-surface SQL templates,
overlay candidate folding, and successor-guard anchor-file helpers for
incremental delta chains `[F, D1, ..., Dk]` and legacy cumulative /
delta bases.

## Dependencies

- Imports only standard library packages, `go/internal/facts`,
  `go/internal/projector`, `go/internal/storage/postgres/db`,
  `go/internal/storage/postgres/freshness/links`, and `go/pkg/log`.
- Never imports the parent `go/internal/storage/postgres` package.
- Consumed by `go/internal/storage/postgres/deltaunion` (`base.go`, `union.go`),
  `go/internal/storage/postgres` (`facts/overlay/overlay.go`, `changed_since.go`,
  `changed_since_sql.go`, `eshu_search_document.go`, `successor_guard.go`,
  `generation_projected_commit.go`, `facts/store/store.go`), and
  `go/internal/storage/postgres/supply/chain/index` (`asset.go`).

## Contract

See [doc.go](doc.go) for the cycle-safety, retention fail-closed, batched
resolution (`<= 2` statements), and successor-guard effective live file set
invariants.

## Telemetry

This package emits no metrics of its own. All runtime decisions remain covered
by the existing `eshu_dp_projector_delta_union_total`,
`eshu_dp_projector_delta_union_facts`,
`eshu_dp_projector_delta_projection_duration_seconds`, and
`eshu_dp_ingestion_successor_guard_decisions_total` instruments recorded by its
callers in `go/internal/storage/postgres`.

## Operational Context

- `MaxDepth = 32` bounds both the recursive CTE hop count and collector chain
  depth fail-closed checks (`ActiveChainDepth`).
- `ResolveBatch` eliminates per-scope N+1 chain lookups during fleet-wide delta
  overlay reads (`facts/overlay/overlay.go`), keeping chain resolution and retention
  probing to at most two SQL statements regardless of fleet size.
- `EffectiveLiveFilePaths` and `ResolveUnfencedAnchor` keep the
  destructive-successor guard aligned with `facts.OverlayDeltaBase` for both
  chained deletions and unfenced incremental filesystem deltas.
