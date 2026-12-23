// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package retirement is the lease-claim store over the
// repository_retirements tombstone table for the repository retirement
// runner (#10822). It is a clean leaf of storage/postgres: it depends
// only on the shared db contracts and never imports the parent postgres
// package, so the parent directory gains no new files.
//
// [Store.ClaimNext] claims one due open fenced tombstone (readmitted_at
// IS NULL, fenced_at IS NOT NULL) in a single statement: pending,
// blocked, or repairing_graph rows whose next_attempt_at has arrived, or
// running rows whose lease expired (takeover). The claim increments
// lease_epoch, the fencing token every later mutation must present, and
// stamps takeover_at when it takes over an expired running lease.
// Selection orders by next_attempt_at, requested_at, retirement_id and
// locks with FOR UPDATE SKIP LOCKED, so concurrent claimers take
// disjoint rows and never wait on each other. The claimed row carries
// the durable resume state the stages key on, including the captured
// graph scopes and the 2b intent barrier stamp.
//
// Every post-claim tombstone mutation ([Store.Heartbeat],
// [Store.CompareAndSetPlanHash], [Store.Park], [Store.Fail],
// [Store.AdvancePhase], [Store.StampIntentBarrier],
// [Store.DeleteSharedIntentsBatch], [Store.AdvanceGraphCursor]) is
// lease-guarded on (retirement_id,
// readmitted_at IS NULL, state = 'running', lease_owner, lease_epoch). A
// guard that matches zero rows reports [ErrLeaseLost] and writes
// nothing: after a takeover the stale owner cannot heartbeat, re-plan,
// park, fail, advance, stamp, delete intents, or bump the ledger of a
// row it no longer owns. CompareAndSetPlanHash and AdvancePhase instead
// report [ErrPlanHashMismatch] / [ErrPhaseMismatch] when the lease still
// holds but the stored value differs from the caller's expectation, so a
// changed plan or phase fails closed instead of resuming under a
// different shape.
//
// [Store.DeleteSharedIntentsBatch] is the one statement pair that writes
// outside the tombstone: the chunked 2b delete over
// shared_projection_intents and shared_projection_unroutable_intents,
// keyed on the retired repository or its captured scopes. Each statement
// locks the tombstone row FOR UPDATE under the lease guard, deletes at
// most limit rows, and atomically merges the deleted count into
// repository_retirements.rows_deleted in the same statement so a
// committed chunk is never uncounted and a stale runner cannot touch a
// re-admitted repository. Blank keys fail closed.
// [Store.AdvanceGraphCursor] is the S3 durable graph progress: a
// monotonic, phase-guarded cursor advance that merges one step's count
// into the same rows_deleted ledger (and carries the
// ParameterRetractSkippedKey flag the census reads back through the
// claim's RowsDeleted).
//
// [ClaimPurgeTombstone], [ProbeClaimedPurge], [MergeLedgerAdditive],
// [FinalizeClaimedTombstone], [ResolvePurgeTxTimeout], and
// [ResolvePurgeMaxGenerations] are the S4 lease-guarded purge claim,
// classification probe, additive ledger merge, finalize update, and
// transaction-bound helpers that the parent postgres package's
// single-transaction PurgeClaimedRetirement drives.
//
// The lease columns this package writes were added by migration 552;
// the tombstone rows themselves are opened and fenced by the parent
// postgres package (mark and phase-1 fence), which also stamps
// fenced_at and the write-once graph capture this store returns on
// claim.
package retirement
