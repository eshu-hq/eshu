// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"context"
	"time"

	"github.com/eshu-hq/eshu/go/internal/workflow"
)

const publicAdvisoryPublishAttempts = 3

// PublicAdvisoryTerminalError classifies terminal public-advisory publication failures.
type PublicAdvisoryTerminalError struct {
	Reason string
	Cause  error
}

func (e PublicAdvisoryTerminalError) Error() string {
	switch e.Reason {
	case "receipt_incomplete":
		return "public advisory generation has no complete staged receipt"
	default:
		return "public advisory publication failed after three same-claim attempts"
	}
}

func (e PublicAdvisoryTerminalError) Unwrap() error { return e.Cause }

// TerminalFailure reports that public-advisory publication failures are terminal.
func (e PublicAdvisoryTerminalError) TerminalFailure() bool { return true }

// FailureClass classifies terminal public-advisory publication failure reasons.
func (e PublicAdvisoryTerminalError) FailureClass() string {
	if e.Reason == "receipt_incomplete" {
		return "public_advisory_receipt_incomplete"
	}
	return "public_advisory_publish_exhausted"
}

// FailureOperation identifies the failing operation for telemetry and retry routing.
func (e PublicAdvisoryTerminalError) FailureOperation() string {
	return "public_advisory_publish"
}

// PublishPublicAdvisoryWithRetry retries post-commit public advisory publication up to 3 attempts.
func PublishPublicAdvisoryWithRetry(ctx context.Context,
	authority PublicAdvisoryGenerationAuthority, mutation workflow.ClaimMutation,
	scopeID, generationID string,
) (bool, error) {
	for attempt := 1; attempt <= publicAdvisoryPublishAttempts; attempt++ {
		published, err := authority.PublishCompletePublicAdvisoryGeneration(ctx, mutation,
			scopeID, generationID)
		if err == nil {
			return published, nil
		}
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if attempt == publicAdvisoryPublishAttempts {
			return false, PublicAdvisoryTerminalError{Reason: "retry_exhausted", Cause: err}
		}
		delay := time.Duration(attempt) * 100 * time.Millisecond
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false, ctx.Err()
		case <-timer.C:
		}
	}
	return false, PublicAdvisoryTerminalError{Reason: "retry_exhausted"}
}
