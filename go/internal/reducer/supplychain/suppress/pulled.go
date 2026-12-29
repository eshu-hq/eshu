// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package suppress

import (
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
)

// SupplyChainImpactSuppressionState executes supply-chain reducer logic in the suppress package.
func SupplyChainImpactSuppressionState(decision finding.SupplyChainSuppressionDecision) finding.SupplyChainSuppressionState {
	if decision.State == "" {
		return SupplyChainSuppressionStateActive
	}
	return decision.State
}

// suppressionWorkloadScopeMatches reports whether the scope's workload
// dimension matches the finding's workload evidence. A scope the ladder
// left unresolved — a handle spanning more than one repository — fails
// closed to no-match: a suppression must never silence findings in another
// tenant. Every other scope keeps the legacy list match.
func suppressionWorkloadScopeMatches(scope VulnerabilitySuppressionScope, workloadIDs []string) bool {
	if scope.WorkloadUnresolved {
		return false
	}
	return scopeListAnchorMatches(scope.WorkloadID, workloadIDs)
}
