<!-- SPDX-License-Identifier: MIT -->
<!-- Copyright (c) 2025-2026 eshu-hq -->

# storage/postgres/recovery

`recovery` owns PostgreSQL replay of dead-letter and failed work items,
collector generation replay requests, scope refinalize, and the
graph-projection phase-repair queue.

## Ownership boundary

- `store.go` (`RecoveryStore`, `NewRecoveryStore`) replays `dead_letter` and
  `failed` work items to `pending`, counts matching backlog, and
  refinalizes scope projections. Replay and refinalize stay retry-safe and
  lock rows in `work_item_id` order.
- `graph_projection_phase_repair_queue.go`
  (`GraphProjectionPhaseRepairQueueStore`,
  `NewGraphProjectionPhaseRepairQueueStore`) enqueues, lists due, marks
  failed, and deletes phase-repair rows.

Callers that also import `internal/recovery` should alias this package
(`pgrecovery`) to avoid the name collision.

## Dependencies

Depends on `db`, `collector`, `queue/projector`, `rebuild/reset`, `wake`,
`internal/recovery` contracts, scope, and telemetry. Never imports parent
`storage/postgres`.

## Telemetry

`RecoveryStore` records superseded-generation replay fence outcomes when
constructed with `WithRecoveryInstruments`. Refinalize delta-active logs go
through the configured logger. Phase-repair queue writes emit no standalone
metrics of their own.
