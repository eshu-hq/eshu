// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package rollup owns the reducer side runner (Maintainer) that keeps the
// precomputed advisory_catalog_rollup read model current (#11492).
//
// Maintainer acquires a cluster-wide single-owner partition lease
// (Domain = "advisory_catalog_rollup", partition 0 of 1) via IntentStore,
// always releases the lease on tick exit, runs initial backfill and periodic
// full-resweep backstops, drains advisory_catalog_dirty_scopes incrementally,
// and logs/retries transient errors with bounded backoff without ever failing
// reducer.Service.Run.
//
// Lease claims and releases each run on a context that survives shutdown
// cancellation, bounded at 10s, so a stalled database can delay shutdown
// by up to 20s (10s claim + 10s release; #12560). ReleasePartitionLease
// begins its transaction on the release context, so its COMMIT is bounded
// too. Every claim error is followed by an owner-scoped release, because
// a claim can commit before it errors. Heartbeat renewals run on the same
// shutdown-surviving shape with a shorter per-call bound (min(TTL, 5s)), no
// renewal starts once the heartbeat is told to stop, and the heartbeat
// always stops before the release runs. A renewal error that lands after
// stop is logged once at INFO ("dropped late partition lease renewal error
// after heartbeat stop", #12606) and otherwise dropped, since no error class
// proves the lease was lost and the release follows; a refusal is always
// reported, even after stop, with the lost-lease WARN and a cancel of the
// tick's work.
package rollup
