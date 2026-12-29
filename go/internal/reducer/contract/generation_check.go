// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import contractdomain "github.com/eshu-hq/eshu/go/internal/contract/domain"

// ActiveGenerationID returns the scope's currently active generation id.
// It reports found=false when the scope is unknown or has no active
// generation. The runtime uses it to rebind a scope-keyed intent whose
// scheduling generation was superseded before execution onto the active
// snapshot (#10106); only domains whose handler is a pure function of the
// scope's active snapshot may be rebound (see Runtime.execute).
type ActiveGenerationID = contractdomain.ActiveGenerationID

// PriorGenerationCheck reports whether the scope has a generation strictly
// older than the given generation in activation order (ingested_at, then
// generation id). A generation committed after the given one never counts, so
// the answer does not depend on queue timing (#8167). Retract paths use it,
// through DecideFirstGenerationRetract, to skip no-op cleanup on first writes
// while preserving cleanup on refreshes and retries.
type PriorGenerationCheck = contractdomain.PriorGenerationCheck

// PriorGenerationID returns the scope's generation immediately before the
// given generation, ordered by observation time with the generation id as the
// deterministic tie-break. It reports found=false when the scope has no
// earlier generation (first write: no diff source, no retract). Generation
// diff retracts (#6887) load the predecessor's facts through the standard
// FactLoader and diff their extracted uids against the current generation's
// to enumerate delete candidates.
type PriorGenerationID = contractdomain.PriorGenerationID

// EC2PostureCandidate is one EC2 instance identity for the #6887 liveness
// probe: the graph node uid a handler extracted plus the posture identity
// tuple that proves it. The tuple fields may be unnormalized (blank
// resource_type, surrounding whitespace); the probe normalizes them with the
// unscoped reader's semantics before matching, so handlers pass extraction
// output through unchanged.
type EC2PostureCandidate = contractdomain.EC2PostureCandidate

// ErrGenerationNotYetActive is the sentinel a GenerationFreshnessCheck wraps
// when an intent's generation is pending before first activation or newer than
// the scope's active generation: its projector has enqueued work but has not yet
// acknowledged, so the generation is about to activate rather than superseded.
// Skipping that intent as superseded would ack it succeeded, and nothing
// re-drives it after activation (#6686), so the check returns this error
// instead and the durable queue retries the intent while it is pending.
// Terminal lifecycle behavior is decided by the freshness check and handler.
var ErrGenerationNotYetActive = contractdomain.ErrGenerationNotYetActive

// GenerationActivationNotReadyFailureClass is the durable failure_class a
// not-yet-active generation deferral self-classifies with. It carries the
// *_not_ready suffix so TestEveryReadinessFailureClassIsEnrolled
// (go/internal/storage/postgres/reducer_queue_readiness_enrollment_test.go)
// requires its enrollment in nonCountingReducerRetryFailureClasses: waiting on
// the projector's Ack is not a failure on the intent's own merits, so it must
// never erode the retry budget or dead-letter. Retries in this class are
// counted by eshu_dp_reducer_retry_surge_total{failure_class}.
const GenerationActivationNotReadyFailureClass = contractdomain.GenerationActivationNotReadyFailureClass

// GenerationNotYetActiveError reports that an intent's generation is pending
// before first activation or newer than the active one. It is retryable and
// self-classifies as GenerationActivationNotReadyFailureClass, and unwraps to
// ErrGenerationNotYetActive.
type GenerationNotYetActiveError = contractdomain.GenerationNotYetActiveError

// GenerationRebindLookupError reports that the rebind probe for a
// scope-keyed intent could not read the scope's active generation (#10106):
// the lookup itself failed transiently (a database or backend error), so the
// runtime cannot tell whether a successor generation carries the work. It is
// retryable and self-classifies as GenerationActivationNotReadyFailureClass,
// the enrolled non-counting class: waiting on a readable active generation
// is not a failure on the intent's own merits, so it must never erode the
// retry budget or dead-letter. It unwraps to the underlying lookup failure.
type GenerationRebindLookupError = contractdomain.GenerationRebindLookupError

// GenerationRebindExhaustedError reports that a scope-keyed intent's scope
// activated a newer generation on every rebind attempt within one Execute
// (#10106): activation churn outran the bounded rebind budget, so no
// generation stayed active long enough to confirm. Dropping the intent as
// superseded would silently lose work a later, settled generation still
// owes, so the runtime returns this retryable error instead and the durable
// queue re-runs the intent once activations settle. It self-classifies as
// GenerationActivationNotReadyFailureClass, the enrolled non-counting
// class: waiting for a settled active generation is not a failure on the
// intent's own merits, so it must never erode the retry budget.
type GenerationRebindExhaustedError = contractdomain.GenerationRebindExhaustedError

// GenerationFreshnessCheck aliases the Layer 0 contract.
type GenerationFreshnessCheck = contractdomain.GenerationFreshnessCheck
