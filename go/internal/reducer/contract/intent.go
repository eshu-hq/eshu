// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import contractdomain "github.com/eshu-hq/eshu/go/internal/contract/domain"

// ErrExecutionClaimRejected means a side effect was fenced because the exact
// reducer claim that began the execution is no longer live. The service must
// not acknowledge or fail the queue row: it may already belong to a newer
// claimant.
var ErrExecutionClaimRejected = contractdomain.ErrExecutionClaimRejected

// IntentStatus captures the durable reducer intent lifecycle state.
type IntentStatus = contractdomain.IntentStatus

const (
	// IntentStatusPending means the intent is ready to be claimed.
	IntentStatusPending = contractdomain.IntentStatusPending
	// IntentStatusClaimed means the intent has been leased for execution.
	IntentStatusClaimed = contractdomain.IntentStatusClaimed
	// IntentStatusRunning means the reducer is actively processing the intent.
	IntentStatusRunning = contractdomain.IntentStatusRunning
	// IntentStatusSucceeded means the intent finished successfully.
	IntentStatusSucceeded = contractdomain.IntentStatusSucceeded
	// IntentStatusFailed means the intent is terminally failed.
	IntentStatusFailed = contractdomain.IntentStatusFailed
)

// ResultStatus captures the terminal outcome of one reducer execution.
type ResultStatus = contractdomain.ResultStatus

const (
	// ResultStatusSucceeded means the execution completed successfully.
	ResultStatusSucceeded = contractdomain.ResultStatusSucceeded
	// ResultStatusFailed means the execution failed.
	ResultStatusFailed = contractdomain.ResultStatusFailed
	// ResultStatusSuperseded means a newer scope generation replaced the intent.
	ResultStatusSuperseded = contractdomain.ResultStatusSuperseded
)

// FailureRecord captures the durable reducer failure classification.
type FailureRecord = contractdomain.FailureRecord

// SharedEdgeTargetNotReadyFailureClass classifies a shared-edge batch write
// deferred because one of its runtime targets is not yet in the graph. It
// lives in the contract package because every producer and consumer of the
// class already imports it: the shared-edge writer's target-presence guard
// (go/internal/storage/cypher/edge/writer/unroutable.go), the code-call
// matched-count shortfall (go/internal/storage/cypher/edge/writer/code_call_matched.go),
// the queue readiness SQL
// (go/internal/storage/postgres/queue/reducer/readiness_sql.go), and the
// code-call projection shortfall bound
// (go/internal/reducer/code/call/projection/bound.go), which must never
// import the reducer root. A single definition keeps the writer and the
// bound from drifting apart: if the writer's class ever stops matching the
// bound's, shortfall parks never expire (#10947).
//
// Registered as a non-counting reducer retry class
// (nonCountingReducerRetryFailureClasses in
// go/internal/storage/postgres/queue/reducer/readiness_sql.go): the target
// node is committed by another scope's materialization with no happens-before
// against the batch, so the miss is a timing state, not a payload defect.
const SharedEdgeTargetNotReadyFailureClass = contractdomain.SharedEdgeTargetNotReadyFailureClass

// RetryableError marks reducer failures that should re-enter the durable queue.
type RetryableError = contractdomain.RetryableError

// IsRetryable reports whether an error earns bounded retries. An explicit
// [RetryableError] in the chain decides, true or false. Without one, only a
// transient PostgreSQL SQLSTATE ([TransientSQLState]) is retryable.
var IsRetryable = contractdomain.IsRetryable

// ExpectedWaitError marks a retryable reducer failure that is a designed wait
// for upstream evidence rather than a defect (security_alert_reconciliation
// waiting for package impact findings). The queue still counts it toward the
// retry budget; the Service only uses the marker to record the attempt as
// deferred at WARN instead of failed at ERROR while the attempt is below the
// budget (#8826). A handler may stop waiting before the budget ends; the
// security alert reconciliation does at attempt 3 and writes instead.
type ExpectedWaitError = contractdomain.ExpectedWaitError

// IsExpectedWait reports whether an error is both retryable and declares itself
// an expected wait. A non-retryable error never qualifies, so a terminal
// failure cannot hide behind the marker.
var IsExpectedWait = contractdomain.IsExpectedWait

// Intent describes one durable reducer follow-up action keyed by scope generation.
type Intent = contractdomain.Intent
