# Reducer Maintenance Gate (`maintgate`)

## Purpose

Coordinates PostgreSQL safety admission across the reducer's heavy
background backfill and scan loops so they cannot stampede the primary
concurrently or write through an active index build or replica lag spike
(#12922, epic #11935 Stage 5). The gated loops are listed in
`go/cmd/reducer/background-maintenance.md`; queue-liveness loops stay
ungated on purpose.

## Ownership boundary

Owns the in-process bounded concurrency semaphore, the fail-closed wrapper over
`postgres.StableKeyFillProbe`, and structured pause logging. Does not own
advisory-lock leadership, transaction `statement_timeout` enforcement
(`go/cmd/reducer/package_manifest_backfill.go`), or the underlying
`pg_stat_replication` / `pg_stat_progress_create_index` SQL queries
(`go/internal/storage/postgres/supply_chain_impact_stable_key_fill_pause.go`).

## Exported surface

- `Gate`, `Config`, `New(Config) *Gate` — shared admission gate with defaults
  `DefaultMaxReplayLag` (`60s`) and `DefaultMaxConcurrent` (`2`).
- `ProbeFunc` — probe callback signature (`func(context.Context) (postgres.StableKeyFillPauseState, error)`).
- `(*Gate).Acquire(ctx, loopName) (release func(), pausedReason string, err error)` —
  non-blocking concurrency-slot check followed by health probe; returns an
  idempotent `release` function only when admitted (`pausedReason == ""` and `err == nil`).
- `Config.Instruments` — optional telemetry sink for the pause counter.
- `PauseReasonConcurrencyLimit`, `PauseReasonIndexBuild`,
  `PauseReasonReplayLag`, `PauseReasonProbeError` — closed pause reason constants.

See `doc.go` for package invariants and fail-closed guarantees.

## Dependencies

- `internal/storage/postgres` — `StableKeyFillProbe`, `StableKeyFillLimits`, `StableKeyFillPauseState`
- `internal/storage/postgres/db` — `Queryer`
- `internal/telemetry` — shared pause reason constants and `EventAttr`

## Telemetry

Emits structured `slog` records with `event_name="reducer.maintenance_gate.paused"`
and closed `reason` (`concurrency_limit` at `DEBUG`; `index_build`,
`replay_lag`, and `probe_error` at `WARN`), plus `loop`, `replay_lag_seconds`,
`index_building`, and `error` where applicable. When `Config.Instruments` is
set, every pause return increments
`eshu_dp_reducer_maintenance_gate_pauses_total{loop,reason}` so a persistent
`probe_error` stall is alertable in Prometheus.

## Gotchas / invariants

- **Acquire before advisory lock:** callers must call `Gate.Acquire` before
  opening a dedicated advisory-lock `*sql.Conn` so the probe uses the shared
  pool cleanly even when `ESHU_POSTGRES_MAX_OPEN_CONNS=1`.
- **Fail-closed:** a probe error (or an uninitialized non-nil `*Gate{}`) always
  releases the semaphore slot and returns `PauseReasonProbeError` with a
  wrapped error. A `nil` `*Gate` receiver is a pass-through for isolated tests.
- **No deferred release inside a loop:** callers must invoke `release()` at the
  end of each pass (or via an inner closure's `defer`), never deferred to the
  enclosing loop function. `release()` is guarded by `sync.Once` and safe to
  call more than once.
- **Managed Postgres disk limit:** `MinFreeDiskBytes` is always `0` because
  managed PostgreSQL databases do not expose volume free space over SQL.

## Related docs

- `go/cmd/reducer/background-maintenance.md`
- `docs/internal/observability/telemetry-coverage-reducer-core.md`
