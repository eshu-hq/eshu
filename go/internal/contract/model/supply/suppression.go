// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supply

// SupplyChainSuppressionHiddenStates returns the states whose findings are
// hidden from the default API/MCP view (operator-asserted local
// suppressions). Provider dismissals, expired suppressions, and scope
// mismatches remain visible.
func SupplyChainSuppressionHiddenStates() []SupplyChainSuppressionState {
	return []SupplyChainSuppressionState{
		SupplyChainSuppressionStateNotAffected,
		SupplyChainSuppressionStateAcceptedRisk,
		SupplyChainSuppressionStateFalsePositive,
		SupplyChainSuppressionStateIgnored,
		SupplyChainSuppressionStateAdvisoryRetracted,
	}
}

// SupplyChainSuppressionStateNotAffected means a VEX or operator-policy
// suppression asserts the finding is not exploitable in this context.
// Hidden from the default API view but available with include_suppressed.
const SupplyChainSuppressionStateNotAffected SupplyChainSuppressionState = "not_affected"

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
const SupplyChainSuppressionStateAdvisoryRetracted SupplyChainSuppressionState = "advisory_retracted"

// SupplyChainSuppressionStateIgnored means a temporary operator ignore is
// in effect. Hidden from the default view until expiration.
const SupplyChainSuppressionStateIgnored SupplyChainSuppressionState = "ignored"

// SupplyChainSuppressionStateFalsePositive means an operator asserts the
// finding is a false positive. Hidden from the default view.
const SupplyChainSuppressionStateFalsePositive SupplyChainSuppressionState = "false_positive"

// SupplyChainSuppressionStateAcceptedRisk means an operator has accepted
// the residual risk. Hidden from the default view; explanation preserved.
const SupplyChainSuppressionStateAcceptedRisk SupplyChainSuppressionState = "accepted_risk"
