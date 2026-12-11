// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package orphan marks and deletes aged zero-relationship graph nodes
// under a single-owner partition lease.
//
// [Runner] drains eligible sweep batches beside normal reducer intent
// processing, claiming the graph_orphan_sweep lease before sweeping when
// a [PartitionLeaseManager] is wired so concurrent reducer replicas never
// contend on the same static-label Cypher writes. The lease claim and
// release each run on a context that survives the cycle's own
// cancellation, bounded at 10s, so shutdown never strands the lease for
// its full TTL and a stalled database can delay shutdown by up to 20s
// (10s claim + 10s release; #12560). ReleasePartitionLease begins its
// transaction on the release context, so its COMMIT is bounded too.
// Every claim error is followed by an owner-scoped release, because a
// claim can commit before it errors; a failed release only warns, since
// the lease expires server-side. [PartitionLeaseManager] is
// a local mirror of the reducer-root contract (issue #6061), satisfied
// structurally by the same concrete lease store.
package orphan
