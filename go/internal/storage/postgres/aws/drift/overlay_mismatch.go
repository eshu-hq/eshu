// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package drift

import "fmt"

// TerraformDriftOverlayGenerationMismatchFailureClass is the durable
// failure_class for DriftConfigGenerationMismatchError. It labels reducer
// retry, dead-letter, and log signals when a concurrent scope generation
// activation races a repeatable-read drift overlay snapshot. It is
// deliberately not enrolled in nonCountingReducerRetryFailureClasses so each
// retry consumes a claim attempt and a persistent mismatch still converges
// under the bounded dead-letter policy.
const TerraformDriftOverlayGenerationMismatchFailureClass = "terraform_drift_overlay_generation_mismatch"

// DriftConfigGenerationMismatchError reports that a drift overlay config read
// requested an anchor generation that is not the scope's active generation.
// Because a concurrent generation activation can race the repeatable-read
// overlay snapshot, this error is retryable and self-classifies under
// TerraformDriftOverlayGenerationMismatchFailureClass.
type DriftConfigGenerationMismatchError struct {
	ScopeID          string
	AnchorGeneration string
	ActiveGeneration string
}

// Error implements error, preserving the existing mismatch message format.
func (e *DriftConfigGenerationMismatchError) Error() string {
	return fmt.Sprintf(
		"terraform drift overlay config generation mismatch: anchor %q is not the scope's active generation %q",
		e.AnchorGeneration, e.ActiveGeneration,
	)
}

// Retryable marks a generation-activation race as retryable on the durable queue.
func (*DriftConfigGenerationMismatchError) Retryable() bool { return true }

// FailureClass names the failure for queue status, metrics, and operator triage.
func (*DriftConfigGenerationMismatchError) FailureClass() string {
	return TerraformDriftOverlayGenerationMismatchFailureClass
}
