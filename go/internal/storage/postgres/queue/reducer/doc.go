// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package reducer holds the Postgres-backed reducer work queue
// (ReducerQueue) and the reducer waiting set-aside: the batch claim with
// its readiness gates, stale-generation fence, and conflict keys; the ack
// (including fan-out stamps, value-flow refresh, workload materialization
// and the service-catalog runtime retrigger), fail with the waiting park,
// dead-lettering, leases and heartbeats, replay and reopen, the
// waiting-wake statements (generation-active, phase-exact, producer
// terminal, winners watermark, narrowed corpus, and the audit), and the
// stale-generation sweep.
//
// Import it as reducerqueue at call sites that also import
// internal/reducer. The queue is a value over a db.ExecQueryer (see
// WithDatabase for the transaction-swap form). This package is the Wave
// 1A-L3 (#13538) extraction of the reducer_queue_* and reducer_waiting_*
// families out of the parent postgres package; it must not import the
// parent package. Shared SQL builders (readiness gates, the
// stale-generation supersede family, prior-failure folds) and the
// waiting-wake requeue deferral live in internal/pgshared so the root
// status and sweep statements share them without a cycle.
package reducer
