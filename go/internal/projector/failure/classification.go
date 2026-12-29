// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package failure

import contractfailure "github.com/eshu-hq/eshu/go/internal/contract/failure"

// FailureClass is the stable high-level category for resolution and projection
// failures. These values are persisted to the durable work queue.
type FailureClass = contractfailure.FailureClass

// The failure class aliases mirror the contract values under the historic
// import path.
const (
	FailureClassInputInvalid          = contractfailure.FailureClassInputInvalid
	FailureClassProjectionBug         = contractfailure.FailureClassProjectionBug
	FailureClassDependencyUnavailable = contractfailure.FailureClassDependencyUnavailable
	FailureClassResourceExhausted     = contractfailure.FailureClassResourceExhausted
	FailureClassTimeout               = contractfailure.FailureClassTimeout
	FailureClassUnknown               = contractfailure.FailureClassUnknown
	// FailureClassAdmissionTimeout marks a backpressure admission-control
	// wait timeout: an enqueue that waited for queue depth to fall below
	// the admission marks past its wait bound and failed the work item
	// for retry instead of parking the claim (#10502). It is a durable
	// failure_class value (a metric-contract change, not a local edit),
	// replayable without force like any other exhausted transient.
	FailureClassAdmissionTimeout = contractfailure.FailureClassAdmissionTimeout
)

// RetryDisposition is the operator-facing retry guidance for one failed work
// item.
type RetryDisposition = contractfailure.RetryDisposition

// The retry disposition aliases mirror the contract values under the historic
// import path.
const (
	RetryDispositionRetryable    = contractfailure.RetryDispositionRetryable
	RetryDispositionNonRetryable = contractfailure.RetryDispositionNonRetryable
	RetryDispositionManualReview = contractfailure.RetryDispositionManualReview
)

// FailureClassification is classified failure metadata ready for durable queue
// persistence.
type FailureClassification = contractfailure.FailureClassification

// StageError wraps one error with the projection stage that raised it.
type StageError = contractfailure.StageError

// NewStageError wraps an error with a projection stage name.
var NewStageError = contractfailure.NewStageError

// InputValidationError represents invalid input that should not be retried.
type InputValidationError = contractfailure.InputValidationError

// NewInputValidationError creates an input validation error.
var NewInputValidationError = contractfailure.NewInputValidationError

// ResourceExhaustedError represents resource exhaustion (e.g. OOM).
type ResourceExhaustedError = contractfailure.ResourceExhaustedError

// NewResourceExhaustedError creates a resource exhaustion error.
var NewResourceExhaustedError = contractfailure.NewResourceExhaustedError

// AdmissionTimeoutError is implemented by backpressure admission-control
// wait timeouts: an enqueue that waited for queue depth to fall below the
// admission marks past its wait bound and failed the work item for retry
// instead of parking the claim (for example the ingester's reducer admission
// wait timeout, #10502). ClassifyFailure maps it to
// FailureClassAdmissionTimeout so the triage detail names backpressure
// instead of the projection_bug default.
//
// The interface is deliberately narrow, not a generic Timeout() bool match:
// a generic timeout shape would also catch dependency timeouts (for example
// an HTTP client deadline) that must stay dependency_unavailable.
type AdmissionTimeoutError = contractfailure.AdmissionTimeoutError

// SourcePacedError is implemented by the per-source backpressure release
// (#10882): an enqueue that waited past its wait bound while its source was
// latched slowed and returned the claim so a healthy source's work can run.
// It is deliberately NOT an AdmissionTimeoutError. An admission timeout
// spends the finite admission budget and dead-letters at exhaustion, so a
// long engagement would mint dead letters out of pacing and lose the slowed
// source's facts. A source-paced release is retryable, never dead-letters,
// and is refunded from both attempt budgets by the queue (the paced wait
// counter), so the item resumes whenever the latch releases.
type SourcePacedError = contractfailure.SourcePacedError

// ClassifyFailure maps one projection error into durable failure metadata.
var ClassifyFailure = contractfailure.ClassifyFailure
