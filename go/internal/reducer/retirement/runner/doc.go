// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package runner is the reducer-side lease-claimed loop that drives
// operator repository retirements (#10822). Slice S1 ships it as a gated
// scaffold: the reducer builds it only when
// ESHU_REPOSITORY_RETIREMENT_RUNNER_ENABLED is true (default false), and it
// wires an empty stage list, so a claimed tombstone is plan-checked,
// heartbeated, and parked back to pending without any graph or purge work.
// Later slices add the graph-retraction and purge stages; the API trigger's
// inline purge stays the production path until the S5 cutover.
//
// [Runner.RunOnce] claims one due fenced tombstone through the claim store,
// renews its lease from a bounded heartbeat goroutine (a lost lease
// cancels the per-attempt context and the goroutine is always joined
// before RunOnce returns), stamps the runner's plan hash by
// compare-and-set (a drifted stored hash fails the row closed with
// failure_class plan_hash_mismatch), and then either parks the row back to
// pending (no stages wired) or runs the stages sequentially under a
// context whose deadline is the lease expiry, so no stage statement can
// outlive the lease that fences it.
package runner
