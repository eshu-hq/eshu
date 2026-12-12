// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package projection runs the controlled code-call projection lane: it
// drains code-call shared-projection intents one repo/run at a time,
// claiming a partition lease, selecting one authoritative acceptance unit's
// pending rows, retracting stale edges when needed, and writing the active
// rows through the shared edge writer (issue #6061). [Runner.Run] drives the
// cycle to drain; [Runner.RunOnce]-equivalent single-cycle entry points are
// unexported (processOnce/processPartitionOnce) since nothing outside this
// package drives a single cycle directly.
//
// Selection ([selection.go]) resolves one accepted, ready, unfenced
// acceptance unit through the generic worker's shared readiness/acceptance
// machinery ([intents/shared/worker]); partitions.go and candidates.go
// classify and route rows by partition key (legacy/whole-repo/file-scoped);
// rows.go builds and issues the retract/write batches; lease.go runs the
// partition-lease heartbeat; telemetry.go records the cycle's metrics, logs,
// and validation; blocked.go reports lane-wide gate episodes (the
// lane-blocked counter every cycle, the blocking-scope sample and log line
// rate-limited per episode, #7133).
//
// The reducer tree imports this package as projection, naming
// Runner/RunnerConfig/ReducerGraphDrain/DefaultLeaseOwnerPrefix/
// DefaultAcceptanceScanLimit/FilePartitionKeyPrefix/
// PartitionCandidateReader/UnhashedCandidateReader/RefreshFenceLookup
// directly (#6626 value-flow lane retired the code-call stanza of
// compat_projection.go).
//
// Dependency rule: from the reducer tree this package imports only the
// shared tier (contract, gpphase, sharedintent, payloadcore) and the sibling
// leaves codecall and intents/shared/worker; outside it, the OpenTelemetry
// metric/trace APIs, the telemetry package, and the standard library. It
// never imports the reducer root.
//
// The partition lease claim, heartbeat renewals, and release each run on a
// context that survives shutdown cancellation, bounded at 10s, so a stalled
// database can delay shutdown by up to 20s (10s claim + 10s release; #12560).
// ReleasePartitionLease begins its transaction on the release context, so
// its COMMIT is bounded too. Every claim error is followed by an
// owner-scoped release, because a claim can commit before it errors, and
// the heartbeat always stops before the release runs. A renewal still in
// flight when the heartbeat stops runs to completion. If it returns an
// error, the error is logged once at INFO ("dropped late partition lease
// renewal error after heartbeat stop", #12606) and otherwise dropped: no
// error class proves the lease was lost, and the cycle's release follows, so
// it is not logged as a heartbeat failure or returned from the cycle. If it
// is refused, the refusal is always reported, even after stop: a refusal
// means another owner holds the lease, so it is logged at ERROR and joined
// into the cycle's error.
package projection
