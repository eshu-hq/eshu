// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import (
	"context"
	"errors"
	"fmt"

	contractdomain "github.com/eshu-hq/eshu/go/internal/contract/domain"
)

// GenerationFreshnessCheck reports whether the given generation is still
// the active generation for the scope. Returns (true, nil) if current,
// (false, nil) if superseded, or (false, err) on lookup failure. A generation
// that is pending before first activation or newer than the active one is
// neither: the check returns (false, GenerationNotYetActiveError), a retryable,
// self-classifying error, so callers must propagate the error (wrapped with
// %w) rather than treat false as supersession (#6686).
type GenerationFreshnessCheck = contractdomain.GenerationFreshnessCheck

// ActiveGenerationID returns the scope's currently active generation id.
// It reports found=false when the scope is unknown or has no active
// generation. The runtime uses it to rebind a scope-keyed intent whose
// scheduling generation was superseded before execution onto the active
// snapshot (#10106); only domains whose handler is a pure function of the
// scope's active snapshot may be rebound (see Runtime.execute).
type ActiveGenerationID func(ctx context.Context, scopeID string) (generationID string, found bool, err error)

// PriorGenerationCheck reports whether the scope has a generation strictly
// older than the given generation in activation order (ingested_at, then
// generation id). A generation committed after the given one never counts, so
// the answer does not depend on queue timing (#8167). Retract paths use it,
// through DecideFirstGenerationRetract, to skip no-op cleanup on first writes
// while preserving cleanup on refreshes and retries.
type PriorGenerationCheck func(ctx context.Context, scopeID, generationID string) (bool, error)

// PriorGenerationID returns the scope's generation immediately before the
// given generation, ordered by observation time with the generation id as the
// deterministic tie-break. It reports found=false when the scope has no
// earlier generation (first write: no diff source, no retract). Generation
// diff retracts (#6887) load the predecessor's facts through the standard
// FactLoader and diff their extracted uids against the current generation's
// to enumerate delete candidates.
type PriorGenerationID func(ctx context.Context, scopeID, generationID string) (prior string, found bool, err error)

// EC2PostureCandidate is one EC2 instance identity for the #6887 liveness
// probe: the graph node uid a handler extracted plus the posture identity
// tuple that proves it. The tuple fields may be unnormalized (blank
// resource_type, surrounding whitespace); the probe normalizes them with the
// unscoped reader's semantics before matching, so handlers pass extraction
// output through unchanged.
type EC2PostureCandidate struct {
	// UID is the canonical cloud_resource_uid of the candidate node.
	UID string
	// AccountID is the raw provider account identifier.
	AccountID string
	// Region is the provider region.
	Region string
	// ResourceType is the posture resource_type (blank means the EC2 default).
	ResourceType string
	// InstanceID is the instance id when known.
	InstanceID string
	// ARN is the instance ARN fallback when the instance id is unknown.
	ARN string
}

// ErrGenerationNotYetActive is the sentinel a GenerationFreshnessCheck wraps
// when an intent's generation is pending before first activation or newer than
// the scope's active generation: its projector has enqueued work but has not yet
// acknowledged, so the generation is about to activate rather than superseded.
// Skipping that intent as superseded would ack it succeeded, and nothing
// re-drives it after activation (#6686), so the check returns this error
// instead and the durable queue retries the intent while it is pending.
// Terminal lifecycle behavior is decided by the freshness check and handler.
var ErrGenerationNotYetActive = errors.New("reducer intent generation is pending and not yet active")

// GenerationActivationNotReadyFailureClass is the durable failure_class a
// not-yet-active generation deferral self-classifies with. It carries the
// *_not_ready suffix so TestEveryReadinessFailureClassIsEnrolled
// (go/internal/storage/postgres/reducer_queue_readiness_enrollment_test.go)
// requires its enrollment in nonCountingReducerRetryFailureClasses: waiting on
// the projector's Ack is not a failure on the intent's own merits, so it must
// never erode the retry budget or dead-letter. Retries in this class are
// counted by eshu_dp_reducer_retry_surge_total{failure_class}.
const GenerationActivationNotReadyFailureClass = "generation_activation_not_ready"

// GenerationNotYetActiveError reports that an intent's generation is pending
// before first activation or newer than the active one. It is retryable and
// self-classifies as GenerationActivationNotReadyFailureClass, and unwraps to
// ErrGenerationNotYetActive.
type GenerationNotYetActiveError struct {
	// ScopeID is the intent's ingestion scope.
	ScopeID string
	// GenerationID is the intent's pending generation.
	GenerationID string
	// ActiveGenerationID is the scope's active generation when the check ran.
	// It is empty when the scope has no active generation yet.
	ActiveGenerationID string
}

// Error describes the scope, the pending generation, and the active one.
func (e GenerationNotYetActiveError) Error() string {
	if e.ActiveGenerationID == "" {
		return fmt.Sprintf("%s: scope %s generation %s pending, no active generation",
			ErrGenerationNotYetActive.Error(), e.ScopeID, e.GenerationID)
	}
	return fmt.Sprintf("%s: scope %s generation %s pending, active generation %s",
		ErrGenerationNotYetActive.Error(), e.ScopeID, e.GenerationID, e.ActiveGenerationID)
}

// Unwrap exposes ErrGenerationNotYetActive to errors.Is.
func (GenerationNotYetActiveError) Unwrap() error { return ErrGenerationNotYetActive }

// Retryable reports true: the durable queue re-runs the intent after its
// retry delay.
func (GenerationNotYetActiveError) Retryable() bool { return true }

// FailureClass returns GenerationActivationNotReadyFailureClass.
func (GenerationNotYetActiveError) FailureClass() string {
	return GenerationActivationNotReadyFailureClass
}

// GenerationRebindLookupError reports that the rebind probe for a
// scope-keyed intent could not read the scope's active generation (#10106):
// the lookup itself failed transiently (a database or backend error), so the
// runtime cannot tell whether a successor generation carries the work. It is
// retryable and self-classifies as GenerationActivationNotReadyFailureClass,
// the enrolled non-counting class: waiting on a readable active generation
// is not a failure on the intent's own merits, so it must never erode the
// retry budget or dead-letter. It unwraps to the underlying lookup failure.
type GenerationRebindLookupError struct {
	// ScopeID is the intent's ingestion scope.
	ScopeID string
	// GenerationID is the superseded generation the intent was scheduled against.
	GenerationID string
	// Err is the underlying active-generation lookup failure.
	Err error
}

// Error describes the scope, the scheduled generation, and the lookup failure.
func (e GenerationRebindLookupError) Error() string {
	return fmt.Sprintf(
		"generation rebind lookup not ready: scope %s generation %s: active generation lookup: %v",
		e.ScopeID, e.GenerationID, e.Err,
	)
}

// Unwrap exposes the underlying lookup failure to errors.Is and errors.As.
func (e GenerationRebindLookupError) Unwrap() error { return e.Err }

// Retryable reports true: the durable queue re-runs the intent after its
// retry delay, by which time the transient lookup failure may have cleared.
func (GenerationRebindLookupError) Retryable() bool { return true }

// FailureClass returns GenerationActivationNotReadyFailureClass.
func (GenerationRebindLookupError) FailureClass() string {
	return GenerationActivationNotReadyFailureClass
}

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
type GenerationRebindExhaustedError struct {
	// ScopeID is the intent's ingestion scope.
	ScopeID string
	// GenerationID is the last generation the intent rebound to, itself
	// superseded before it could be confirmed active.
	GenerationID string
	// ActiveGenerationID is the scope's active generation at exhaustion,
	// when a final lookup could still read one.
	ActiveGenerationID string
	// Rebounds is how many rebinds were attempted before giving up.
	Rebounds int
}

// Error describes the scope and the generations the rebind chased.
func (e GenerationRebindExhaustedError) Error() string {
	return fmt.Sprintf(
		"generation rebind exhausted: scope %s generation %s superseded after %d rebound(s), active generation %s",
		e.ScopeID, e.GenerationID, e.Rebounds, e.ActiveGenerationID,
	)
}

// Retryable reports true: the durable queue re-runs the intent after its
// retry delay, by which time one generation is settled active.
func (GenerationRebindExhaustedError) Retryable() bool { return true }

// FailureClass returns GenerationActivationNotReadyFailureClass.
func (GenerationRebindExhaustedError) FailureClass() string {
	return GenerationActivationNotReadyFailureClass
}
