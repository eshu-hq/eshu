// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package suppress

import (
	"fmt"
	"strconv"
	"strings"

	payloadcore "github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
)

// SupplyChainImpactCounts executes supply-chain reducer logic in the suppress package.
func SupplyChainImpactCounts(findings []scfinding.SupplyChainImpactFinding) map[scfinding.SupplyChainImpactStatus]int {
	counts := make(map[scfinding.SupplyChainImpactStatus]int, len(scfinding.SupplyChainImpactStatuses()))
	for _, finding := range findings {
		counts[finding.Status]++
	}
	return counts
}

// SuppressionMatchedKey is the bounded (matched_field, matched_via) label
// pair of the identity-matched counter (#10409 D1).
type SuppressionMatchedKey struct {
	Field string
	Via   string
}

// SupplyChainSuppressionMatchedCounts tallies decisions whose winning
// suppression scope-matched the finding through an identity field, by field
// and route. A scope_mismatch decision is not counted: its identity field
// named the finding but the scope as a whole did not match, so counting it
// would overstate match volume. Its persisted matched provenance stays for
// audit; only the counter excludes it.
func SupplyChainSuppressionMatchedCounts(findings []scfinding.SupplyChainImpactFinding) map[SuppressionMatchedKey]int {
	counts := make(map[SuppressionMatchedKey]int, 4)
	for _, finding := range findings {
		d := finding.Suppression
		if d.MatchedField == "" || d.MatchedVia == "" || d.State == SupplyChainSuppressionStateScopeMismatch {
			continue
		}
		counts[SuppressionMatchedKey{Field: d.MatchedField, Via: d.MatchedVia}]++
	}
	return counts
}

// SupplyChainSuppressionCounts executes supply-chain reducer logic in the suppress package.
func SupplyChainSuppressionCounts(findings []scfinding.SupplyChainImpactFinding) map[scfinding.SupplyChainSuppressionState]int {
	counts := make(map[scfinding.SupplyChainSuppressionState]int, len(SupplyChainSuppressionStates()))
	for _, finding := range findings {
		state := finding.Suppression.State
		if state == "" {
			state = SupplyChainSuppressionStateActive
		}
		counts[state]++
	}
	return counts
}

// AdvisoryRetractedFindingsSubSignal is the Result.SubSignals key counting the
// findings a pass published in the advisory_retracted state (#9695). It is not
// findings_retracted, which counts rows the writer tombstoned.
const AdvisoryRetractedFindingsSubSignal = "advisory_retracted_findings"

// SupplyChainAdvisoryRetractedCount executes supply-chain reducer logic in the suppress package.
func SupplyChainAdvisoryRetractedCount(findings []scfinding.SupplyChainImpactFinding) int {
	count := 0
	for _, finding := range findings {
		if finding.Suppression.State == SupplyChainSuppressionStateAdvisoryRetracted {
			count++
		}
	}
	return count
}

// SupplyChainImpactSummary executes supply-chain reducer logic in the suppress package.
func SupplyChainImpactSummary(
	evaluated int,
	counts map[scfinding.SupplyChainImpactStatus]int,
	suppressionCounts map[scfinding.SupplyChainSuppressionState]int,
	canonicalWrites int,
) string {
	return fmt.Sprintf(
		"supply chain impact evaluated=%d affected_exact=%d affected_derived=%d possibly_affected=%d not_affected_known_fixed=%d unknown_impact=%d "+
			"suppression_active=%d suppression_not_affected=%d suppression_accepted_risk=%d suppression_false_positive=%d "+
			"suppression_ignored=%d suppression_expired=%d suppression_provider_dismissed=%d suppression_scope_mismatch=%d "+
			"suppression_advisory_retracted=%d canonical_writes=%d",
		evaluated,
		counts[scfinding.SupplyChainImpactAffectedExact],
		counts[scfinding.SupplyChainImpactAffectedDerived],
		counts[scfinding.SupplyChainImpactPossiblyAffected],
		counts[scfinding.SupplyChainImpactNotAffectedKnownFixed],
		counts[scfinding.SupplyChainImpactUnknown],
		suppressionCounts[SupplyChainSuppressionStateActive],
		suppressionCounts[SupplyChainSuppressionStateNotAffected],
		suppressionCounts[SupplyChainSuppressionStateAcceptedRisk],
		suppressionCounts[SupplyChainSuppressionStateFalsePositive],
		suppressionCounts[SupplyChainSuppressionStateIgnored],
		suppressionCounts[SupplyChainSuppressionStateExpired],
		suppressionCounts[SupplyChainSuppressionStateProviderDismissed],
		suppressionCounts[SupplyChainSuppressionStateScopeMismatch],
		suppressionCounts[SupplyChainSuppressionStateAdvisoryRetracted],
		canonicalWrites,
	)
}

// SupplyChainImpactCanonicalWrites executes supply-chain reducer logic in the suppress package.
func SupplyChainImpactCanonicalWrites(findings []scfinding.SupplyChainImpactFinding) int {
	total := 0
	for _, finding := range findings {
		total += finding.CanonicalWrites
	}
	return total
}

// SupplyChainCVEID executes supply-chain reducer logic in the suppress package.
func SupplyChainCVEID(payload map[string]any) string {
	return payloadcore.FirstNonBlank(payloadcore.PayloadStr(payload, "cve_id"), payloadcore.PayloadStr(payload, "advisory_id"))
}

// SupplyChainFloat executes supply-chain reducer logic in the suppress package.
func SupplyChainFloat(payload map[string]any, key string) float64 {
	raw := strings.TrimSpace(fmt.Sprint(payload[key]))
	if raw == "" || raw == "<nil>" {
		return 0
	}
	value, _ := strconv.ParseFloat(raw, 64)
	return value
}
