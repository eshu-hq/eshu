# internal/reducer/engine

`internal/reducer/engine` owns the reducer worker service loop, runtime handler
dispatch, lease heartbeating, batch claim/prefetch/ack coordination, handler
timeout enforcement, side-runner supervision, and cross-scope completion
coordination.

## Ownership

- `runtime.go` — `Runtime`, `NewRuntime`, `NewDefaultRuntime`, generation
  freshness checks, and handler execution dispatch.
- `service.go`, `service_*.go` — `Service`, sequential and concurrent batch
  worker loops, prefetching, ack retry/supersession handling, occupancy
  tracking, heartbeats, handler timeouts, and side-runner supervision.
- `cross_scope_completion_runner.go` — `CrossScopeCompletionRunner` for
  cross-scope completion lease handling.
- `observability.go` — `Observability` and `ObservabilityContract`.
- Subpackages:
  - [`admission`](admission/README.md) — work admission prechecks, pacing, and
    verdicts, plus [`admission/decision`](admission/decision/README.md).
  - [`cross/scope`](cross/scope/README.md) — cross-scope readiness and floor
    tracking.

## Dependencies

- Imports `internal/reducer/contract`, `internal/reducer/facts/*`,
  `internal/reducer/intents/*`, `internal/reducer/maintenance/*`,
  `internal/reducer/retirement/runner`, `internal/reducer/status/summary`,
  `internal/reducer/freshness/links`, `internal/reducer/search/vectors`,
  `internal/reducer/code/reachability`, and `internal/reducer/supplychain/core`.
- Domain packages never import `internal/reducer/engine`.

## Related docs

- [Parent reducer overview](../README.md)
- [Queue and runner internals](queue-and-runners.md)
- [Reducer telemetry](telemetry.md)
