// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reader

import (
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"
)

// DeltaBaseRefusalFailureClass is the durable failure_class of a cross-scope
// read that reached a delta-active scope whose base is missing, pruned, or
// whose delta carries no delta_generation repository fact.
const DeltaBaseRefusalFailureClass = "fact_reader_delta_base_refused"

// DeltaBaseRefusedError reports a cross-scope read that refused to return
// delta-only rows for a delta-active scope. A rule pack joining over a scope's
// partial rows would admit wrong matches, so the read fails instead. It is not
// retryable unless the refusal came from a failed retention probe, which wraps
// the probe error.
type DeltaBaseRefusedError struct {
	// ScopeID is the refused delta-active scope.
	ScopeID string
	// GenerationID is the scope's active delta generation.
	GenerationID string
	// Outcome is overlay.BaseMissing or overlay.ScopeMismatch.
	Outcome string
	// ProbeErr is set when a failed retention-probe statement caused the
	// refusal; the base may be intact, so a retry can succeed.
	ProbeErr error
}

// Error names the scope, generation and outcome, never a commit SHA.
func (e *DeltaBaseRefusedError) Error() string {
	msg := fmt.Sprintf("fact reader refused delta-active scope %s generation %s (%s)", e.ScopeID, e.GenerationID, e.Outcome)
	if e.ProbeErr != nil {
		msg += ": " + e.ProbeErr.Error()
	}
	return msg
}

// Unwrap exposes the retention-probe failure, if any.
func (e *DeltaBaseRefusedError) Unwrap() error { return e.ProbeErr }

// Retryable is true only for a failed retention probe.
func (e *DeltaBaseRefusedError) Retryable() bool { return e.ProbeErr != nil }

// FailureClass returns DeltaBaseRefusalFailureClass for a missing, pruned, or
// mismatched base. A transient retention-probe failure returns "" so retry
// classification follows the wrapped SQLSTATE rather than the terminal
// refusal class.
func (e *DeltaBaseRefusedError) FailureClass() string {
	if e.ProbeErr != nil {
		return ""
	}
	return DeltaBaseRefusalFailureClass
}

// deltaBaseRefusal returns the read's refusal error, or nil without refusals.
// A probe failure wins: it retries, while a missing base does not.
func deltaBaseRefusal(refusals []overlay.Refusal) error {
	if len(refusals) == 0 {
		return nil
	}
	chosen := refusals[0]
	for _, refusal := range refusals {
		if refusal.ProbeErr != nil {
			chosen = refusal
			break
		}
	}
	return &DeltaBaseRefusedError{
		ScopeID:      chosen.Target.ScopeID,
		GenerationID: chosen.Target.GenerationID,
		Outcome:      chosen.Outcome,
		ProbeErr:     chosen.ProbeErr,
	}
}
