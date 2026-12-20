// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package poison detects and bounds-recovers the dead-letter/poison class in
// fact_work_items: rows with status 'dead_letter' whose scope has no
// strictly-newer scope_generations row (#4740).
//
// Store.CountDeadLetters is a read-only aggregate over the dead_letter
// subset, excluding operator_skipped rows while keeping unacknowledged
// unsafe-replay classes visible on the alert gauge (#11218).
// Store.RecoverDeadLetters re-enqueues a bounded batch to pending, gated by a
// per-item poison_recovery_attempts budget carried in the JSONB payload (no
// schema column) and fenced against ExcludedRecoveryFailureClasses
// (recovery.UnsafeReplayFailureClasses plus operator_skipped, #11218) across
// candidate selection, FOR NO KEY UPDATE locking, and write-time UPDATE WHERE.
// The recovery UPDATE re-verifies status = 'dead_letter' and the failure-class
// fence at write time, so a row a concurrent worker reclaims or marks excluded
// between the candidate snapshot and the row lock is skipped, never clobbered.
// A recovered row gets a new row's retry allowance (#11217, #11184): the
// statement appends the shared queuestore.ReplayRetryAllowanceAssignments
// fragment and raises projector and reducer rows' attempt_count to at least 1,
// without ever lowering it. The default operational posture is surface-only;
// bounded auto-retry runs only when the reducer operator opts in
// (ESHU_POISON_LIVENESS_AUTO_RETRY_ENABLED, wired in cmd/reducer).
package poison
