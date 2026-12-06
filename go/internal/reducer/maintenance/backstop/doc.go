// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package backstop runs the stateless sharded relationship maintenance
// drift backstop for Option 2A (#11942 Stage 2B).
//
// Each replica coordinates shard ownership via [LeaseStore.ClaimPartitionLease]
// under [LeaseDomain] only while executing a bounded shard cursor window and
// immediately releases the lease with context.WithoutCancel on return so idle
// periods hold zero rows in shared_projection_partition_leases. Steady-state partitions
// with committed backward_evidence_committed phases, zero owed reopens, up-to-date
// ArgoCD/memo state, and unchanged correlation inputs are skipped with zero
// ArgoCD probes and zero reducer work-item reopens.
package backstop
