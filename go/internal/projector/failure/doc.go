// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package failure classifies a projection failure and decides what the queue
// does with it.
//
// [ClassifyFailure] maps a causal error onto a [FailureClass] and its
// [RetryDisposition]; [IsRetryable] answers the same question for a single
// error; [TriageFailure] turns a terminal failure into the dead-letter record
// an operator triages, and [ManualReviewTriageClasses] names the classes that
// need a human rather than a redrive.
//
// A transient PostgreSQL SQLSTATE (the closed set
// reducer/contract.TransientSQLState names) is retryable without a wrapper:
// query_canceled and lock_not_available classify as timeout, the rest as
// dependency_unavailable. An explicit [RetryableError] always decides first.
// Every other SQLSTATE, such as an undefined table or a unique violation, stays
// a projection bug.
//
// The classes are deliberately coarse and bounded: they are reported as a
// metric dimension, so an unbounded failure vocabulary would make the metric
// unusable at repo scale. An error the package cannot place is classified as a
// projection bug, not as a transient — an unknown failure must be visible, not
// retried forever.
//
// The work sentinels (ErrWorkSuperseded, ErrWorkClaimLost, ErrWorkAckDeferred,
// ErrWorkClaimConflict, ErrWorkWriteMarkerDeferred,
// ErrWorkWriteMarkerFenceBusy) tell a projection loop to drop, retry, or
// re-run a claimed item without treating it as a failure.
//
// The package is a leaf: it imports no other projector package. It shares the
// transient SQLSTATE set with the reducer contract so both queues agree.
package failure
