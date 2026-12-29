// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package overlay

import "fmt"

// CrossplaneDeltaBaseRefusedFailureClass is the durable failure_class of a
// Crossplane SATISFIED_BY read that refused a delta-active scope's base. The
// materialization retracts every edge of its scope before it writes, so it
// cannot use the delta-only rows the other overlay readers fall back to: the
// read fails before the retract, and the intent dead-letters at once.
const CrossplaneDeltaBaseRefusedFailureClass = "crossplane_satisfied_by_delta_base_refused"

// Refusal is one reached delta-active scope whose base the projector refuses
// too: union_base_missing or union_scope_mismatch. ProbeErr is set when the
// refusal came from a failed retention-probe statement rather than a missing
// or pruned base.
type Refusal struct {
	// Target is the refused delta-active scope target.
	Target Target
	// Outcome is BaseMissing or ScopeMismatch.
	Outcome string
	// ProbeErr is non-nil when the refusal came from a failed retention probe.
	ProbeErr error
}

// CrossplaneDeltaBaseRefusedError reports a Crossplane SATISFIED_BY read that
// reached a delta-active scope whose base is missing, pruned, or whose delta
// carries no delta_generation repository fact. It is not retryable and
// self-classifies as CrossplaneDeltaBaseRefusedFailureClass.
type CrossplaneDeltaBaseRefusedError struct {
	// ScopeID is the refused delta-active scope: the intent's own scope for
	// the claim read, any scope the XRD read reached for the XRD read.
	ScopeID string
	// GenerationID is the refused scope's active delta generation.
	GenerationID string
	// Read is the leg that refused: claim, composition, or xrd.
	Read string
	// Outcome is union_base_missing or union_scope_mismatch.
	Outcome string
	// BaselineCommitSHA is the delta's fence commit. The refusal WARN log
	// carries it; it never enters the error string or a label.
	BaselineCommitSHA string
	// UnionBaseCommitSHA is the commit the base was looked up at.
	UnionBaseCommitSHA string
}

// Error names the scope, generation, leg, and outcome without the commit
// SHAs: SHAs stay out of error strings that metric classifiers may label.
func (e *CrossplaneDeltaBaseRefusedError) Error() string {
	return "crossplane satisfied-by " + e.Read + " read refused delta-active scope " + e.ScopeID +
		" generation " + e.GenerationID + " (" + e.Outcome + "): failing before the retract"
}

// Retryable reports false: a retry reads the same refused base.
func (*CrossplaneDeltaBaseRefusedError) Retryable() bool { return false }

// FailureClass returns CrossplaneDeltaBaseRefusedFailureClass.
func (*CrossplaneDeltaBaseRefusedError) FailureClass() string {
	return CrossplaneDeltaBaseRefusedFailureClass
}

// crossplaneDeltaBaseProbeError reports a Crossplane SATISFIED_BY read whose
// base resolution failed on the retention-probe statement. The base may be
// intact, so the read fails before the retract and retries.
type crossplaneDeltaBaseProbeError struct {
	read         string
	scopeID      string
	generationID string
	err          error
}

// Error names the leg, scope, and generation and wraps the probe failure.
func (e *crossplaneDeltaBaseProbeError) Error() string {
	return fmt.Sprintf("crossplane satisfied-by %s read: delta base retention probe failed for scope %s generation %s: %v",
		e.read, e.scopeID, e.generationID, e.err)
}

// Unwrap exposes the probe failure.
func (e *crossplaneDeltaBaseProbeError) Unwrap() error { return e.err }

// Retryable reports true: a failed probe statement is a transient fault.
func (*crossplaneDeltaBaseProbeError) Retryable() bool { return true }

// ManifestDependencyDeltaBaseRefusedFailureClass is the durable failure_class
// of a manifest dependency read that refused a delta-active scope's base. A
// retracting consumer cannot use the delta-only rows the default overlay
// reader falls back to: the refusing read fails before the consumer's retract,
// and the intent dead-letters at once.
const ManifestDependencyDeltaBaseRefusedFailureClass = "manifest_dependency_delta_base_refused"

// ManifestDeltaBaseRefusedError reports a manifest dependency read that
// reached a delta-active scope whose base is missing, pruned, or whose delta
// carries no delta_generation repository fact. It is not retryable and
// self-classifies as ManifestDependencyDeltaBaseRefusedFailureClass.
type ManifestDeltaBaseRefusedError struct {
	// ScopeID is the refused delta-active scope.
	ScopeID string
	// GenerationID is the refused scope's active delta generation.
	GenerationID string
	// Read is the manifest query text label that refused: plain,
	// maven_family, or repository.
	Read string
	// Outcome is union_base_missing or union_scope_mismatch.
	Outcome string
	// BaselineCommitSHA is the delta's fence commit. The refusal WARN log
	// carries it; it never enters the error string or a label.
	BaselineCommitSHA string
	// UnionBaseCommitSHA is the commit the base was looked up at.
	UnionBaseCommitSHA string
}

// Error names the scope, generation, read, and outcome without the commit
// SHAs: SHAs stay out of error strings that metric classifiers may label.
func (e *ManifestDeltaBaseRefusedError) Error() string {
	return "manifest dependency " + e.Read + " read refused delta-active scope " + e.ScopeID +
		" generation " + e.GenerationID + " (" + e.Outcome + "): failing before the consumer's retract"
}

// Retryable reports false: a retry reads the same refused base.
func (*ManifestDeltaBaseRefusedError) Retryable() bool { return false }

// FailureClass returns ManifestDependencyDeltaBaseRefusedFailureClass.
func (*ManifestDeltaBaseRefusedError) FailureClass() string {
	return ManifestDependencyDeltaBaseRefusedFailureClass
}

// manifestDeltaBaseProbeError reports a manifest dependency read whose base
// resolution failed on the retention-probe statement. The base may be intact,
// so the read fails and retries.
type manifestDeltaBaseProbeError struct {
	read         string
	scopeID      string
	generationID string
	err          error
}

// Error names the read, scope, and generation and wraps the probe failure.
func (e *manifestDeltaBaseProbeError) Error() string {
	return fmt.Sprintf("manifest dependency %s read: delta base retention probe failed for scope %s generation %s: %v",
		e.read, e.scopeID, e.generationID, e.err)
}

// Unwrap exposes the probe failure.
func (e *manifestDeltaBaseProbeError) Unwrap() error { return e.err }

// Retryable reports true: a failed probe statement is a transient fault.
func (*manifestDeltaBaseProbeError) Retryable() bool { return true }

// ManifestRefusal turns one manifest read's refusals into the read's error, or
// nil when there are none. A probe failure on any refused scope wins and
// retries, because the base may be intact. Otherwise the first refusal
// recorded is returned as the non-retryable ManifestDeltaBaseRefusedError.
func ManifestRefusal(read string, refusals []Refusal) error {
	if len(refusals) == 0 {
		return nil
	}
	for _, refusal := range refusals {
		if refusal.ProbeErr != nil {
			return &manifestDeltaBaseProbeError{
				read: read, scopeID: refusal.Target.ScopeID,
				generationID: refusal.Target.GenerationID, err: refusal.ProbeErr,
			}
		}
	}
	first := refusals[0]
	return &ManifestDeltaBaseRefusedError{
		ScopeID:            first.Target.ScopeID,
		GenerationID:       first.Target.GenerationID,
		Read:               read,
		Outcome:            first.Outcome,
		BaselineCommitSHA:  first.Target.Commits.Baseline,
		UnionBaseCommitSHA: first.Target.Commits.UnionBase,
	}
}

// CrossplaneRefusal turns one Crossplane leg's refusals into the read's error,
// or nil when there are none. A probe failure on any refused scope wins and
// retries, because the base may be intact. Otherwise the first refusal
// recorded is returned as the non-retryable CrossplaneDeltaBaseRefusedError.
func CrossplaneRefusal(read string, refusals []Refusal) error {
	if len(refusals) == 0 {
		return nil
	}
	for _, refusal := range refusals {
		if refusal.ProbeErr != nil {
			return &crossplaneDeltaBaseProbeError{
				read: read, scopeID: refusal.Target.ScopeID,
				generationID: refusal.Target.GenerationID, err: refusal.ProbeErr,
			}
		}
	}
	first := refusals[0]
	return &CrossplaneDeltaBaseRefusedError{
		ScopeID:            first.Target.ScopeID,
		GenerationID:       first.Target.GenerationID,
		Read:               read,
		Outcome:            first.Outcome,
		BaselineCommitSHA:  first.Target.Commits.Baseline,
		UnionBaseCommitSHA: first.Target.Commits.UnionBase,
	}
}
