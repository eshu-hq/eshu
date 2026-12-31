<!-- SPDX-License-Identifier: MIT -->
<!-- Copyright (c) 2025-2026 eshu-hq -->

# storage/postgres/phase

Durable graph-projection phase readiness store (`graph_projection_phase_state`).

## Ownership

`GraphProjectionPhaseStateStore` owns schema ensure, batched PK-sorted upsert,
exact single-key lookup, chunked UNNEST/JOIN `LookupBatch` readiness prefetch,
and in-transaction `phase_committed` waiting-wake notification.

## Dependencies

Depends on `db`, `internal/pgshared`, `queue/reducer`, `wake`, `contract/intent`,
`contract/phase`, and `telemetry`. Never imports `storage/postgres` root.

## Telemetry

Records readiness prefetch stats on the caller's context and defers
`waiting_wake` requeue counts until `AfterCommit` when created with
`NewTxGraphProjectionPhaseStateStore`.

## Gotchas / invariants

- Transaction-backed callers must construct via
  `NewTxGraphProjectionPhaseStateStore(tx)` and invoke `AfterCommit` plus
  `reducerqueue.WakePhaseWaitsAfterCommit` after `tx.Commit()`.
