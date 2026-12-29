// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package suppress

import (
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
)

// SupplyChainSuppressionStateActive defines a supply-chain domain constant in the suppress package.
const

// SupplyChainSuppressionStateActive means no suppression matched the
// finding; the finding is visible by default.
SupplyChainSuppressionStateActive scfinding.SupplyChainSuppressionState = "active"

// SupplyChainSuppressionStateNotAffected defines a supply-chain domain constant in the suppress package.
const

// SupplyChainSuppressionStateNotAffected means a VEX or operator-policy
// suppression asserts the finding is not exploitable in this context.
// Hidden from the default API view but available with include_suppressed.
SupplyChainSuppressionStateNotAffected scfinding.SupplyChainSuppressionState = "not_affected"

// SupplyChainSuppressionStateAcceptedRisk defines a supply-chain domain constant in the suppress package.
const

// SupplyChainSuppressionStateAcceptedRisk means an operator has accepted
// the residual risk. Hidden from the default view; explanation preserved.
SupplyChainSuppressionStateAcceptedRisk scfinding.SupplyChainSuppressionState = "accepted_risk"

// SupplyChainSuppressionStateFalsePositive defines a supply-chain domain constant in the suppress package.
const

// SupplyChainSuppressionStateFalsePositive means an operator asserts the
// finding is a false positive. Hidden from the default view.
SupplyChainSuppressionStateFalsePositive scfinding.SupplyChainSuppressionState = "false_positive"

// SupplyChainSuppressionStateIgnored defines a supply-chain domain constant in the suppress package.
const

// SupplyChainSuppressionStateIgnored means a temporary operator ignore is
// in effect. Hidden from the default view until expiration.
SupplyChainSuppressionStateIgnored scfinding.SupplyChainSuppressionState = "ignored"

// SupplyChainSuppressionStateExpired defines a supply-chain domain constant in the suppress package.
const

// SupplyChainSuppressionStateExpired means the matched suppression has an
// expires_at that has already passed. The finding stays visible and the
// expired suppression is preserved on the decision for audit.
SupplyChainSuppressionStateExpired scfinding.SupplyChainSuppressionState = "expired"

// SupplyChainSuppressionStateProviderDismissed defines a supply-chain domain constant in the suppress package.
const

// SupplyChainSuppressionStateProviderDismissed means a provider-dismissal
// suppression points at provider-side evidence (for example a GitHub
// Dependabot dismissal). Provider dismissals are evidence, not automatic
// Eshu suppressions: the finding stays visible by default and the
// provider link is preserved.
SupplyChainSuppressionStateProviderDismissed scfinding.SupplyChainSuppressionState = "provider_dismissed"

// SupplyChainSuppressionStateScopeMismatch defines a supply-chain domain constant in the suppress package.
const

// SupplyChainSuppressionStateScopeMismatch means a suppression existed for
// adjacent identity but did not match the finding's identity or evidence
// path. Preserved so operators can audit drift between the suppression's
// intent and the actual finding shape.
SupplyChainSuppressionStateScopeMismatch scfinding.SupplyChainSuppressionState = "scope_mismatch"

// SupplyChainSuppressionStateAdvisoryRetracted defines a supply-chain domain constant in the suppress package.
const

// SupplyChainSuppressionStateAdvisoryRetracted means every source
// observation of the finding's CVE group rejected or withdrew its advisory
// (NVD Rejected, OSV withdrawn). The reducer sets it from source evidence
// alone; no suppression fact or operator can assert it. Hidden from the
// default view, with the reason and any replacement kept on the finding.
// An operator suppression is authoritative over the operator's risk
// decision and never over whether the advisory exists, so in the derivation
// a retraction outranks every operator suppression (#9695). The materialized
// view follows once the operator scope has re-derived; until then its older
// copy can still override the source copy's state in the winners query.
SupplyChainSuppressionStateAdvisoryRetracted scfinding.SupplyChainSuppressionState = "advisory_retracted"

// SupplyChainSuppressionStates returns every state the reducer can emit.
func SupplyChainSuppressionStates() []scfinding.SupplyChainSuppressionState {
	return []scfinding.SupplyChainSuppressionState{
		SupplyChainSuppressionStateActive,
		SupplyChainSuppressionStateNotAffected,
		SupplyChainSuppressionStateAcceptedRisk,
		SupplyChainSuppressionStateFalsePositive,
		SupplyChainSuppressionStateIgnored,
		SupplyChainSuppressionStateExpired,
		SupplyChainSuppressionStateProviderDismissed,
		SupplyChainSuppressionStateScopeMismatch,
		SupplyChainSuppressionStateAdvisoryRetracted,
	}
}

// SupplyChainSuppressionHiddenStates returns the states whose findings are
// hidden from the default API/MCP view (operator-asserted local
// suppressions). Provider dismissals, expired suppressions, and scope
// mismatches remain visible.
func SupplyChainSuppressionHiddenStates() []scfinding.SupplyChainSuppressionState {
	return []scfinding.SupplyChainSuppressionState{
		SupplyChainSuppressionStateNotAffected,
		SupplyChainSuppressionStateAcceptedRisk,
		SupplyChainSuppressionStateFalsePositive,
		SupplyChainSuppressionStateIgnored,
		SupplyChainSuppressionStateAdvisoryRetracted,
	}
}

// SupplyChainSuppressionStateIsHidden reports whether the state hides the
// finding from the default view. Callers can still opt in via
// include_suppressed.
func SupplyChainSuppressionStateIsHidden(state scfinding.SupplyChainSuppressionState) bool {
	for _, hidden := range SupplyChainSuppressionHiddenStates() {
		if hidden == state {
			return true
		}
	}
	return false
}

// VulnerabilitySuppressionScope is the bounded scope a suppression applies to.
// Empty fields are wildcards.
type VulnerabilitySuppressionScope struct {
	CVEID         string
	AdvisoryID    string
	PackageID     string
	PURL          string
	RepositoryID  string
	SubjectDigest string
	EvidencePath  []string
	// Environment, WorkloadID, and ServiceID are optional conjuncts on a
	// discoverable vulnerability identity. They never identify a vulnerability
	// alone. Environment is canonicalized through the shared alias contract.
	//
	// Findings currently store one suppression decision over independent
	// flattened deployment lists. Every referenced dimension must therefore
	// have at most one observed value; otherwise one matching value would hide
	// sibling contexts. Ambiguous aggregates fail closed to scope_mismatch.
	Environment string
	WorkloadID  string
	ServiceID   string
	// WorkloadRepositoryID is the optional workload_repository_id the
	// collector asserts beside Scope.WorkloadID (#5385): the explicit
	// repository the ladder restricts a handle to. It never widens a
	// match; the vulnerability identity anchors stay authoritative.
	WorkloadRepositoryID string
	// WorkloadUnresolved is set by ResolveSuppressionWorkloadScopes when
	// the scope's workload handle spans more than one repository. The
	// suppression then applies to neither tenant: the workload dimension
	// fails closed to no-match while the raw handle stays on the scope
	// for audit.
	WorkloadUnresolved bool
}

// VulnerabilitySuppression is a decoded VEX or operator-policy suppression
// fact ready for reducer evaluation.
//
// ExpiresAtRaw, ExpiresAtPresent, and ExpiresAtParseFailed together let the
// evaluator distinguish three cases that must NOT collapse into one:
//
//   - missing expiration: ExpiresAtPresent=false → suppression is timeless
//   - valid expiration:   ExpiresAtPresent=true, ExpiresAtParseFailed=false →
//     compare ExpiresAt against the evaluation clock
//   - invalid expiration: ExpiresAtPresent=true, ExpiresAtParseFailed=true →
//     treat as already-expired so a malformed timestamp can never silently
//     extend the suppression's life. The raw value is preserved for audit.
type VulnerabilitySuppression struct {
	SuppressionID        string
	Source               string
	Justification        string
	Author               string
	AuthoredAt           time.Time
	ExpiresAt            time.Time
	ExpiresAtRaw         string
	ExpiresAtPresent     bool
	ExpiresAtParseFailed bool
	Reason               string
	Scope                VulnerabilitySuppressionScope
	EvidenceRef          string
	VEXDocumentID        string
	VEXStatementID       string
}

// SuppressionMatchedViaDirect defines a supply-chain domain constant in the suppress package.
const

// SuppressionMatchedViaDirect means the scope named the finding's own
// cve_id or advisory_id.
SuppressionMatchedViaDirect = "direct"

// SuppressionMatchedViaGroupMember defines a supply-chain domain constant in the suppress package.
const

// SuppressionMatchedViaGroupMember means the scope named a non-canonical
// member of the finding's advisory group.
SuppressionMatchedViaGroupMember = "group_member"

// EvaluateSupplyChainSuppression returns the suppression decision for one
// finding. Selection is deterministic:
//
//  0. A source retraction of the whole advisory (finding.AdvisoryRetraction)
//     wins over everything below: the advisory no longer stands, so no
//     operator decision about it can keep the finding visible.
//  1. Active operator/VEX suppression (unexpired, scope matches) wins; ties
//     broken by latest AuthoredAt, then lexicographic SuppressionID.
//  2. Provider-dismissal evidence wins when no operator suppression matched.
//  3. Expired suppression preserved when no active or provider match exists.
//  4. Scope-mismatch preserved when only mismatched suppressions exist.
//  5. Otherwise active.
//
// The decision retains suppression provenance for every non-active state so
// callers can explain why a finding is hidden or why a related suppression
// did not apply.
func EvaluateSupplyChainSuppression(
	finding scfinding.SupplyChainImpactFinding,
	suppressions []VulnerabilitySuppression,
	now time.Time,
) scfinding.SupplyChainSuppressionDecision {
	if finding.AdvisoryRetraction != nil {
		return decisionFromAdvisoryRetraction(*finding.AdvisoryRetraction)
	}
	if len(suppressions) == 0 {
		return scfinding.SupplyChainSuppressionDecision{State: SupplyChainSuppressionStateActive}
	}
	var (
		activeMatch   *VulnerabilitySuppression
		providerMatch *VulnerabilitySuppression
		expiredMatch  *VulnerabilitySuppression
		scopeMismatch *VulnerabilitySuppression
	)
	for i := range suppressions {
		suppression := &suppressions[i]
		if !suppressionAdjacent(finding, *suppression) {
			continue
		}
		if !SuppressionScopeMatchesFinding(finding, *suppression) {
			scopeMismatch = preferredSuppression(scopeMismatch, suppression)
			continue
		}
		if suppressionIsExpired(*suppression, now) {
			expiredMatch = preferredSuppression(expiredMatch, suppression)
			continue
		}
		if suppression.Source == chain.VulnerabilitySuppressionSourceProviderDismissal {
			providerMatch = preferredSuppression(providerMatch, suppression)
			continue
		}
		activeMatch = preferredSuppression(activeMatch, suppression)
	}

	if activeMatch != nil {
		return withMatchedIdentity(finding, *activeMatch, decisionFromActiveOperatorSuppression(*activeMatch))
	}
	if providerMatch != nil {
		return withMatchedIdentity(finding, *providerMatch, decisionFromProviderSuppression(*providerMatch))
	}
	if expiredMatch != nil {
		return withMatchedIdentity(finding, *expiredMatch, decisionFromExpiredSuppression(*expiredMatch))
	}
	if scopeMismatch != nil {
		return withMatchedIdentity(finding, *scopeMismatch, decisionFromScopeMismatch(finding, *scopeMismatch))
	}
	return scfinding.SupplyChainSuppressionDecision{State: SupplyChainSuppressionStateActive}
}

// withMatchedIdentity stamps the decision with which identity the winning
// suppression named and through which scope field (#10409 D1). The cve_id
// field is consulted first so the provenance is deterministic when both
// fields name the finding. A suppression adjacent only through a
// non-identity anchor leaves the fields empty.
func withMatchedIdentity(finding scfinding.SupplyChainImpactFinding, s VulnerabilitySuppression, decision scfinding.SupplyChainSuppressionDecision) scfinding.SupplyChainSuppressionDecision {
	for _, candidate := range []struct {
		field string
		value string
	}{
		{field: "cve_id", value: s.Scope.CVEID},
		{field: "advisory_id", value: s.Scope.AdvisoryID},
	} {
		matched, viaGroup, ok := findingMatchableID(candidate.value, finding)
		if !ok {
			continue
		}
		decision.MatchedID = matched
		decision.MatchedField = candidate.field
		decision.MatchedVia = SuppressionMatchedViaDirect
		if viaGroup {
			decision.MatchedVia = SuppressionMatchedViaGroupMember
		}
		return decision
	}
	return decision
}

// preferredSuppression returns the candidate that the former stable sort
// would place first: newest authored time, then lexicographically smallest
// ID. Exact ties preserve the first input record.
func preferredSuppression(
	current *VulnerabilitySuppression,
	candidate *VulnerabilitySuppression,
) *VulnerabilitySuppression {
	if current == nil ||
		candidate.AuthoredAt.After(current.AuthoredAt) ||
		(candidate.AuthoredAt.Equal(current.AuthoredAt) && candidate.SuppressionID < current.SuppressionID) {
		return candidate
	}
	return current
}

func decisionFromActiveOperatorSuppression(s VulnerabilitySuppression) scfinding.SupplyChainSuppressionDecision {
	state := suppressionStateForJustification(s.Justification)
	return scfinding.SupplyChainSuppressionDecision{
		State:          state,
		SuppressionID:  s.SuppressionID,
		Source:         s.Source,
		Justification:  s.Justification,
		Author:         s.Author,
		AuthoredAt:     s.AuthoredAt,
		ExpiresAt:      s.ExpiresAt,
		Reason:         suppressionReasonOrDefault(s, state),
		EvidenceRef:    s.EvidenceRef,
		VEXDocumentID:  s.VEXDocumentID,
		VEXStatementID: s.VEXStatementID,
	}
}

// advisoryRetractionDecisionSource names the decision source for a retraction
// that comes from advisory evidence rather than a suppression fact.
const advisoryRetractionDecisionSource = "advisory_retraction"

func decisionFromAdvisoryRetraction(retraction scfinding.AdvisoryRetraction) scfinding.SupplyChainSuppressionDecision {
	return scfinding.SupplyChainSuppressionDecision{
		State:  SupplyChainSuppressionStateAdvisoryRetracted,
		Source: advisoryRetractionDecisionSource,
		Reason: retraction.Reason,
	}
}

func decisionFromProviderSuppression(s VulnerabilitySuppression) scfinding.SupplyChainSuppressionDecision {
	return scfinding.SupplyChainSuppressionDecision{
		State:          SupplyChainSuppressionStateProviderDismissed,
		SuppressionID:  s.SuppressionID,
		Source:         s.Source,
		Justification:  s.Justification,
		Author:         s.Author,
		AuthoredAt:     s.AuthoredAt,
		ExpiresAt:      s.ExpiresAt,
		Reason:         suppressionReasonOrDefault(s, SupplyChainSuppressionStateProviderDismissed),
		EvidenceRef:    s.EvidenceRef,
		VEXDocumentID:  s.VEXDocumentID,
		VEXStatementID: s.VEXStatementID,
	}
}

func decisionFromExpiredSuppression(s VulnerabilitySuppression) scfinding.SupplyChainSuppressionDecision {
	return scfinding.SupplyChainSuppressionDecision{
		State:          SupplyChainSuppressionStateExpired,
		SuppressionID:  s.SuppressionID,
		Source:         s.Source,
		Justification:  s.Justification,
		Author:         s.Author,
		AuthoredAt:     s.AuthoredAt,
		ExpiresAt:      s.ExpiresAt,
		Reason:         suppressionExpiredReason(s),
		EvidenceRef:    s.EvidenceRef,
		VEXDocumentID:  s.VEXDocumentID,
		VEXStatementID: s.VEXStatementID,
	}
}

// suppressionIsExpired reports whether a suppression should be treated as
// expired by the evaluator. An unparseable expires_at MUST be expired so a
// malformed timestamp cannot extend a suppression's life. A missing
// expires_at means the suppression is timeless and never expires.
func suppressionIsExpired(s VulnerabilitySuppression, now time.Time) bool {
	if !s.ExpiresAtPresent {
		return false
	}
	if s.ExpiresAtParseFailed {
		return true
	}
	if s.ExpiresAt.IsZero() {
		return false
	}
	return !now.Before(s.ExpiresAt)
}

func suppressionExpiredReason(s VulnerabilitySuppression) string {
	if s.ExpiresAtParseFailed {
		raw := s.ExpiresAtRaw
		if strings.TrimSpace(raw) == "" {
			raw = "<unparseable>"
		}
		return fmt.Sprintf("suppression %s has invalid expires_at %q; treated as expired so a bad timestamp cannot extend the suppression", s.SuppressionID, raw)
	}
	if s.Reason != "" {
		return s.Reason
	}
	return fmt.Sprintf("suppression %s expired at %s", s.SuppressionID, s.ExpiresAt.UTC().Format(time.RFC3339))
}

func decisionFromScopeMismatch(finding scfinding.SupplyChainImpactFinding, s VulnerabilitySuppression) scfinding.SupplyChainSuppressionDecision {
	reason := suppressionScopeMismatchReason(finding, s)
	return scfinding.SupplyChainSuppressionDecision{
		State:          SupplyChainSuppressionStateScopeMismatch,
		SuppressionID:  s.SuppressionID,
		Source:         s.Source,
		Justification:  s.Justification,
		Author:         s.Author,
		AuthoredAt:     s.AuthoredAt,
		ExpiresAt:      s.ExpiresAt,
		Reason:         reason,
		EvidenceRef:    s.EvidenceRef,
		VEXDocumentID:  s.VEXDocumentID,
		VEXStatementID: s.VEXStatementID,
	}
}

func defaultIfBlank(values ...string) string {
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return "unknown"
}
