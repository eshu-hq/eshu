# internal/app/reducer

Composition root and lifecycle orchestration for the `eshu-reducer` runtime.

## Responsibilities

- Boots telemetry, memory limits, optional pprof, Postgres, and Neo4j, and
  hosts `reducer.Service` via `app.NewHostedWithStatusServer` (`run.go`).
- Assembles `reducer.Service` and `reducer.DefaultHandlers` across its five
  cohesive subpackages (`service.go`, `service_handlers.go`,
  `observed_service_wiring.go`, `main_helpers.go`).
- Loads core reducer queue, worker, projection, handler-timeout, delegated
  admin, rule-pack registry reconciliation, and repo-dependency retract
  configuration (`config.go`, `config_projection.go`,
  `handler_timeout_config.go`, `repo_dependency_retract_config.go`,
  `delegated_admin_wiring.go`, `rule_packs.go`, `rule_pack_reconcile.go`).

## Subpackages

- `graph/`: Neo4j session adapters, backpressure gates, canonical graph
  writers, orphan/retirement runners, and graph lookups.
- `handlers/`: Domain handler group builders, read-model and graph projectors,
  and status-summary writer.
- `maintenance/`: Background sweepers, backfill loops, retention/liveness
  runners, activation consumers, and winners/rollup maintainers.
- `telemetry/`: Postgres/graph observable gauges, snapshot refreshers,
  active-worker gauge, and waiting-set-aside auditor.
- `ifa/`: Build-tagged (`ifafaultinjection` / `!ifafaultinjection`) graph
  fault-injection decorator and lease-expiry barrier.

## Dependencies

- Composes `internal/app/reducer/{graph,handlers,maintenance,telemetry,ifa}`,
  `internal/app`, `internal/reducer/**`, `internal/runtime/**`,
  `internal/storage/**`, `internal/contract/invariant`, and `internal/telemetry`.

## Telemetry and Operations

- Installs `invariant.SetViolationReporter(telemetry.InvariantReporter(instruments))`
  immediately after `telemetry.NewInstruments`.
- See `go/cmd/reducer/OPERATIONS.md` and
  `go/cmd/reducer/background-maintenance.md` for operator runbooks and shutdown
  bounds.
