// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package backstop runs the stateless sharded relationship maintenance
// drift backstop for Option 2A (#11942 Stage 2B).
//
// Each replica coordinates shard ownership via [LeaseStore.ClaimPartitionLease]
// under [LeaseDomain] while executing a bounded shard cursor window, renews the
// lease on a heartbeat goroutine (canceling shard work and returning an error
// wrapping [ErrLeaseLost] if renewal fails or returns false), and releases the
// lease on return so idle periods hold zero rows in
// shared_projection_partition_leases. The claim, renewals, and release each
// run on a context that survives shutdown cancellation, bounded at 10s, so a
// stalled database can delay shutdown by up to 20s per shard (10s claim + 10s
// release; #12560). ReleasePartitionLease begins its transaction on the
// release context, so its COMMIT is bounded too. Every claim error is
// followed by an owner-scoped release, because a claim can commit before it
// errors. The heartbeat starts no renewal once told to stop, and it always
// stops before the release runs. A renewal error that lands after stop is
// logged once at INFO ("dropped late partition lease renewal error after
// heartbeat stop", #12606) and otherwise dropped, since no error class proves
// the lease was lost and the release follows; a refusal is always reported,
// even after stop, so the shard returns [ErrLeaseLost], records lease_lost,
// and keeps its cursor. Steady-state partitions with committed
// backward_evidence_committed phases, zero owed reopens, up-to-date
// per-partition ArgoCD/memo freshness, and unchanged correlation inputs are
// skipped with zero ArgoCD probes, zero targeted rewrites, and zero reducer
// work-item reopens.
package backstop
