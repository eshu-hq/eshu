// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariant

// Name is the closed set of invariant assertion names. Every production
// Always/Never call site passes one of the constants below, never a raw
// string, so a misspelled or undocumented name cannot reach the
// eshu_dp_runtime_invariant_violations_total{invariant} label. Adding a
// call site means adding a constant here, listing it in README.md and in
// the telemetry metrics/coverage docs; the parity test in names_test.go
// fails until all three agree.
type Name string

// Assertion names, one per production call site.
const (
	// NameSemanticQueueAttemptCountMonotonic guards the strictly
	// increasing AttemptCount step in semanticqueue.Retry.
	NameSemanticQueueAttemptCountMonotonic Name = "semanticqueue.attempt_count_monotonic"
	// NameRepositoryIdentityCanonicalRemoteKeyValid guards that a
	// remote-derived canonical identity in https:// form is a valid
	// host/path remote key in repositoryidentity.CanonicalRepositoryID.
	NameRepositoryIdentityCanonicalRemoteKeyValid Name = "repositoryidentity.canonical_remote_key_valid"
	// NameActivationLeaseTokenPositive guards the positive fencing token
	// on a claimed producer-activation obligation.
	NameActivationLeaseTokenPositive Name = "activation.lease_token_positive"
	// NamePostgresProjectorClaimAttemptPositive guards that a claimed
	// projector work row carries attempt_count >= 1: the claim statement
	// increments attempt_count, so a claimed row at zero means the
	// post-claim count was lost. A lost increment on a row that already
	// had attempt_count > 0 stays invisible here — positivity, not a
	// monotonicity step.
	NamePostgresProjectorClaimAttemptPositive Name = "postgres.projector_claim_attempt_positive"
)

// AllNames returns every assertion name constant, in declaration order.
// The parity test compares this list against the constants declared in
// this file and against the telemetry docs, so forgetting to register a
// new constant here fails the test.
func AllNames() []Name {
	return []Name{
		NameSemanticQueueAttemptCountMonotonic,
		NameRepositoryIdentityCanonicalRemoteKeyValid,
		NameActivationLeaseTokenPositive,
		NamePostgresProjectorClaimAttemptPositive,
	}
}

// String returns the metric-label value of the name.
func (n Name) String() string { return string(n) }
