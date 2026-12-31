// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reader

import (
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"
)

// DefaultMaxRows bounds the total live rows a single FactReader call may
// materialize across all requested kinds and keyset pages before failing closed
// with *RowLimitExceededError. It aligns with pack.HardMaxInputFacts so a wide
// cross-scope or single-scope read cannot grow unboundedly in memory.
const DefaultMaxRows = 100000

// RowLimitExceededFailureClass is the durable failure_class of a FactReader
// read that exceeded Env.MaxRows.
const RowLimitExceededFailureClass = "fact_reader_row_limit_exceeded"

// RowLimitExceededError reports that a FactReader read encountered more than
// Limit live rows and stopped paging instead of materializing an unbounded
// corpus in memory.
type RowLimitExceededError struct {
	// Read names the read that exceeded Limit ("list facts by kind",
	// "list active facts by kind", or "list delta base facts by kind").
	Read string
	// Limit is the configured Env.MaxRows bound that was exceeded.
	Limit int
}

// Error names the read and the configured row bound.
func (e *RowLimitExceededError) Error() string {
	return fmt.Sprintf("fact reader %s exceeded row limit %d", e.Read, e.Limit)
}

// Retryable is always false: retrying the same corpus shape hits the same
// bound.
func (e *RowLimitExceededError) Retryable() bool { return false }

// FailureClass returns RowLimitExceededFailureClass.
func (e *RowLimitExceededError) FailureClass() string { return RowLimitExceededFailureClass }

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
