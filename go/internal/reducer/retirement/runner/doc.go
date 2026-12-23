// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package runner is the reducer-side lease-claimed loop that drives
// operator repository retirements (#10822). The reducer builds it only
// when ESHU_REPOSITORY_RETIREMENT_RUNNER_ENABLED is true (default false
// until the S5 cutover), wiring [QuiesceStage] then [BarrierStage]; the
// API trigger's inline purge stays the production path until S5.
//
// [Runner.RunOnce] claims one due fenced tombstone through the claim
// store, renews its lease from a bounded heartbeat goroutine (a lost
// lease cancels the per-attempt context and the goroutine is always
// joined before RunOnce returns), stamps the runner's plan hash by
// compare-and-set (a drifted stored hash fails the row closed with
// failure_class plan_hash_mismatch), and runs the stages sequentially
// under a context whose deadline is the lease expiry, so no stage
// statement can outlive the lease that fences it.
//
// Stages never write their own terminal state. A stage returns
// [ParkError] to park the row blocked or [FailError] to fail it closed;
// RunOnce stops the heartbeat before either write, so a designed release
// can never race a renewal into a false lease_lost, and reports the
// outcome without an error. Any other stage error parks the row back to
// pending at the retry backoff and returns wrapped. After the stage
// list completes the row parks back to pending, resuming from the
// durable phase each stage advanced (in S2 the barrier parks at
// graph_retract until the S3 graph stage lands).
package runner
