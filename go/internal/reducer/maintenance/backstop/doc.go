// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package backstop runs the stateless sharded relationship maintenance
// drift backstop for Option 2A (#11942 Stage 2B).
//
// Each replica coordinates shard ownership via [LeaseStore.ClaimPartitionLease]
// under [LeaseDomain] while executing a bounded shard cursor window, renews the
// lease on a heartbeat goroutine (canceling shard work and returning an error
// wrapping [ErrLeaseLost] if renewal fails or returns false), and immediately
// releases the lease with context.WithoutCancel on return so idle periods hold
// zero rows in shared_projection_partition_leases. Steady-state partitions with
// committed backward_evidence_committed phases, zero owed reopens, up-to-date
// per-partition ArgoCD/memo freshness, and unchanged correlation inputs are
// skipped with zero ArgoCD probes, zero targeted rewrites, and zero reducer
// work-item reopens.
package backstop
