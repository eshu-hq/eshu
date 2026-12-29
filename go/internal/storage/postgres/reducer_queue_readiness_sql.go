// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// nonCountingReducerRetryFailureClasses lists the durable failure_class values a
// readiness-gate miss self-classifies with. A retrying row in one of these classes
// is deferred until its upstream phase or endpoint commits, not failing on its own
// merits, so it is exempt from the retry budget on BOTH the Go retry decision
// (isNonCountingReducerRetryFailureClass) and the SQL claim attempt-count CASE
// (reducerClaimAttemptCountCaseSQL). Derived from WaitingDeferralMap() so the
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

// IsNonCountingReducerRetryFailureClass reports whether failureClass is exempt
// from the reducer retry budget — a readiness-gate miss that is deferred until
// its upstream phase commits rather than failing on its own merits. It exposes
// the same predicate the internal claim path uses so a caller can assert, in
// lockstep, that a failure class it models as counting (for example
// cypher.GraphWriteTimeoutFailureClass in the Ifá saturation regression) has not
// been accidentally added to the exempt set — a drift that would make the real
// queue retry forever while a counting-assumption model dead-letters.
func IsNonCountingReducerRetryFailureClass(failureClass string) bool {
	return isNonCountingReducerRetryFailureClass(failureClass)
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

// reducerClaimAttemptCountCaseSQL renders the attempt_count assignment for the
// claim UPDATE: a retrying row whose failure_class is a non-counting readiness
// class keeps its attempt_count; every other claim increments it. The batch
// claim query (which also serves the single-item Claim) aliases the updated
// table as "work" and calls this helper so the exempt-class set has one source.
func reducerClaimAttemptCountCaseSQL() string {
	return "CASE\n" +
		"            WHEN work.status = 'retrying' AND " +
		reducerNonCountingFailureClassPredicateSQL("work") +
		" THEN work.attempt_count\n" +
		"            ELSE work.attempt_count + 1\n" +
		"        END"
}

// reducerNonCountingFailureClassPredicateSQL renders the disjunction matching any
// non-counting readiness failure class for the given row alias. The chained-OR
// equality form (rather than IN (...)) keeps each class as a discrete
// "alias.failure_class = '...'" predicate so callers and tests can assert one
// class at a time.
func reducerNonCountingFailureClassPredicateSQL(alias string) string {
	predicates := make([]string, 0, len(nonCountingReducerRetryFailureClasses))
	for _, class := range nonCountingReducerRetryFailureClasses {
		predicates = append(predicates, alias+".failure_class = '"+class+"'")
	}
	return "(" + strings.Join(predicates, " OR ") + ")"
}

// The readiness gate builders live in pgshared (Wave 1A workflow/control
// extraction) so the reducer claim path and the workflow control store
// share one rendering without importing each other. The root names stay as
// aliases for the reducer and status callers.
var (
	reducerClaimReadinessRequirementsCTE           = pgshared.ReducerClaimReadinessRequirementsCTE
	reducerClaimReadinessCTEs                      = pgshared.ReducerClaimReadinessCTEs
	reducerClaimReadinessDomainsSQL                = pgshared.ReducerClaimReadinessDomainsSQL
	reducerClaimReadinessRequirementsSQL           = pgshared.ReducerClaimReadinessRequirementsSQL
	reducerClaimReadinessGateSQL                   = pgshared.ReducerClaimReadinessGateSQL
	reducerClaimReadinessObservabilityExemptionSQL = pgshared.ReducerClaimReadinessObservabilityExemptionSQL
	reducerClaimReadinessGateForGenerationSQL      = pgshared.ReducerClaimReadinessGateForGenerationSQL
	reducerClaimReadinessGateUnitSQL               = pgshared.ReducerClaimReadinessGateUnitSQL
	reducerClaimReadinessAcceptanceUnitSQL         = pgshared.ReducerClaimReadinessAcceptanceUnitSQL
)

type reducerClaimReadinessSpec = pgshared.ReducerClaimReadinessSpec

type reducerClaimReadinessRequirement = pgshared.ReducerClaimReadinessRequirement

var reducerClaimReadinessSpecs = pgshared.ReducerClaimReadinessSpecs

const (
	readinessGateClassCloudResourceUID          = pgshared.ReadinessGateClassCloudResourceUID
	readinessGateClassKubernetesWorkloadUID     = pgshared.ReadinessGateClassKubernetesWorkloadUID
	readinessGateClassSecurityGroupReachability = pgshared.ReadinessGateClassSecurityGroupReachability
	readinessGateClassEC2ScopePrefix            = pgshared.ReadinessGateClassEC2ScopePrefix
	readinessAcceptancePayloadEntityKey         = pgshared.ReadinessAcceptancePayloadEntityKey
	readinessAcceptanceScopePrefix              = pgshared.ReadinessAcceptanceScopePrefix
)
