# internal/app/reducer/maintenance

Background maintenance loops, sweepers, backfill runners, generation retention,
liveness recovery, activation consumers, and winners/rollup maintainers for the
`eshu-reducer` runtime.

## Responsibilities

- Wires activation obligation and producer activation consumers
  (`activation_obligation_wiring.go`, `producer_activation_wiring.go`).
- Wires generation retention, liveness, poison liveness, changed-since link,
  config artifact walker, infra inventory reconcile, cloud resource origin
  backfill, code value-flow stale cleanup, and search vector build runners.
- Starts background loops under the shared `maintgate.Gate` and dedicated
  advisory lock pools: package manifest backfill, ArgoCD scope index
  maintenance, relationship backstop, IaC reachability refresh, search
  document sweeper, config-state drift catch-up sweeper, stale generation
  sweeper, content search index finalizer, and supply-chain Stage 2 loops.
- Wires supply-chain impact winners, advisory catalog rollup, and the deferred
  LSN-fenced standby reader readiness gate (`winners_wiring.go`).

## Dependencies

- Leaf package under `internal/app/reducer`; does not import parent
  `internal/app/reducer` or sibling subpackages.
- Imports `internal/reducer/**`, `internal/storage/postgres/**`,
  `internal/runtime/**`, `internal/searchvector`, and `internal/telemetry`.

## Telemetry and Operations

- Every runner receives `*telemetry.Instruments`, `trace.Tracer`, and
  `*slog.Logger`, and respects `maintgate.Gate` backpressure and graceful
  shutdown waits.
- See `go/cmd/reducer/background-maintenance.md` for shutdown and lock-pool
  bounds.
