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

func suppressionStateForJustification(justification string) scfinding.SupplyChainSuppressionState {
	switch strings.TrimSpace(justification) {
	case chain.VulnerabilitySuppressionJustificationNotAffected:
		return SupplyChainSuppressionStateNotAffected
	case chain.VulnerabilitySuppressionJustificationAcceptedRisk:
		return SupplyChainSuppressionStateAcceptedRisk
	case chain.VulnerabilitySuppressionJustificationFalsePositive:
		return SupplyChainSuppressionStateFalsePositive
	case chain.VulnerabilitySuppressionJustificationIgnored:
		return SupplyChainSuppressionStateIgnored
	case chain.VulnerabilitySuppressionJustificationProviderDismissed:
		return SupplyChainSuppressionStateProviderDismissed
	default:
		return SupplyChainSuppressionStateActive
	}
}

func suppressionReasonOrDefault(s VulnerabilitySuppression, state scfinding.SupplyChainSuppressionState) string {
	if r := strings.TrimSpace(s.Reason); r != "" {
		return r
	}
	return fmt.Sprintf("suppression %s asserted %s by %s", s.SuppressionID, state, defaultIfBlank(s.Author, s.Source))
}

func suppressionScopeMismatchReason(finding scfinding.SupplyChainImpactFinding, s VulnerabilitySuppression) string {
	if !suppressionScopeHasDiscoverableAnchor(s.Scope) {
		return fmt.Sprintf(
			"suppression %s scope mismatch: no discoverable identity anchor; an applied scope MUST specify at least one of cve_id, advisory_id, package_id, purl, repository_id, or subject_digest; evidence_path, environment, workload_id, and service_id only narrow that identity",
			s.SuppressionID,
		)
	}
	var diffs []string
	// Identity diffs consult the matchable set (#10409 D1): an id that named
	// the finding through a group member or the cross-field union matched,
	// so reporting it as a mismatch would mislead the operator.
	if s.Scope.CVEID != "" {
		if _, _, ok := findingMatchableID(s.Scope.CVEID, finding); !ok {
			diffs = append(diffs, fmt.Sprintf("cve_id=%q vs finding %q", s.Scope.CVEID, finding.CVEID))
		}
	}
	if s.Scope.AdvisoryID != "" {
		if _, _, ok := findingMatchableID(s.Scope.AdvisoryID, finding); !ok {
			diffs = append(diffs, fmt.Sprintf("advisory_id=%q vs finding %q", s.Scope.AdvisoryID, finding.AdvisoryID))
		}
	}
	if s.Scope.PackageID != "" && !packageAnchorEqual(s.Scope.PackageID, finding.PackageID) {
		diffs = append(diffs, fmt.Sprintf("package_id=%q vs finding %q", s.Scope.PackageID, finding.PackageID))
	}
	if s.Scope.PURL != "" && !packageAnchorEqual(s.Scope.PURL, finding.PURL) {
		diffs = append(diffs, fmt.Sprintf("purl=%q vs finding %q", s.Scope.PURL, finding.PURL))
	}
	if s.Scope.RepositoryID != "" && !strings.EqualFold(s.Scope.RepositoryID, finding.RepositoryID) {
		diffs = append(diffs, fmt.Sprintf("repository_id=%q vs finding %q", s.Scope.RepositoryID, finding.RepositoryID))
	}
	if s.Scope.SubjectDigest != "" && !strings.EqualFold(s.Scope.SubjectDigest, finding.SubjectDigest) {
		diffs = append(diffs, fmt.Sprintf("subject_digest=%q vs finding %q", s.Scope.SubjectDigest, finding.SubjectDigest))
	}
	if !evidencePathContainsAll(finding.EvidencePath, s.Scope.EvidencePath) {
		diffs = append(diffs, fmt.Sprintf("evidence_path %v not satisfied by finding %v", s.Scope.EvidencePath, finding.EvidencePath))
	}
	if s.Scope.Environment != "" && !scopeListAnchorMatches(s.Scope.Environment, finding.Environments) {
		diffs = append(diffs, fmt.Sprintf("environment=%q vs finding %v", s.Scope.Environment, finding.Environments))
	}
	if s.Scope.WorkloadID != "" && !scopeListAnchorMatches(s.Scope.WorkloadID, finding.WorkloadIDs) {
		diffs = append(diffs, fmt.Sprintf("workload_id=%q vs finding %v", s.Scope.WorkloadID, finding.WorkloadIDs))
	}
	if s.Scope.ServiceID != "" && !scopeListAnchorMatches(s.Scope.ServiceID, finding.ServiceIDs) {
		diffs = append(diffs, fmt.Sprintf("service_id=%q vs finding %v", s.Scope.ServiceID, finding.ServiceIDs))
	}
	// #5466 round-7 review P1-A follow-up: distinguish "the anchors
	// genuinely did not match" from "the anchors could not be verified
	// TOGETHER" -- without this, a multi-anchor scope that fails ONLY the
	// suppressionDeploymentContextUnambiguous guard (every individual
	// scopeListAnchorMatches call above passes, since each value really is
	// somewhere in its own list) would add nothing to diffs and fall
	// through to the generic "scope anchors did not match the finding"
	// below, which is actively misleading here: the operator's values were
	// each individually correct, the combination just could not be
	// verified against a single deployment context. This check is cheap
	// (reuses the same pure function the matcher already calls) so there is
	// no reason not to make it precise.
	if ambiguous := suppressionAmbiguousCombinationDiff(finding, s.Scope); ambiguous != "" {
		diffs = append(diffs, ambiguous)
	}
	if len(diffs) == 0 {
		diffs = append(diffs, "scope anchors did not match the finding")
	}
	return fmt.Sprintf("suppression %s scope mismatch: %s", s.SuppressionID, strings.Join(diffs, "; "))
}

// suppressionAmbiguousCombinationDiff returns a non-empty diagnostic when
// suppressionDeploymentContextUnambiguous would reject scope for finding,
// naming exactly which dimension(s) have more than one distinct value on
// the finding so an operator can tell this apart from a real value
// mismatch. Returns "" when the scope is unambiguous.
func suppressionAmbiguousCombinationDiff(finding scfinding.SupplyChainImpactFinding, scope VulnerabilitySuppressionScope) string {
	if suppressionDeploymentContextUnambiguous(finding, scope) {
		return ""
	}
	workload := strings.TrimSpace(scope.WorkloadID) != ""
	service := strings.TrimSpace(scope.ServiceID) != ""
	var ambiguous []string
	if workload && !suppressionDimensionSingleValued(finding.WorkloadIDs) {
		ambiguous = append(ambiguous, fmt.Sprintf("workload_id (finding evidence: %v)", finding.WorkloadIDs))
	}
	if service && !suppressionDimensionSingleValued(finding.ServiceIDs) {
		ambiguous = append(ambiguous, fmt.Sprintf("service_id (finding evidence: %v)", finding.ServiceIDs))
	}
	if strings.TrimSpace(scope.Environment) != "" &&
		!suppressionDimensionSingleValued(finding.Environments) {
		ambiguous = append(ambiguous, fmt.Sprintf("environment (finding evidence: %v)", finding.Environments))
	}
	// WorkloadID+ServiceID has genuine pair evidence. Report a missing pair
	// only after both individual dimensions are single-valued; otherwise the
	// more fundamental aggregate ambiguity above already explains the
	// fail-closed decision.
	if workload && service &&
		suppressionDimensionSingleValued(finding.WorkloadIDs) &&
		suppressionDimensionSingleValued(finding.ServiceIDs) &&
		!suppressionServiceWorkloadPairMatches(finding, scope) {
		ambiguous = append(ambiguous, fmt.Sprintf(
			"workload_id+service_id (no verified co-occurrence in finding evidence: pairs=%v)",
			finding.ServiceWorkloadPairs,
		))
	}
	return fmt.Sprintf(
		"deployment context unverifiable, not necessarily a value mismatch: %s, so this scope cannot be applied to the whole canonical finding and fails closed (#5466)",
		strings.Join(ambiguous, ", "),
	)
}

// SupplyChainImpactSuppressionPayload executes supply-chain reducer logic in the suppress package.
func SupplyChainImpactSuppressionPayload(decision scfinding.SupplyChainSuppressionDecision) map[string]any {
	state := SupplyChainImpactSuppressionState(decision)
	out := map[string]any{
		"state": string(state),
	}
	if decision.SuppressionID != "" {
		out["suppression_id"] = decision.SuppressionID
	}
	if decision.Source != "" {
		out["source"] = decision.Source
	}
	if decision.Justification != "" {
		out["justification"] = decision.Justification
	}
	if decision.Author != "" {
		out["author"] = decision.Author
	}
	if !decision.AuthoredAt.IsZero() {
		out["authored_at"] = decision.AuthoredAt.UTC().Format(time.RFC3339)
	}
	if !decision.ExpiresAt.IsZero() {
		out["expires_at"] = decision.ExpiresAt.UTC().Format(time.RFC3339)
	}
	if decision.Reason != "" {
		out["reason"] = decision.Reason
	}
	if decision.EvidenceRef != "" {
		out["evidence_ref"] = decision.EvidenceRef
	}
	if decision.VEXDocumentID != "" {
		out["vex_document_id"] = decision.VEXDocumentID
	}
	if decision.VEXStatementID != "" {
		out["vex_statement_id"] = decision.VEXStatementID
	}
	if decision.MatchedID != "" {
		out["matched_id"] = decision.MatchedID
	}
	if decision.MatchedField != "" {
		out["matched_field"] = decision.MatchedField
	}
	if decision.MatchedVia != "" {
		out["matched_via"] = decision.MatchedVia
	}
	// Always return the payload so the reducer publishes a deterministic
	// "active" decision when no suppression matched; this lets the API
	// filter by suppression_state without nullable-payload guards.
	return out
}
