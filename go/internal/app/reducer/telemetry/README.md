# internal/app/reducer/telemetry

Observable gauge, snapshot refresher, standby queue observer, active-worker
gauge, and waiting-auditor wiring for the `eshu-reducer` runtime.

## Responsibilities

- Registers Postgres-backed snapshot gauges (queue backlog, claims, fairness,
  requeue, dead-letter, corpus fence, marked writes, claimed-expired, batch
  claim funnel, content policy raw rows) (`postgres_gauge_wiring*.go`,
  `content_policy_gauge.go`).
- Opens the standby-or-primary queue observer reader and manages its lifecycle
  closer (`queue_observer_wiring.go`).
- Registers graph-backed snapshot gauges (provenance coverage and orphan
  counts) (`provenance_gauge_wiring.go`).
- Tracks active worker concurrency via `NewActiveWorkerExecutor` and
  `ReducerWorkerObserver` (`worker_gauge.go`).
- Runs the periodic waiting-set-aside auditor (`waiting_auditor.go`).

## Dependencies

- Leaf package under `internal/app/reducer`; does not import parent
  `internal/app/reducer` or sibling subpackages.
- Imports `internal/telemetry`, `internal/telemetry/snapshot`,
  `internal/storage/postgres`, `internal/runtime/postgres`,
  `internal/content/policy`, `internal/graph/readport`, and `internal/reducer`.

## Telemetry and Operations

- All backend gauge reads execute on bounded background refreshers and close
  their standby readers on shutdown before the primary database pool closes.
