// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package retirement is the Postgres persistence leaf for repository and
// standalone collector scope retirement (#10822, #12770) plus the live
// schema retirement table census (#10794). It is a clean leaf of
// storage/postgres: it depends only on shared db, facts/keys, and contract
// packages and never imports the parent postgres package.
//
// For repository retirement, [Store.ClaimNext] claims one due open fenced
// tombstone (readmitted_at IS NULL, fenced_at IS NOT NULL) in a single
// statement: pending, blocked, or repairing_graph rows whose next_attempt_at
// has arrived, or running rows whose lease expired (takeover). The claim
// increments lease_epoch, the fencing token every later mutation must
// present, and stamps takeover_at when it takes over an expired running
// lease. Selection orders by next_attempt_at, requested_at, retirement_id
// and locks with FOR UPDATE SKIP LOCKED, so concurrent claimers take
// disjoint rows and never wait on each other. The claimed row carries the
// durable resume state the stages key on, including the captured graph
// scopes and the 2b intent barrier stamp.
//
// Every post-claim repository tombstone mutation ([Store.Heartbeat],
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
// For standalone non-repository collector scope retirement (#12770),
// [ScopeRetirementStore] owns scope_retirements queries, fencing
// ([ScopeRetirementStore.FenceScopes]), read-only preview counts
// ([ScopeRetirementStore.PreviewScopes]), runner lease claiming
// ([ScopeRetirementStore.ClaimNextPending]), graph-retraction progress
// ([ScopeRetirementStore.RecordGraphRetracted]), retry backoff
// ([ScopeRetirementStore.ScheduleRetry]), and census-derived single-tx
// Postgres purge ([ScopeRetirementStore.PurgeStandaloneScope]).
// [IsRepositoryScope] and [IsSupportedStandaloneCollectorKind] enforce the
// closed standalone collector allowlist, and typed refusal sentinels
// ([ErrScopeRetirementNotFound], [ErrScopeRetirementRepositoryScope],
// [ErrScopeRetirementUnsupportedCollectorKind],
// [ErrScopeRetirementHasChildren], [ErrScopeRetirementLiveWork],
// [ErrScopeRetirementLiveWorkAdmitted], [ErrScopeRetirementAlreadyOpen],
// [ErrScopeRetirementLeaseLost]) preserve failure classification via
// [ScopeRetirementRefusalError].
//
// [RetirementCensusUnclassified] scans pg_catalog in the active schema and
// compares every scope/repo/partition-keyed table or FK child against the
// closed disposition table so schema drift fails the live census gate.
//
// The repository lease columns this package writes were added by migration
// 552; repository tombstone rows are opened and fenced by retirement/store.
package retirement
