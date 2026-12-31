<!-- SPDX-License-Identifier: MIT -->
<!-- Copyright (c) 2025-2026 eshu-hq -->

# storage/postgres/observer

`observer` owns the PostgreSQL reads and writes behind queue gauges, corpus
fence counts, claimed-expired reclaim backlog, requeue-reason breakdowns,
reducer graph-drain quiescence, and reducer input-invalid fact persistence.

## Ownership boundary

- `queue.go` (`QueueObserverStore`, `NewQueueObserverStore`) reads queue
  depth, oldest age, source-scoped depth, projector claim-fence gaps, and
  graph-write-timeout retrying depth.
- `corpus_fence.go` (`QueueObserverStore.CorpusFenceCounts`) reads corpus
  completeness fence holders and deferred consumers.
- `reducer_claimed_expired.go`
  (`QueueObserverStore.ReducerClaimedExpiredCounts`) counts reducer rows on
  an expired claimed or running lease.
- `requeue_reason.go` groups outstanding work by `last_requeue_reason`.
- `reducer_graph_drain.go` (`ReducerGraphDrain`, `NewReducerGraphDrain`)
  reports active reducer graph work and uncommitted canonical code scopes.
- `reducer_input_invalid_facts.go` (`ReducerInputInvalidFactStore`,
  `NewReducerInputInvalidFactStore`) writes bounded invalid-input rows.

## Dependencies

Depends on `db`, `internal/pgshared`, `queue/reducer`, `supply/evidence`,
Cypher failure-class constants, domain contracts, and telemetry. Never
imports parent `storage/postgres`.

## Telemetry

This leaf executes SQL through the caller-supplied queryer. Gauge values are
recorded by reducer telemetry wiring (`eshu_dp_queue_depth`,
`eshu_dp_corpus_fence_*`, `eshu_dp_reducer_claimed_expired`, and related
series). The stores themselves emit no standalone metrics.
