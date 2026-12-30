// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

const (
	readinessAcceptancePayloadEntityKey = pgshared.ReadinessAcceptancePayloadEntityKey
	readinessAcceptanceScopePrefix      = pgshared.ReadinessAcceptanceScopePrefix

	readinessGateClassCloudResourceUID          = pgshared.ReadinessGateClassCloudResourceUID
	readinessGateClassKubernetesWorkloadUID     = pgshared.ReadinessGateClassKubernetesWorkloadUID
	readinessGateClassSecurityGroupReachability = pgshared.ReadinessGateClassSecurityGroupReachability
	readinessGateClassEC2ScopePrefix            = pgshared.ReadinessGateClassEC2ScopePrefix
)

// nonCountingReducerRetryFailureClasses lists the durable failure_class values a
// readiness-gate miss self-classifies with. A retrying row in one of these classes
// is deferred until its upstream phase or endpoint commits, not failing on its own
// merits, so it is exempt from the retry budget on BOTH the Go retry decision
// (IsNonCountingReducerRetryFailureClass) and the SQL claim attempt-count CASE
// (ReducerClaimAttemptCountCaseSQL). Derived from WaitingDeferralMap() so the
// waiting deferral map is the single source of truth (#12919).
var nonCountingReducerRetryFailureClasses = nonCountingReducerRetryFailureClassesFrom(WaitingDeferralMap())

func nonCountingReducerRetryFailureClassesFrom(entries []WaitingDeferral) []string {
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.Counting {
			continue
		}
		out = append(out, entry.FailureClass)
	}
	return out
}

// NonCountingReducerRetryFailureClasses returns a copy of every failure class
// exempt from the reducer retry budget, in declaration order. It exists so a
// consumer that keeps its own per-class decision (the golden-corpus gate's
// pre-maintenance tolerated set) can assert in tests that it decided every
// class, including one added here later. The copy keeps callers from mutating
// the set the claim path derives its exemption from; storage/postgres stays
// its single owner.
func NonCountingReducerRetryFailureClasses() []string {
	return slices.Clone(nonCountingReducerRetryFailureClasses)
}

// ReducerClaimAttemptCountCaseSQL renders the attempt_count assignment for the
// claim UPDATE: a retrying row whose failure_class is a non-counting readiness
// class keeps its attempt_count; every other claim increments it. The batch
// claim query (which also serves the single-item Claim) aliases the updated
// table as "work" and calls this helper so the exempt-class set has one source.
func ReducerClaimAttemptCountCaseSQL() string {
	return "CASE\n" +
		"            WHEN work.status = 'retrying' AND " +
		ReducerNonCountingFailureClassPredicateSQL("work") +
		" THEN work.attempt_count\n" +
		"            ELSE work.attempt_count + 1\n" +
		"        END"
}

// ReducerNonCountingFailureClassPredicateSQL renders the disjunction matching any
// non-counting readiness failure class for the given row alias. The chained-OR
// equality form (rather than IN (...)) keeps each class as a discrete
// "alias.failure_class = '...'" predicate so callers and tests can assert one
// class at a time.
func ReducerNonCountingFailureClassPredicateSQL(alias string) string {
	predicates := make([]string, 0, len(nonCountingReducerRetryFailureClasses))
	for _, class := range nonCountingReducerRetryFailureClasses {
		predicates = append(predicates, alias+".failure_class = '"+class+"'")
	}
	return "(" + strings.Join(predicates, " OR ") + ")"
}

// The readiness gate SQL builders live in internal/pgshared (Wave 1A-L3,
// #13538) so root status and sweep statements share them without an import
// cycle. This package keeps the historical unexported names through these
// aliases; there are no forwarding func wrappers.
var (
	reducerClaimReadinessRequirementsCTE           = pgshared.ReducerClaimReadinessRequirementsCTE
	reducerClaimReadinessCTEs                      = pgshared.ReducerClaimReadinessCTEs
	reducerClaimReadinessDomainsSQL                = pgshared.ReducerClaimReadinessDomainsSQL
	reducerClaimReadinessRequirementsSQL           = pgshared.ReducerClaimReadinessRequirementsSQL
	reducerClaimReadinessGateSQL                   = pgshared.ReducerClaimReadinessGateSQL
	reducerClaimReadinessObservabilityExemptionSQL = pgshared.ReducerClaimReadinessObservabilityExemptionSQL
	reducerClaimReadinessGateForGenerationSQL      = pgshared.ReducerClaimReadinessGateForGenerationSQL
	reducerClaimReadinessGateUnitSQL               = pgshared.ReducerClaimReadinessGateUnitSQL
)
