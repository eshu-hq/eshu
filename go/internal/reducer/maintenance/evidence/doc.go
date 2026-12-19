// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package evidence keeps the #3466 collector-readiness evidence summary
// read model reconciled with the active fact set.
//
// [Maintainer] reconciles under a single-owner partition lease on startup and
// on a fixed cadence. Each cycle is either the atomic, idempotent full
// resweep ([Rebuilder]) or, when a [ChangedRefresher] and
// [FullFreshnessLookup] are wired and the last full resweep is younger than
// FullResweepInterval (default 30m), the incremental refresh of scopes whose
// summary may have changed since the last materialization minus a 2m lookback
// (#12925). The full resweep is the backstop for any change the incremental
// signals miss, so the worst-case summary lag is FullResweepInterval, far
// below the 24h collector promotion stale window. The durable
// [FreshnessLookup] guard caps cluster-wide reconciles at ~one per cadence
// regardless of replica count.
//
// A reconcile can outlast the lease TTL, so a heartbeat renews the lease
// every TTL/3 while it runs. A renewal answered claimed=false cancels the
// reconcile at once; renewal errors are retried until the next renewal could
// not land before the lease expires, and then the reconcile is cancelled. A
// renewal error never releases the lease. The heartbeat goroutine exits
// before the lease is released, and the lease is always released before
// RunOnce returns, so a crashed instance never blocks takeover beyond the
// lease TTL. The cancel reaches PostgreSQL asynchronously, so overlap between
// owners is near zero rather than zero; both reconciles are idempotent.
//
// When [Maintainer.Gate] is wired, each cycle first acquires the shared
// reducer maintenance gate under [LoopCollectorEvidenceSummary] and
// releases the slot when the cycle ends (#12922). The gate is acquired
// before the partition lease, so a paused cycle claims no lease, logs no
// failure, and does not double the retry backoff; a nil Gate leaves the
// maintainer ungated.
//
// Lease claims, renewals, and releases each run on a context that survives
// shutdown cancellation, bounded at 10s, so a stalled database can delay
// shutdown by up to 20s (10s claim or renewal + 10s release; #12560).
// ReleasePartitionLease begins its transaction on the release context, so its
// COMMIT is bounded too. Every initial claim error is followed by an
// owner-scoped release, because a claim can commit before it errors.
package evidence
